package cache_test

import (
	"context"
	"testing"
	"time"

	"lemmego.org/app"
	"lemmego.org/cache"
	_ "lemmego.org/cache/drivers"
)

// A project that sets no CACHE_* variable still gets a working cache.
// Provide returning an error aborts the boot, and "you did not configure me"
// is not a reason to stop an application starting.
func TestProvideWithoutConfigurationStillWorks(t *testing.T) {
	a := newTestApp(t, nil)

	provider := &cache.Provider{Configure: func(cfg *cache.Config, _ *app.ConfigContext) { cfg.Driver = "memory" }}
	a.WithProviders([]app.Provider{provider})
	if err := a.Boot(); err != nil {
		t.Fatalf("Provide() error = %v", err)
	}
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })

	c := provider.Cache()
	if c == nil {
		t.Fatal("Provide() registered no cache")
	}

	ctx := context.Background()
	if err := c.Put(ctx, "k", 1, time.Minute); err != nil {
		t.Fatalf("the cache does not work: %v", err)
	}
}

// Configuration that is present but wrong is a different matter: it is a
// mistake someone made, and it should stop the boot rather than be guessed at.
func TestProvideRejectsInvalidConfiguration(t *testing.T) {
	a := newTestApp(t, map[string]string{"CACHE_DRIVER": "memcached"})

	provider := &cache.Provider{}
	a.WithProviders([]app.Provider{provider})
	err := a.Boot()
	if err == nil {
		t.Fatal("Provide() accepted an unregistered driver")
	}
}

func TestProvideInstallsTheGlobalAndTheService(t *testing.T) {
	cache.SetGlobal(nil)
	t.Cleanup(func() { cache.SetGlobal(nil) })

	a := newTestApp(t, map[string]string{"CACHE_DRIVER": "memory", "CACHE_PREFIX": "app:"})
	provider := &cache.Provider{}
	a.WithProviders([]app.Provider{provider})
	if err := a.Boot(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })

	if cache.Global() == nil {
		t.Error("Provide() did not install the global used by the package functions")
	}
	if cache.FromApp(a) == nil {
		t.Error("Provide() did not register the cache as a service")
	}

	ctx := context.Background()
	if err := cache.Put(ctx, "via-facade", "value", time.Minute); err != nil {
		t.Fatalf("the facade does not reach the provided cache: %v", err)
	}
	if got, found, _ := cache.FromApp(a).GetAs[string](ctx, "via-facade"); !found || got != "value" {
		t.Error("the facade and the service are not the same cache")
	}
}

// Shutting down must not clear a global another provider has since installed.
func TestShutdownOnlyClearsItsOwnGlobal(t *testing.T) {
	a := newTestApp(t, map[string]string{"CACHE_DRIVER": "memory"})
	first := &cache.Provider{}
	a.WithProviders([]app.Provider{first})
	if err := a.Boot(); err != nil {
		t.Fatal(err)
	}

	replacement := cache.New(cache.Global().Store())
	cache.SetGlobal(replacement)
	t.Cleanup(func() { cache.SetGlobal(nil) })

	if err := first.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown() error = %v", err)
	}
	if cache.Global() != replacement {
		t.Error("Shutdown() cleared a global it did not install")
	}
}

func TestShutdownIsIdempotent(t *testing.T) {
	a := newTestApp(t, map[string]string{"CACHE_DRIVER": "memory"})
	provider := &cache.Provider{}
	a.WithProviders([]app.Provider{provider})
	if err := a.Boot(); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	if err := provider.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	if err := provider.Shutdown(ctx); err != nil {
		t.Errorf("second Shutdown() error = %v", err)
	}
}

func TestProviderContributesCommands(t *testing.T) {
	provider := &cache.Provider{}
	if got := len(provider.AddCommands()); got != 3 {
		t.Errorf("AddCommands() = %d, want 3 (clear, forget, prune)", got)
	}
}

// newTestApp builds an app whose environment holds just the cache
// variables given, every other CACHE_* unset whatever the process says.
func newTestApp(t *testing.T, env map[string]string) app.AppEngine {
	t.Helper()

	values := map[string]string{}
	for _, key := range []string{"CACHE_DRIVER", "CACHE_PREFIX", "CACHE_TTL", "CACHE_CODEC", "CACHE_EVENTS", "CACHE_LENIENT", "CACHE_FILE_PATH"} {
		values[key] = ""
	}
	for key, value := range env {
		values[key] = value
	}
	if values["CACHE_FILE_PATH"] == "" {
		values["CACHE_FILE_PATH"] = t.TempDir()
	}
	return app.Configure(app.WithEnv(values))
}
