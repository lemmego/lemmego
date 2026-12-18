package oauth2

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"lemmego.org/app"
	"lemmego.org/config"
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

func TestConfigFromEnvDefaults(t *testing.T) {
	env := config.MapEnv(nil)
	defaults := ConfigFromEnv(env)
	if err := env.Err(); err != nil {
		t.Fatal(err)
	}
	if defaults.RoutePrefix != "/oauth" || defaults.KeyLength != 2048 || defaults.AccessTokenTTL != time.Hour ||
		!defaults.RequirePKCE || !defaults.RefreshRotation || defaults.Revocation != RevocationAlways {
		t.Fatalf("defaults = %#v", defaults)
	}
	if err := defaults.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
}

func TestConfigFromEnvReadsEveryVariable(t *testing.T) {
	env := config.MapEnv(map[string]string{
		"OAUTH_ROUTE_PREFIX":             "/tokens/",
		"OAUTH_ISSUER":                   "https://issuer.example",
		"OAUTH_AUDIENCE":                 "https://api.example",
		"OAUTH_KEYS_PATH":                "/secure/keys",
		"OAUTH_KEY_LENGTH":               "3072",
		"OAUTH_ACCESS_TOKEN_TTL":         "30m",
		"OAUTH_REFRESH_TOKEN_TTL":        "2h",
		"OAUTH_AUTH_CODE_TTL":            "45s",
		"OAUTH_DEVICE_CODE_TTL":          "12m",
		"OAUTH_PERSONAL_TOKEN_TTL":       "2160h",
		"OAUTH_REQUIRE_PKCE":             "false",
		"OAUTH_REFRESH_ROTATION":         "false",
		"OAUTH_REUSE_GRACE_PERIOD":       "3m",
		"OAUTH_REVOCATION":               " CACHED ",
		"OAUTH_SKIP_FIRST_PARTY_CONSENT": "false",
		"OAUTH_LOGIN_ROUTE":              "/sign-in",
		"OAUTH_MANAGEMENT_ROUTES":        "false",
		"OAUTH_CORS_ORIGINS":             "https://one.example, , https://two.example ",
		"OAUTH_PRUNE_AFTER_HOURS":        "24",
		"OAUTH_TABLE_PREFIX":             "auth_",
		"OAUTH_DEVICE_INTERVAL":          "9",
	})
	resolved := ConfigFromEnv(env)
	if err := env.Err(); err != nil {
		t.Fatal(err)
	}
	if err := resolved.Validate(); err != nil {
		t.Fatal(err)
	}
	if resolved.RoutePrefix != "/tokens" || resolved.Issuer != "https://issuer.example" || resolved.Audience != "https://api.example" || resolved.LoginRoute != "/sign-in" {
		t.Fatalf("resolved routes = %#v", resolved)
	}
	if resolved.RequirePKCE || resolved.RefreshRotation || resolved.SkipConsentForFirstParty || resolved.ManagementRoutes {
		t.Fatalf("boolean overrides were ignored: %#v", resolved)
	}
	if resolved.KeyLength != 3072 || resolved.KeysPath != "/secure/keys" || resolved.AccessTokenTTL != 30*time.Minute || resolved.RefreshTokenTTL != 2*time.Hour || resolved.AuthCodeTTL != 45*time.Second || resolved.DeviceCodeTTL != 12*time.Minute || resolved.PersonalTokenTTL != 90*24*time.Hour {
		t.Fatalf("key or duration overrides = %#v", resolved)
	}
	if resolved.ReuseGracePeriod != 3*time.Minute || resolved.Revocation != RevocationCached || resolved.PruneAfterHours != 24 || resolved.TablePrefix != "auth_" || resolved.DeviceInterval != 9 {
		t.Fatalf("policy overrides = %#v", resolved)
	}
	if strings.Join(resolved.CORSOrigins, "|") != "https://one.example|https://two.example" {
		t.Fatalf("CORS origins = %#v", resolved.CORSOrigins)
	}
}

// Every unreadable or unusable value is a problem against its own key, all
// of them at once rather than the first.
func TestUnusableValuesAreProblems(t *testing.T) {
	env := config.MapEnv(map[string]string{
		"OAUTH_ACCESS_TOKEN_TTL": "soon",
		"OAUTH_REVOCATION":       "sometimes",
		"OAUTH_KEY_LENGTH":       "lots",
	})
	ConfigFromEnv(env)
	ps := problemKeys(t, env.Err())
	for _, key := range []string{"OAUTH_ACCESS_TOKEN_TTL", "OAUTH_REVOCATION", "OAUTH_KEY_LENGTH"} {
		if _, ok := ps[key]; !ok {
			t.Errorf("no problem for %s; got %v", key, ps)
		}
	}

	for key, mutate := range map[string]func(*Config){
		"OAUTH_ROUTE_PREFIX":     func(c *Config) { c.RoutePrefix = "oauth" },
		"OAUTH_KEY_LENGTH":       func(c *Config) { c.KeyLength = 1024 },
		"OAUTH_TABLE_PREFIX":     func(c *Config) { c.TablePrefix = "oauth;drop" },
		"OAUTH_ACCESS_TOKEN_TTL": func(c *Config) { c.AccessTokenTTL = 0 },
		"OAUTH_AUTH_CODE_TTL":    func(c *Config) { c.AuthCodeTTL = -time.Second },
		"OAUTH_REVOCATION":       func(c *Config) { c.Revocation = "sometimes" },
	} {
		cfg := DefaultConfig()
		mutate(&cfg)
		if _, ok := problemKeys(t, cfg.Validate())[key]; !ok {
			t.Errorf("Validate accepted a bad %s", key)
		}
	}
	root := DefaultConfig()
	root.RoutePrefix = "/"
	if p, ok := problemKeys(t, root.Validate())["OAUTH_ROUTE_PREFIX"]; !ok || !strings.Contains(p.Reason, "must not be /") {
		t.Errorf("a root prefix was accepted: %v", p)
	}
}

// bootConfig boots an application with the provider and returns the
// *oauth2.Config it resolved.
func bootConfig(t *testing.T, env map[string]string, configure func(*Config, *app.ConfigContext)) *Config {
	t.Helper()
	keysDir := t.TempDir()
	if err := WriteKey(keysDir, sharedTestKey(t)); err != nil {
		t.Fatal(err)
	}
	env["OAUTH_KEYS_PATH"] = keysDir
	engine := app.Configure(app.WithEnv(env))
	engine.WithProviders([]app.Provider{&Provider{Configure: configure, Store: NewMemoryStore()}})
	if err := engine.Boot(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = engine.Shutdown(context.Background()) })
	return app.Get[*Config](engine)
}

// The regression the Configure hook exists for: the old Config field was
// merged field by field, so a provider that set only its issuer handed over
// a RequirePKCE and a RefreshRotation of false — turning off PKCE and
// refresh-token rotation without a word. A hook that sets one field leaves
// every other where the defaults and the environment put it.
func TestAHookSettingOneFieldLeavesPKCEAndRotationOn(t *testing.T) {
	cfg := bootConfig(t, map[string]string{"OAUTH_ISSUER": "", "OAUTH_REQUIRE_PKCE": "", "OAUTH_REFRESH_ROTATION": ""},
		func(cfg *Config, _ *app.ConfigContext) {
			cfg.Issuer = "https://auth.example.test"
		})
	if !cfg.RequirePKCE || !cfg.RefreshRotation {
		t.Errorf("RequirePKCE=%v RefreshRotation=%v after a hook that set only the issuer; both must stay on",
			cfg.RequirePKCE, cfg.RefreshRotation)
	}
	if cfg.Issuer != "https://auth.example.test" || cfg.Audience != "https://auth.example.test" {
		t.Errorf("issuer = %q, audience = %q", cfg.Issuer, cfg.Audience)
	}
}

// With no OAUTH_ISSUER the issuer is the application's URL, and OAUTH_ISSUER
// wins over it; the hook sees the result.
func TestTheIssuerFallsBackToTheAppURL(t *testing.T) {
	var seen string
	cfg := bootConfig(t, map[string]string{"APP_URL": "https://app.example.test", "OAUTH_ISSUER": ""}, func(cfg *Config, _ *app.ConfigContext) {
		seen = cfg.Issuer
	})
	if seen != "https://app.example.test" || cfg.Issuer != "https://app.example.test" {
		t.Errorf("issuer = %q (hook saw %q), want APP_URL", cfg.Issuer, seen)
	}
	cfg = bootConfig(t, map[string]string{"APP_URL": "https://app.example.test", "OAUTH_ISSUER": "https://auth.example.test"}, nil)
	if cfg.Issuer != "https://auth.example.test" {
		t.Errorf("issuer = %q, want OAUTH_ISSUER", cfg.Issuer)
	}
}

func TestConfigURLBuildersUseIssuerAndResolvedRoutePrefix(t *testing.T) {
	cfg := &Config{Issuer: "https://issuer.example/", RoutePrefix: "/oauth"}
	if got := cfg.URL("/authorize"); got != "https://issuer.example/oauth/authorize" {
		t.Fatalf("URL = %q", got)
	}
	if got := cfg.RootURL("/.well-known/oauth-authorization-server"); got != "https://issuer.example/.well-known/oauth-authorization-server" {
		t.Fatalf("RootURL = %q", got)
	}
}
