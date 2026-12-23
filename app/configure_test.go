package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"reflect"
	"strings"
	"sync"
	"testing"

	"lemmego.org/config"
)

func bootProblems(t *testing.T, engine AppEngine) config.Problems {
	t.Helper()
	err := engine.Boot()
	if err == nil {
		return nil
	}
	var ps config.Problems
	if !errors.As(err, &ps) {
		t.Fatalf("Boot() = %v (%T), want config.Problems", err, err)
	}
	return ps
}

type stripeSettings struct{ Secret string }

func TestBootReportsEveryProblemBeforeAnyProviderRuns(t *testing.T) {
	provided := false
	engine := Configure(
		WithEnv(map[string]string{"APP_PORT": "54x2", "APP_DEBUG": "maybe", "STRIPE_SECRET_KEY": ""}),
		WithSettings(func(env *config.Env) stripeSettings {
			return stripeSettings{Secret: env.Require("STRIPE_SECRET_KEY")}
		}),
		WithProviders([]Provider{ProviderFunc(func(*ProviderContext) error {
			provided = true
			return nil
		})}),
	)
	ps := bootProblems(t, engine)
	if provided {
		t.Fatal("a provider's Provide ran although the configuration has problems")
	}
	got := map[string]string{}
	for _, p := range ps {
		got[p.Key] = p.Scope + ": " + p.Reason
	}
	want := map[string]string{
		"APP_PORT":          "app: not a whole number",
		"APP_DEBUG":         "app: not true or false",
		"STRIPE_SECRET_KEY": "settings: required and not set",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("problems = %v, want %v", got, want)
	}
	if again := engine.Boot(); again == nil {
		t.Fatal("a second Boot succeeded after the configure phase failed")
	}
}

type orderedLoader struct {
	name string
	log  *[]string
}

func (p orderedLoader) LoadConfig(*ConfigContext) { *p.log = append(*p.log, "load "+p.name) }
func (p orderedLoader) Provide(*ProviderContext) error {
	*p.log = append(*p.log, "provide "+p.name)
	return nil
}

func TestConfigLoadersRunInListOrderBeforeAnyProvide(t *testing.T) {
	var log []string
	engine := Configure(WithProviders([]Provider{
		orderedLoader{"first", &log},
		ProviderFunc(func(*ProviderContext) error { log = append(log, "provide plain"); return nil }),
		orderedLoader{"second", &log},
	}))
	if err := engine.Boot(); err != nil {
		t.Fatal(err)
	}
	want := []string{"load first", "load second", "provide first", "provide plain", "provide second"}
	if !reflect.DeepEqual(log, want) {
		t.Fatalf("order = %q, want %q", log, want)
	}
}

// moduleConfig stands in for a module's configuration: each field shows
// which layer last wrote it.
type moduleConfig struct{ Default, Env, Hook, Override, Checked string }

func (c *moduleConfig) Validate() error {
	if c.Checked == "rejected" {
		return config.Problem{Key: "MODULE_CHECKED", Value: c.Checked, Reason: "is rejected by Validate"}
	}
	return nil
}

func moduleConfigFromEnv(env *config.Env) moduleConfig {
	cfg := moduleConfig{Default: "default", Env: "default", Hook: "default", Override: "default", Checked: "default"}
	cfg.Env = env.String("MODULE_ENV", cfg.Env)
	cfg.Hook = env.String("MODULE_HOOK", cfg.Hook)
	cfg.Override = env.String("MODULE_OVERRIDE", cfg.Override)
	return cfg
}

type moduleProvider struct {
	Configure func(*moduleConfig, *ConfigContext)
	resolved  **moduleConfig
}

func (p moduleProvider) LoadConfig(c *ConfigContext) {
	*p.resolved = ResolveConfig(c, "module", moduleConfigFromEnv, p.Configure)
}
func (p moduleProvider) Provide(*ProviderContext) error { return nil }

func TestResolveConfigPrecedence(t *testing.T) {
	var resolved *moduleConfig
	engine := Configure(
		WithEnv(map[string]string{"MODULE_ENV": "env", "MODULE_HOOK": "env", "MODULE_OVERRIDE": "env"}),
		WithProviders([]Provider{moduleProvider{
			Configure: func(cfg *moduleConfig, _ *ConfigContext) { cfg.Hook, cfg.Override = "hook", "hook" },
			resolved:  &resolved,
		}}),
		WithOverride(func(cfg *moduleConfig) { cfg.Override = "override" }),
	)
	if err := engine.Boot(); err != nil {
		t.Fatal(err)
	}
	want := moduleConfig{Default: "default", Env: "env", Hook: "hook", Override: "override", Checked: "default"}
	if resolved == nil || *resolved != want {
		t.Fatalf("resolved = %+v, want %+v", resolved, want)
	}
	if got, ok := Lookup[*moduleConfig](engine); !ok || got != resolved {
		t.Fatal("the resolved configuration is not registered in the container")
	}

	// Validate runs last: it sees what the override wrote.
	var rejected *moduleConfig
	engine = Configure(
		WithProviders([]Provider{moduleProvider{resolved: &rejected}}),
		WithOverride(func(cfg *moduleConfig) { cfg.Checked = "rejected" }),
	)
	ps := bootProblems(t, engine)
	if len(ps) != 1 || ps[0].Key != "MODULE_CHECKED" || ps[0].Scope != "module" {
		t.Fatalf("problems = %#v, want Validate's", ps)
	}
}

func TestAnOverrideNothingConsumedIsAProblem(t *testing.T) {
	type misspelled struct{ X int }
	engine := Configure(
		WithOverride(func(*misspelled) {}),
		WithOptionalOverride(func(*moduleConfig) {}),
	)
	ps := bootProblems(t, engine)
	if len(ps) != 1 || !strings.Contains(ps[0].Reason, "misspelled") || ps[0].Scope != "overrides" {
		t.Fatalf("problems = %#v, want one naming the unconsumed override", ps)
	}
}

func TestLazyAndWhenExpandInTheConfigurePhase(t *testing.T) {
	var log []string
	engine := Configure(
		WithEnv(map[string]string{"LAZY_NAME": "built-from-env"}),
		WithProviders([]Provider{
			Lazy(func(c *ConfigContext) Provider {
				return orderedLoader{c.Env().String("LAZY_NAME", "unset"), &log}
			}),
			When(func(c *ConfigContext) bool { return c.App().InProduction() }, orderedLoader{"production-only", &log}),
			When(func(c *ConfigContext) bool { return !c.App().InProduction() }, orderedLoader{"development-only", &log}),
			Lazy(func(*ConfigContext) Provider { return nil }),
		}),
	)
	if err := engine.Boot(); err != nil {
		t.Fatal(err)
	}
	want := []string{"load built-from-env", "load development-only", "provide built-from-env", "provide development-only"}
	if !reflect.DeepEqual(log, want) {
		t.Fatalf("log = %q, want %q", log, want)
	}
	if err := Lazy(nil).Provide(nil); err == nil {
		t.Fatal("an unexpanded Lazy provider claimed to provide")
	}
}

func TestWithEnvIsPerApplicationAndLeavesTheProcessAlone(t *testing.T) {
	before, hadBefore := os.LookupEnv("APP_NAME")
	names := []string{"alpha", "beta", "gamma", "delta"}
	var group sync.WaitGroup
	for _, name := range names {
		group.Go(func() {
			engine := Configure(WithEnv(map[string]string{"APP_NAME": name, "APP_ENV": name + "-env"}))
			if err := engine.Boot(); err != nil {
				t.Error(err)
				return
			}
			if got := engine.Config().Name; got != name {
				t.Errorf("app %s sees APP_NAME %q", name, got)
			}
			if engine.Config().Env != name+"-env" {
				t.Errorf("app %s sees APP_ENV %q", name, engine.Config().Env)
			}
			ctx := ContextWithApp(context.Background(), engine)
			if got := ConfigFrom(ctx).Name; got != name {
				t.Errorf("ConfigFrom for %s = %q", name, got)
			}
		})
	}
	group.Wait()
	if after, hasAfter := os.LookupEnv("APP_NAME"); after != before || hasAfter != hadBefore {
		t.Fatalf("APP_NAME in the process changed from %q to %q", before, after)
	}
}

func TestInProductionFollowsTheApplicationsEnvironment(t *testing.T) {
	t.Setenv("APP_ENV", "development")
	production := Configure(WithEnv(map[string]string{"APP_ENV": "production"}))
	if !production.InProduction() || production.Config().Env != "production" {
		t.Fatalf("InProduction() with APP_ENV=production via WithEnv = false (Env %q)", production.Config().Env)
	}
	if Configure().InProduction() {
		t.Fatal("an application without the overlay is in production")
	}
}

func TestAppConfigHooksOverridesAndLookups(t *testing.T) {
	engine := Configure(
		WithEnv(map[string]string{"APP_NAME": "from-env", "APP_PORT": "8080", "MODEL_PATH": "./domain/models"}),
		WithAppConfig(func(cfg *Config, c *ConfigContext) {
			if c.App() != cfg {
				t.Error("c.App() inside a WithAppConfig hook is not the configuration being built")
			}
			cfg.Name = "from-hook"
		}),
		WithOverride(func(cfg *Config) { cfg.Debug = true }),
		WithSettings(func(env *config.Env) stripeSettings { return stripeSettings{Secret: "sk"} }),
	)
	if err := engine.Boot(); err != nil {
		t.Fatal(err)
	}
	cfg := engine.Config()
	if cfg.Name != "from-hook" || cfg.Port != 8080 || !cfg.Debug || cfg.URL != "http://localhost:8080" || cfg.Paths.ModelPath != "./domain/models" {
		t.Fatalf("app config = %+v", cfg)
	}
	ctx := ContextWithApp(context.Background(), engine)
	if GetFrom[*stripeSettings](ctx).Secret != "sk" {
		t.Fatal("GetFrom did not find the settings")
	}
	if _, ok := LookupFrom[*moduleConfig](ctx); ok {
		t.Fatal("LookupFrom found a configuration nothing resolved")
	}
	if _, ok := LookupFrom[*Config](context.Background()); ok {
		t.Fatal("LookupFrom found an application on a bare context")
	}
	func() {
		defer func() {
			if message := fmt.Sprint(recover()); !strings.Contains(message, "*app.moduleConfig") {
				t.Fatalf("GetFrom panic = %q, want it to name the type", message)
			}
		}()
		GetFrom[*moduleConfig](ctx)
	}()
	configs := Configs(engine)
	if len(configs) != 2 || configs[0] != cfg || configs[1] != GetFrom[*stripeSettings](ctx) {
		t.Fatalf("Configs = %#v, want the app config then the settings", configs)
	}
}

func TestConfigCheckFailsWithProblemsAndPathsOnlyWarns(t *testing.T) {
	broken := Configure(WithEnv(map[string]string{"APP_PORT": "54x2"})).(*application)
	var stdout, stderr bytes.Buffer
	if code := broken.runPreBootCommand([]string{"config:check"}, &stdout, &stderr); code != 1 {
		t.Fatalf("config:check exit code = %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "lemmego: the application cannot start — 1 setting needs fixing") ||
		!strings.Contains(stderr.String(), `APP_PORT="54x2"`) {
		t.Fatalf("config:check stderr = %q", stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	if code := broken.runPreBootCommand([]string{"config:paths"}, &stdout, &stderr); code != 0 {
		t.Fatalf("config:paths exit code = %d, want 0", code)
	}
	if !strings.Contains(stderr.String(), "lemmego: warning") || !strings.Contains(stdout.String(), `"model_path":"./internal/models"`) {
		t.Fatalf("config:paths stdout = %q, stderr = %q", stdout.String(), stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	healthy := Configure(WithEnv(map[string]string{"APP_PORT": "8080"})).(*application)
	if code := healthy.runPreBootCommand([]string{"config:check"}, &stdout, &stderr); code != 0 {
		t.Fatalf("config:check on a valid configuration = %d, stderr %q", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "valid") {
		t.Fatalf("config:check stdout = %q", stdout.String())
	}
}

// TestRunPrintsProblemsAndExits runs Run in a child process, because Run
// exits.
func TestRunPrintsProblemsAndExits(t *testing.T) {
	if os.Getenv("LEMMEGO_TEST_RUN_WITH_PROBLEMS") == "1" {
		Configure(WithEnv(map[string]string{"APP_PORT": "54x2", "APP_URL": "nope"})).Run()
		return
	}
	child := exec.Command(os.Args[0], "-test.run=^TestRunPrintsProblemsAndExits$")
	child.Env = append(os.Environ(), "LEMMEGO_TEST_RUN_WITH_PROBLEMS=1")
	var stderr bytes.Buffer
	child.Stderr = &stderr
	err := child.Run()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 1 {
		t.Fatalf("Run with problems: %v, want exit status 1; stderr %q", err, stderr.String())
	}
	out := stderr.String()
	for _, want := range []string{"lemmego: the application cannot start — 2 settings need fixing:", `APP_PORT="54x2"`, `APP_URL="nope"`, "[app]"} {
		if !strings.Contains(out, want) {
			t.Fatalf("stderr lacks %q:\n%s", want, out)
		}
	}
}

func TestAPanickingAppConfigHookIsAProblemNotACrash(t *testing.T) {
	engine := Configure(WithAppConfig(func(*Config, *ConfigContext) { panic("broken hook") }))
	ps := bootProblems(t, engine)
	if len(ps) != 1 || !strings.Contains(ps[0].Reason, "broken hook") || ps[0].Scope != "app" {
		t.Fatalf("problems = %#v", ps)
	}
	if engine.Config() == nil {
		t.Fatal("AppConfig is nil after a hook panicked")
	}
}
