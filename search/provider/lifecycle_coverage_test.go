package provider

import (
	"context"
	"errors"
	"testing"

	"lemmego.org/app"
	"lemmego.org/apptest"
	"lemmego.org/config"
	"lemmego.org/search"
	"lemmego.org/search/engine/memory"
)

type pingFailureEngine struct{ err error }

func (e pingFailureEngine) Name() string                      { return "ping-failure" }
func (e pingFailureEngine) Capabilities() search.Capabilities { return search.Capabilities{} }
func (e pingFailureEngine) Supports(search.Source) error      { return nil }
func (e pingFailureEngine) MultiSearch(context.Context, []search.SearchRequest) ([]search.SearchResult, error) {
	return nil, nil
}
func (e pingFailureEngine) Ping(context.Context) error { return e.err }

func TestProviderLifecycleAndConfigurationResolution(t *testing.T) {
	engine := memory.New()
	p := &Provider{Engine: engine}
	a := apptest.New(t, apptest.WithProviders(p))
	if got, ok := app.Lookup[search.Engine](a.App()); !ok || got == nil {
		t.Fatal("search.Engine was not registered")
	}
	if got, ok := app.Lookup[*search.Finder](a.App()); !ok || got == nil {
		t.Fatal("search.Finder was not registered")
	}
	if got, err := p.resolve(a.App()); err != nil || got != engine {
		t.Fatalf("explicit engine resolution = %v, %v", got, err)
	}

	cfgProvider := &Provider{Config: &search.Config{Engine: "memory", Prefix: "provider_"}}
	cfgApp := apptest.New(t, apptest.WithConfig(config.M{
		"search": config.M{
			"engine": "memory", "prefix": "app_",
			"meilisearch": config.M{"host": "http://search.test", "key": "api-key"},
		},
	}))
	cfg := cfgProvider.resolveConfig(cfgApp.App())
	if cfg.Engine != "memory" || cfg.Prefix != "app_" || cfg.Meili.Host != "http://search.test" || cfg.Meili.APIKey != "api-key" {
		t.Fatalf("configuration layering = %#v", cfg)
	}

	engineFor := &Provider{EngineFor: func(app.App) (search.Engine, error) { return engine, nil }}
	if got, err := engineFor.resolve(cfgApp.App()); err != nil || got != engine {
		t.Fatalf("EngineFor resolution = %v, %v", got, err)
	}
	engineFor.EngineFor = func(app.App) (search.Engine, error) { return nil, errors.New("injected failure") }
	if _, err := engineFor.resolve(cfgApp.App()); err == nil {
		t.Fatal("EngineFor error was ignored")
	}
	engineFor.EngineFor = func(app.App) (search.Engine, error) { return nil, nil }
	if _, err := engineFor.resolve(cfgApp.App()); err == nil {
		t.Fatal("nil EngineFor result was accepted")
	}

	postgres := &Provider{Config: &search.Config{Engine: search.EnginePostgres}}
	emptyApp := apptest.New(t).App()
	if _, err := postgres.resolve(emptyApp); err == nil {
		t.Fatal("Postgres engine without an application pool was accepted")
	}
	postgres.DB = func(app.App) (search.Querier, error) { return nil, errors.New("db resolver failed") }
	if _, err := postgres.resolve(emptyApp); err == nil {
		t.Fatal("DB resolver error was ignored")
	}
	postgres.DB = func(app.App) (search.Querier, error) { return nil, nil }
	if _, err := postgres.resolve(emptyApp); err == nil {
		t.Fatal("nil DB resolver result was accepted")
	}
}

func TestProviderRefusesConfiguredUnreachableEngine(t *testing.T) {
	p := &Provider{Engine: pingFailureEngine{err: errors.New("offline")}}
	if err := p.Provide(&app.ProviderContext{}); err == nil {
		t.Fatal("unreachable engine was accepted")
	}
}
