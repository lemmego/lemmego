package app

import (
	"errors"
	"strings"
	"testing"

	"lemmego.org/config"
)

type wrappedConfig struct{ Name string }

// wrappedModule resolves *wrappedConfig in LoadConfig and requires it in
// Provide, as every module does.
type wrappedModule struct{ loads *int }

func (m *wrappedModule) LoadConfig(c *ConfigContext) {
	*m.loads++
	ResolveConfig(c, "wrapped", func(env *config.Env) wrappedConfig {
		return wrappedConfig{Name: env.String("WRAPPED_NAME", "default")}
	}, nil)
}

func (m *wrappedModule) Provide(a *ProviderContext) error {
	_, err := RequireConfig[wrappedConfig](a, "wrapped")
	return err
}

// holdingWrapper holds a module, decides its fields and calls its Provide,
// and says nothing about LoadConfig: the shape that used to hide a module
// from the configure phase.
type holdingWrapper struct{ inner Provider }

func (w *holdingWrapper) Provide(a *ProviderContext) error { return w.inner.Provide(a) }

// unwrappingWrapper is holdingWrapper that says what it wraps.
type unwrappingWrapper struct{ holdingWrapper }

func (w *unwrappingWrapper) Unwrap() Provider { return w.inner }

// forwardingWrapper forwards LoadConfig itself, and implements Unwrap too.
type forwardingWrapper struct{ unwrappingWrapper }

func (w *forwardingWrapper) LoadConfig(c *ConfigContext) {
	w.inner.(ConfigLoader).LoadConfig(c)
}

func bootWith(t *testing.T, p Provider) (App, error) {
	t.Helper()
	a := Configure(WithEnv(map[string]string{"WRAPPED_NAME": "from-env"}), WithProviders([]Provider{p}))
	return a, a.Boot()
}

// A wrapper that neither forwards LoadConfig nor implements Unwrap hides the
// module from the configure phase. That fails the boot, saying how to fix
// it, rather than running the module on configuration nobody resolved.
func TestAWrapperHidingAModuleFromTheConfigurePhaseFailsTheBoot(t *testing.T) {
	loads := 0
	_, err := bootWith(t, &holdingWrapper{inner: &wrappedModule{loads: &loads}})
	if !errors.Is(err, ErrConfigNotResolved) {
		t.Fatalf("Boot() = %v, want ErrConfigNotResolved", err)
	}
	for _, want := range []string{"wrapped:", "*app.wrappedConfig", "forward LoadConfig", "Unwrap() app.Provider"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error does not say %q: %v", want, err)
		}
	}
}

// A wrapper implementing Unwrap needs nothing else: the configure phase runs
// the wrapped module's LoadConfig, through any depth of wrapping, once.
func TestTheConfigurePhaseResolvesWhatAWrapperUnwrapsTo(t *testing.T) {
	loads := 0
	inner := &wrappedModule{loads: &loads}
	nested := &unwrappingWrapper{holdingWrapper{inner: &unwrappingWrapper{holdingWrapper{inner: inner}}}}
	a, err := bootWith(t, nested)
	if err != nil {
		t.Fatalf("Boot() = %v", err)
	}
	if loads != 1 {
		t.Errorf("LoadConfig ran %d times, want once", loads)
	}
	if got := Get[*wrappedConfig](a).Name; got != "from-env" {
		t.Errorf("Name = %q, want the environment's", got)
	}
}

// A wrapper implementing LoadConfig answers for what it wraps: Unwrap is not
// followed as well, or the module's Configure hooks would run twice.
func TestAWrapperForwardingLoadConfigIsNotUnwrappedAsWell(t *testing.T) {
	loads := 0
	inner := &wrappedModule{loads: &loads}
	_, err := bootWith(t, &forwardingWrapper{unwrappingWrapper{holdingWrapper{inner: inner}}})
	if err != nil {
		t.Fatalf("Boot() = %v", err)
	}
	if loads != 1 {
		t.Errorf("LoadConfig ran %d times, want once", loads)
	}
}

// A nil wrapped provider is not a ConfigLoader, and not a panic.
func TestAWrapperUnwrappingToNilResolvesNothing(t *testing.T) {
	if loader := configLoaderOf(&unwrappingWrapper{}); loader != nil {
		t.Fatalf("configLoaderOf(nil inner) = %v, want nil", loader)
	}
	var typedNil *wrappedModule
	if loader := configLoaderOf(&unwrappingWrapper{holdingWrapper{inner: typedNil}}); loader != nil {
		t.Fatalf("configLoaderOf(typed nil inner) = %v, want nil", loader)
	}
}
