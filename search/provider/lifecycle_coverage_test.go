package provider

import (
	"context"
	"errors"
	"testing"

	"lemmego.org/app"
	"lemmego.org/apptest"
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

	cfgApp := configured(t, map[string]string{"SEARCH_ENGINE": "memory"}, &Provider{})
	engineFor := &Provider{EngineFor: func(app.App) (search.Engine, error) { return engine, nil }}
	if got, err := engineFor.resolve(cfgApp); err != nil || got != engine {
		t.Fatalf("EngineFor resolution = %v, %v", got, err)
	}
	engineFor.EngineFor = func(app.App) (search.Engine, error) { return nil, errors.New("injected failure") }
	if _, err := engineFor.resolve(cfgApp); err == nil {
		t.Fatal("EngineFor error was ignored")
	}
	engineFor.EngineFor = func(app.App) (search.Engine, error) { return nil, nil }
	if _, err := engineFor.resolve(cfgApp); err == nil {
		t.Fatal("nil EngineFor result was accepted")
	}

	postgres := &Provider{}
	emptyApp := configured(t, map[string]string{"SEARCH_ENGINE": "postgres"}, postgres)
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

// configured runs a's configure phase — each provider's LoadConfig — without
// booting it, so resolve can be called against the resolved *search.Config.
func configured(t *testing.T, env map[string]string, p *Provider) app.App {
	t.Helper()
	a := app.Configure(app.WithEnv(env))
	a.WithProviders([]app.Provider{p})
	app.Configs(a)
	return a
}

func TestProviderRefusesConfiguredUnreachableEngine(t *testing.T) {
	p := &Provider{Engine: pingFailureEngine{err: errors.New("offline")}}
	if err := p.Provide(&app.ProviderContext{}); err == nil {
		t.Fatal("unreachable engine was accepted")
	}
}
