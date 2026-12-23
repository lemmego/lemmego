package app

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

// PopulateRoutes is lifecycle: on AppEngine, and not on App, which handlers,
// route callbacks and providers hold. The application behind an App still
// has it, which is how a console command reaches it.
func TestPopulateRoutesIsOnAppEngineAndNotOnApp(t *testing.T) {
	if _, ok := reflect.TypeFor[App]().MethodByName("PopulateRoutes"); ok {
		t.Error("App declares PopulateRoutes; it belongs to AppEngine")
	}
	if _, ok := reflect.TypeFor[AppEngine]().MethodByName("PopulateRoutes"); !ok {
		t.Error("AppEngine does not declare PopulateRoutes")
	}

	engine := Configure(WithRoutes([]RouteCallback{func(a App) {
		a.Router().Get("/x", func(Context) error { return nil })
	}}))
	var a App = engine
	p, ok := a.(RoutePopulator)
	if !ok {
		t.Fatal("the application behind an App is not a RoutePopulator")
	}
	p.PopulateRoutes()
	if got := len(a.Router().Routes()); got != 1 {
		t.Fatalf("routes after PopulateRoutes through an App = %d, want 1", got)
	}
}

type sourcedService struct{ name string }

type sourcedConfig struct{ Name string }

// Get, Lookup and RequireConfig take whatever has the services — the App, a
// provider's context or a request's Context — so a handler passes its
// Context as it is.
func TestServiceReadsAcceptAnyServiceSource(t *testing.T) {
	engine := Configure()
	var fromProvider *sourcedService
	engine.WithProviders([]Provider{ProviderFunc(func(p *ProviderContext) error {
		if err := p.Register[*sourcedService](&sourcedService{name: "svc"}); err != nil {
			return err
		}
		if err := p.Register[*sourcedConfig](&sourcedConfig{Name: "cfg"}); err != nil {
			return err
		}
		// A *ProviderContext is a source: what it registered is there.
		fromProvider, _ = Lookup[*sourcedService](p)
		return nil
	})})
	if err := engine.Boot(); err != nil {
		t.Fatal(err)
	}
	if fromProvider == nil || fromProvider.name != "svc" {
		t.Fatalf("Lookup through a *ProviderContext = %v", fromProvider)
	}

	c := NewContext(engine, httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
	for name, source := range map[string]ServiceSource{"App": engine, "Context": c} {
		if got := Get[*sourcedService](source); got.name != "svc" {
			t.Errorf("Get through %s = %v", name, got)
		}
		if got, ok := Lookup[*sourcedService](source); !ok || got.name != "svc" {
			t.Errorf("Lookup through %s = %v, %v", name, got, ok)
		}
		if cfg, err := RequireConfig[sourcedConfig](source, "sourced"); err != nil || cfg.Name != "cfg" {
			t.Errorf("RequireConfig through %s = %v, %v", name, cfg, err)
		}
	}

	// Nothing to look in is no service, not a panic: a nil App, a nil
	// Context, and a Context built without an application.
	var nilContext *Ctx
	for name, source := range map[string]ServiceSource{
		"nil App":         App(nil),
		"nil Context":     nilContext,
		"Context, no app": NewContext(nil, httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil)),
	} {
		if _, ok := Lookup[*sourcedService](source); ok {
			t.Errorf("Lookup through %s found a service", name)
		}
	}
	if _, err := RequireConfig[sourcedConfig](nilContext, "sourced"); !errors.Is(err, ErrConfigNotResolved) {
		t.Errorf("RequireConfig through a nil Context = %v", err)
	}
}

// Session, Bootstrapped and Env left App in v0.6.0: a session is a service
// like any other, read with Lookup; the environment is Config().Env; and
// nothing read Bootstrapped.
func TestAppNoLongerCarriesSessionBootstrappedOrEnv(t *testing.T) {
	for _, name := range []string{"Session", "Bootstrapped", "Env"} {
		if _, ok := reflect.TypeFor[App]().MethodByName(name); ok {
			t.Errorf("App declares %s", name)
		}
		if _, ok := reflect.TypeFor[*application]().MethodByName(name); ok {
			t.Errorf("the application still implements %s", name)
		}
	}
}
