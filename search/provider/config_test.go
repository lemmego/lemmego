package provider_test

import (
	"errors"
	"strings"
	"testing"

	"lemmego.org/app"
	"lemmego.org/config"
	"lemmego.org/search"
	_ "lemmego.org/search/engines"
	searchprovider "lemmego.org/search/provider"
)

func problemKeys(t *testing.T, err error) map[string]config.Problem {
	t.Helper()
	keys := map[string]config.Problem{}
	if err == nil {
		return keys
	}
	var problems config.Problems
	if !errors.As(err, &problems) {
		t.Fatalf("error = %T %v, want config.Problems", err, err)
	}
	for _, p := range problems {
		keys[p.Key] = p
	}
	return keys
}

// With nothing set, search uses the postgres engine, which needs nothing
// the application does not already have.
func TestConfigFromEnvDefaults(t *testing.T) {
	env := config.MapEnv(nil)
	cfg := searchprovider.ConfigFromEnv(env)
	if err := env.Err(); err != nil {
		t.Fatal(err)
	}
	if cfg.Engine != search.EnginePostgres || cfg.Prefix != "" ||
		cfg.Meili.Host != "http://127.0.0.1:7700" || cfg.Typesense.Host != "http://127.0.0.1:8108" {
		t.Errorf("defaults = %+v", cfg)
	}
}

// Each variable reaches its field.
func TestConfigFromEnvReadsEveryVariable(t *testing.T) {
	cfg := searchprovider.ConfigFromEnv(config.MapEnv(map[string]string{
		"SEARCH_ENGINE":               "Typesense",
		"SEARCH_PREFIX":               "staging_",
		"SEARCH_MEILISEARCH_URL":      "http://meili.internal:7700",
		"SEARCH_MEILISEARCH_KEY":      "meili-key",
		"SEARCH_TYPESENSE_URL":        "http://typesense.internal:8108",
		"SEARCH_TYPESENSE_SEARCH_KEY": "ts-search",
		"SEARCH_TYPESENSE_WRITE_KEY":  "ts-write",
	}))
	if cfg.Engine != "typesense" || cfg.Prefix != "staging_" ||
		cfg.Meili.Host != "http://meili.internal:7700" || cfg.Meili.APIKey != "meili-key" ||
		cfg.Typesense.Host != "http://typesense.internal:8108" ||
		cfg.Typesense.SearchAPIKey != "ts-search" || cfg.Typesense.WriteAPIKey != "ts-write" {
		t.Errorf("config = %+v", cfg)
	}
}

func configure(env map[string]string, p *searchprovider.Provider, opts ...app.OptFunc) (app.App, error) {
	a := app.Configure(append([]app.OptFunc{app.WithEnv(env)}, opts...)...)
	a.WithProviders([]app.Provider{p})
	return a, a.Boot()
}

// An engine nobody registered, and a prefix no index name can carry, fail
// the boot in the configure phase rather than in Provide.
func TestWhatBuildWouldRefuseIsAProblem(t *testing.T) {
	_, err := configure(map[string]string{"SEARCH_ENGINE": "elastic", "SEARCH_PREFIX": "no spaces"}, &searchprovider.Provider{})
	ps := problemKeys(t, err)
	engine, ok := ps["SEARCH_ENGINE"]
	if !ok {
		t.Fatalf("no problem for SEARCH_ENGINE; got %v", err)
	}
	if !strings.Contains(engine.Reason, "meilisearch") {
		t.Errorf("the problem does not list the registered engines: %q", engine.Reason)
	}
	if _, ok := ps["SEARCH_PREFIX"]; !ok {
		t.Errorf("no problem for SEARCH_PREFIX; got %v", err)
	}
}

// defaults < env < Configure < overrides, and the result builds the engine.
func TestConfigureHookPrecedence(t *testing.T) {
	var seen string
	a, err := configure(
		map[string]string{"SEARCH_ENGINE": "memory", "SEARCH_PREFIX": "env_"},
		&searchprovider.Provider{Configure: func(cfg *search.Config, _ *app.ConfigContext) {
			seen = cfg.Prefix
			cfg.Prefix = "hook_"
			cfg.Meili.APIKey = "from-hook"
		}},
		app.WithOverride(func(cfg *search.Config) { cfg.Prefix = "override_" }),
	)
	if err != nil {
		t.Fatal(err)
	}
	if seen != "env_" {
		t.Errorf("the hook saw prefix %q, want the environment's", seen)
	}
	cfg := app.Get[*search.Config](a)
	if cfg.Prefix != "override_" || cfg.Meili.APIKey != "from-hook" || cfg.Engine != "memory" {
		t.Errorf("resolved = %+v", cfg)
	}
	if engine := app.Get[search.Engine](a); engine.Name() != "memory" {
		t.Errorf("engine = %s, want memory", engine.Name())
	}
}

// searchWrapper holds the search provider and calls its Provide, as an
// application deciding the provider's fields at boot does.
type searchWrapper struct{ inner *searchprovider.Provider }

func (w *searchWrapper) Provide(a *app.ProviderContext) error { return w.inner.Provide(a) }

type unwrappingSearchWrapper struct{ searchWrapper }

func (w *unwrappingSearchWrapper) Unwrap() app.Provider { return w.inner }

// Behind a wrapper that neither forwards LoadConfig nor implements Unwrap,
// *search.Config is never resolved, and the boot says so and how to fix it
// instead of searching with defaults. With Unwrap, it resolves.
func TestAWrappedSearchProviderResolvesItsConfigurationOrFailsTheBoot(t *testing.T) {
	env := map[string]string{"SEARCH_ENGINE": "memory", "SEARCH_PREFIX": "wrapped_"}

	a := app.Configure(app.WithEnv(env))
	a.WithProviders([]app.Provider{&searchWrapper{inner: &searchprovider.Provider{}}})
	err := a.Boot()
	if !errors.Is(err, app.ErrConfigNotResolved) || !strings.Contains(err.Error(), "forward LoadConfig") {
		t.Fatalf("Boot() = %v, want ErrConfigNotResolved saying to forward LoadConfig", err)
	}

	a = app.Configure(app.WithEnv(env))
	a.WithProviders([]app.Provider{&unwrappingSearchWrapper{searchWrapper{inner: &searchprovider.Provider{}}}})
	if err := a.Boot(); err != nil {
		t.Fatalf("Boot() behind Unwrap = %v", err)
	}
	if cfg := app.Get[*search.Config](a); cfg.Prefix != "wrapped_" {
		t.Errorf("Prefix = %q, want the environment's", cfg.Prefix)
	}
}
