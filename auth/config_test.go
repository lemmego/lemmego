package auth

import (
	"errors"
	"testing"
	"time"

	"lemmego.org/app"
	"lemmego.org/config"
)

func TestConfigFromEnvDefaults(t *testing.T) {
	env := config.MapEnv(nil)
	cfg := ConfigFromEnv(env)
	if err := env.Err(); err != nil {
		t.Fatal(err)
	}
	if cfg != DefaultConfig() || cfg.JwtExpiration != 24*time.Hour || cfg.HomeRoute != "/home" || cfg.DisableSession {
		t.Errorf("defaults = %+v", cfg)
	}
}

func TestConfigFromEnvReadsEveryVariable(t *testing.T) {
	env := config.MapEnv(map[string]string{
		"JWT_SECRET":             "jwt-secret",
		"APP_KEY":                "app-key",
		"JWT_EXPIRATION":         "2h",
		"AUTH_LOGIN_ROUTE":       "/login",
		"AUTH_HOME_ROUTE":        "/dashboard",
		"APP_URL":                "https://productshore.test",
		"AUTH_DISABLE_SESSION":   "true",
		"AUTH_REMEMBER_LIFETIME": "336h",
	})
	cfg := ConfigFromEnv(env)
	if err := env.Err(); err != nil {
		t.Fatal(err)
	}
	want := Config{JwtSecret: "jwt-secret", JwtExpiration: 2 * time.Hour, LoginRoute: "/login",
		HomeRoute: "/dashboard", AppURL: "https://productshore.test", DisableSession: true,
		RememberLifetime: 14 * 24 * time.Hour}
	if cfg != want {
		t.Errorf("config = %+v\nwant     %+v", cfg, want)
	}

	if got := ConfigFromEnv(config.MapEnv(map[string]string{"APP_KEY": "app-key"})).JwtSecret; got != "app-key" {
		t.Errorf("with no JWT_SECRET the secret is %q, want APP_KEY", got)
	}

	bad := config.MapEnv(map[string]string{"JWT_EXPIRATION": "a day", "AUTH_DISABLE_SESSION": "maybe"})
	ConfigFromEnv(bad)
	var problems config.Problems
	if !errors.As(bad.Err(), &problems) || len(problems) != 2 {
		t.Errorf("problems = %v, want JWT_EXPIRATION and AUTH_DISABLE_SESSION", bad.Err())
	}
	zero := DefaultConfig()
	zero.JwtExpiration = 0
	if zero.Validate() == nil {
		t.Error("Validate accepted a JWT that expires at once")
	}
}

// bootAuth boots the auth provider alone, sessions off, and returns the
// resolved configuration and the Auth it built.
func bootAuth(t *testing.T, env map[string]string, configure func(*Config, *app.ConfigContext), opts ...app.OptFunc) (*Config, *Auth) {
	t.Helper()
	env["AUTH_DISABLE_SESSION"] = "true"
	a := app.Configure(append([]app.OptFunc{app.WithEnv(env)}, opts...)...)
	a.WithProviders([]app.Provider{&Provider{Configure: configure}})
	if err := a.Boot(); err != nil {
		t.Fatal(err)
	}
	return app.Get[*Config](a), Get(a)
}

// With sessions disabled, an empty JWT secret leaves nothing able to
// authenticate, so the secret falls back to APP_KEY — which `lemmego new`
// always populates — and JWT_SECRET, when set, wins over it.
func TestTheJWTSecretFallsBackToAppKey(t *testing.T) {
	cfg, a := bootAuth(t, map[string]string{"APP_KEY": "base64:app-key", "JWT_SECRET": ""}, nil)
	if cfg.JwtSecret != "base64:app-key" || string(a.jwtSecret) != "base64:app-key" {
		t.Errorf("secret = %q (signing with %q), want APP_KEY", cfg.JwtSecret, a.jwtSecret)
	}

	cfg, a = bootAuth(t, map[string]string{"APP_KEY": "base64:app-key", "JWT_SECRET": "jwt-secret"}, nil)
	if cfg.JwtSecret != "jwt-secret" || string(a.jwtSecret) != "jwt-secret" {
		t.Errorf("secret = %q (signing with %q), want JWT_SECRET", cfg.JwtSecret, a.jwtSecret)
	}

	// The fallback is the application's resolved key, so a WithAppConfig
	// hook that sets it is followed too.
	cfg, _ = bootAuth(t, map[string]string{"APP_KEY": "", "JWT_SECRET": ""}, nil,
		app.WithAppConfig(func(c *app.Config, _ *app.ConfigContext) { c.Key = "from-hook" }))
	if cfg.JwtSecret != "from-hook" {
		t.Errorf("secret = %q, want the application's resolved key", cfg.JwtSecret)
	}
}

// defaults < env < Configure < overrides, and the Auth uses the result.
func TestConfigureHookPrecedence(t *testing.T) {
	var seen string
	cfg, a := bootAuth(t, map[string]string{"AUTH_HOME_ROUTE": "/from-env", "AUTH_LOGIN_ROUTE": "/sign-in", "APP_URL": "https://productshore.test"},
		func(cfg *Config, _ *app.ConfigContext) {
			seen = cfg.HomeRoute
			cfg.HomeRoute = "/from-hook"
			cfg.JwtExpiration = time.Minute
		},
		app.WithOverride(func(cfg *Config) { cfg.LoginRoute = "/from-override" }))
	if seen != "/from-env" {
		t.Errorf("the hook saw %q, want the environment's", seen)
	}
	if cfg.HomeRoute != "/from-hook" || cfg.LoginRoute != "/from-override" || cfg.AppURL != "https://productshore.test" {
		t.Errorf("resolved = %+v", cfg)
	}
	if a.homeRoute != "/from-hook" || a.loginRoute != "/from-override" || a.jwtExpiration != time.Minute {
		t.Errorf("auth = home %q login %q expiration %s", a.homeRoute, a.loginRoute, a.jwtExpiration)
	}
}
