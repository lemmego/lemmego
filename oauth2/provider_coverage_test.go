package oauth2

import (
	"context"
	"errors"
	"testing"

	"lemmego.org/app"
	"lemmego.org/config"
)

func TestProviderBootsWithProvidedStoreAndMountsRoutes(t *testing.T) {
	keysDir := t.TempDir()
	key, err := GenerateKey(2048)
	if err != nil {
		t.Fatal(err)
	}
	if err := WriteKey(keysDir, key); err != nil {
		t.Fatal(err)
	}
	store := NewMemoryStore()
	provider := &Provider{Configure: func(cfg *Config, _ *app.ConfigContext) {
		cfg.Issuer, cfg.KeysPath, cfg.ManagementRoutes = "https://auth.example.test", keysDir, true
	}, Store: store}
	engine := app.Configure(
		app.WithConfig(config.M{"app": config.M{"name": "oauth-test", "env": "test", "port": 0}}),
		app.WithProviders([]app.Provider{provider}),
	)
	if err := engine.Boot(); err != nil {
		t.Fatalf("Boot() = %v", err)
	}
	t.Cleanup(func() { _ = engine.Shutdown(context.Background()) })
	if provider.Server() == nil {
		t.Fatal("Provider.Server() was nil after a successful boot")
	}
	if registered, ok := app.Lookup[Store](engine); !ok || registered != store {
		t.Fatal("provider did not register its configured store")
	}
	if registered, ok := app.Lookup[*Config](engine); !ok || registered.Issuer != "https://auth.example.test" {
		t.Fatal("provider did not register its resolved config")
	}

	engine.PopulateRoutes()
	got := map[string]bool{}
	for _, route := range engine.Router().Routes() {
		got[route.Method+" "+route.Path] = true
	}
	for _, route := range []string{
		"GET /oauth/authorize", "POST /oauth/authorize", "GET /oauth/device",
		"POST /oauth/device", "GET /oauth/clients", "POST /oauth/clients",
		"POST /oauth/clients/revoke",
	} {
		if !got[route] {
			t.Errorf("provider did not mount %s", route)
		}
	}
}

func TestProviderStoreResolutionUsesOverridesThenAppRegistration(t *testing.T) {
	cfg := defaultConfig()
	want := NewMemoryStore()
	provider := &Provider{Store: want}
	if got, err := provider.resolveStore(nil, cfg); err != nil || got != want {
		t.Fatalf("explicit store resolution = %T, %v", got, err)
	}

	registered := NewMemoryStore()
	engine := app.Configure(app.WithProviders([]app.Provider{
		app.ProviderFunc(func(ctx *app.ProviderContext) error { return ctx.Register[Store](registered) }),
	}))
	if err := engine.Boot(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = engine.Shutdown(context.Background()) })
	provider.Store = nil
	if got, err := provider.resolveStore(engine, cfg); err != nil || got != registered {
		t.Fatalf("app-registered store resolution = %T, %v", got, err)
	}

	noStore := app.Configure()
	if _, err := provider.resolveStore(noStore, cfg); !errors.Is(err, errNoDatabase) {
		t.Fatalf("missing database resolution = %v, want errNoDatabase", err)
	}
}

func TestProviderReportsInvalidConfigAndMissingSigningKeys(t *testing.T) {
	invalid := &Provider{Configure: func(cfg *Config, _ *app.ConfigContext) { cfg.RoutePrefix = "oauth" }, Store: NewMemoryStore()}
	engine := app.Configure(app.WithConfig(config.M{"app": config.M{"env": "test"}}))
	engine.WithProviders([]app.Provider{invalid})
	if err := engine.Boot(); err == nil {
		t.Fatal("Provider.Provide() accepted an invalid route prefix")
	}

}

func TestEnvironmentKeySourceLoadsTheActiveAndRetiredKeys(t *testing.T) {
	if keys, err := (EnvKeySource{}).Load(); err == nil || keys != nil {
		t.Fatalf("empty environment key source = %v, %v", keys, err)
	}

	key, err := GenerateKey(2048)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := EncodePrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	keys, err := (EnvKeySource{Private: string(encoded), Retired: []string{string(encoded)}}).Load()
	if err != nil || len(keys) != 2 {
		t.Fatalf("environment key source returned %d keys, %v", len(keys), err)
	}
	if _, err := (EnvKeySource{Private: "not a key"}).Load(); err == nil {
		t.Fatal("environment key source accepted invalid PEM")
	}
	if _, err := (EnvKeySource{Private: string(encoded), Retired: []string{"not a key"}}).Load(); err == nil {
		t.Fatal("environment key source accepted an invalid retired key")
	}
}

// A route definition resolves the provider from the application it belongs
// to, with no wrapper registering it and no package-level reference.
func TestABootedAppResolvesTheProvider(t *testing.T) {
	keysDir := t.TempDir()
	key, err := GenerateKey(2048)
	if err != nil {
		t.Fatal(err)
	}
	if err := WriteKey(keysDir, key); err != nil {
		t.Fatal(err)
	}
	provider := &Provider{Configure: func(cfg *Config, _ *app.ConfigContext) {
		cfg.Issuer, cfg.KeysPath = "https://auth.example.test", keysDir
	}, Store: NewMemoryStore()}

	var fromRoutes *Provider
	engine := app.Configure(
		app.WithConfig(config.M{"app": config.M{"name": "oauth-test", "env": "test", "port": 0}}),
		app.WithProviders([]app.Provider{provider}),
		app.WithRoutes([]app.RouteCallback{func(a app.App) {
			fromRoutes, _ = Get(a)
		}}),
	)
	if err := engine.Boot(); err != nil {
		t.Fatalf("Boot() = %v", err)
	}
	t.Cleanup(func() { _ = engine.Shutdown(context.Background()) })

	if got, ok := Get(engine); !ok || got != provider {
		t.Fatalf("Get = %v, %v; want the provider listed in the application", got, ok)
	}
	if server, ok := app.Lookup[*Server](engine); !ok || server != provider.Server() {
		t.Error("the provider's server is not the one in the container")
	}
	engine.PopulateRoutes()
	if fromRoutes != provider {
		t.Error("a route definition could not resolve the provider")
	}
	if _, ok := Get(nil); ok {
		t.Error("Get(nil) found a provider")
	}
}
