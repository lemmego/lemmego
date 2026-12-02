package app

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/lemmego/api/config"
)

type lifecycleProvider struct {
	provide func(*ProviderContext) error
	stop    func() error
}

func (p lifecycleProvider) Provide(c *ProviderContext) error { return p.provide(c) }
func (p lifecycleProvider) Shutdown(context.Context) error   { return p.stop() }

func TestBootRollsBackEnteredProviders(t *testing.T) {
	startup := errors.New("startup failed")
	cleanup := errors.New("cleanup failed")
	var stopped []string
	engine := Configure(WithProviders([]Provider{
		lifecycleProvider{
			provide: func(c *ProviderContext) error { return c.Register("ready") },
			stop:    func() error { stopped = append(stopped, "dependency"); return nil },
		},
		lifecycleProvider{
			provide: func(c *ProviderContext) error {
				if got, err := c.Services().Require[string](); got != "ready" || err != nil {
					t.Fatalf("dependency = %q, %v", got, err)
				}
				return startup
			},
			stop: func() error { stopped = append(stopped, "borrower"); return cleanup },
		},
		ProviderFunc(func(c *ProviderContext) error { t.Fatal("boot continued"); return nil }),
	}))
	err := engine.Boot()
	if !errors.Is(err, startup) || !errors.Is(err, cleanup) || !strings.Contains(err.Error(), "provider 2") {
		t.Fatalf("boot error = %v", err)
	}
	if engine.Boot() != err || !slices.Equal(stopped, []string{"borrower", "dependency"}) {
		t.Fatalf("boot retries or rollback order: %v", stopped)
	}
	if _, ok := engine.Services().Lookup[string](); ok || engine.Bootstrapped() {
		t.Fatal("failed boot exposed a service")
	}
}

type sampleService interface{ Name() string }
type serviceName string

func (s *serviceName) Name() string { return string(*s) }

func TestServicesAreTypedAndAppLocal(t *testing.T) {
	var saved ProviderContext
	makeApp := func(name serviceName) AppEngine {
		return Configure(WithProviders([]Provider{ProviderFunc(func(c *ProviderContext) error {
			saved = *c
			var nilService *serviceName
			if c.Register[sampleService](nilService) == nil {
				t.Fatal("typed nil was accepted")
			}
			if err := c.Register[sampleService](&name); err != nil {
				return err
			}
			if c.Register[sampleService](&name) == nil {
				t.Fatal("duplicate was accepted")
			}
			if replaced, err := c.RegisterIfAbsent[sampleService](&name); replaced || err != nil {
				t.Fatalf("fallback registration = %v, %v", replaced, err)
			}
			return nil
		})}))
	}
	var engines []AppEngine
	for _, name := range []serviceName{"first", "second"} {
		engine := makeApp(name)
		var group sync.WaitGroup
		for range 6 {
			group.Go(func() {
				if err := engine.Boot(); err != nil {
					t.Error(err)
				}
			})
		}
		group.Wait()
		got, err := NewContext(engine, nil, nil).Services().Require[sampleService]()
		if err != nil || got.Name() != string(name) {
			t.Fatalf("service = %v, %v", got, err)
		}
		if _, err := engine.Services().Require[*serviceName](); !errors.Is(err, ErrServiceNotFound) {
			t.Fatalf("concrete lookup error = %v", err)
		}
		if saved.Register(42) == nil {
			t.Fatal("late registration succeeded")
		}
		engines = append(engines, engine)
	}
	for i := len(engines) - 1; i >= 0; i-- {
		engine := engines[i]
		want := []string{"first", "second"}[i]
		if got, err := engine.Services().Require[sampleService](); err != nil || got.Name() != want {
			t.Fatalf("live app %d service = %v, %v", i, got, err)
		}
		if err := engine.Shutdown(context.Background()); err != nil {
			t.Fatal(err)
		}
		if _, ok := engine.Services().Lookup[sampleService](); ok {
			t.Fatal("closed app retained service")
		}
	}
	if _, ok := NewContext(nil, nil, nil).Services().Lookup[string](); ok {
		t.Fatal("context without an app resolved a service")
	}
}

type routesAtBoot struct{}

func (routesAtBoot) Provide(*ProviderContext) error { return nil }
func (routesAtBoot) AddRoutes() RouteCallback {
	return func(a App) { a.Router().Get("/plugin", noopHandler) }
}

func TestEarlyRouteDiscoveryIncludesProviderRoutesAfterBoot(t *testing.T) {
	engine := Configure(
		WithConfig(config.M{"app": config.M{"name": "test"}}),
		WithRoutes([]RouteCallback{func(a App) { a.Router().Get("/base", noopHandler) }}),
		WithProviders([]Provider{routesAtBoot{}}),
	)
	engine.PopulateRoutes()
	if routes := engine.Router().Routes(); len(routes) != 1 || routes[0].Path != "/base" {
		t.Fatalf("preboot routes = %v", routes)
	}

	handler := engine.Handler()
	if engine.Handler() != handler {
		t.Fatal("rebuilding the handler replaced the router stack")
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/plugin", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("plugin route status = %d", response.Code)
	}
}
