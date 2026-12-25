package auth

import (
	"time"

	"lemmego.org/app"
	"lemmego.org/config"
)

// Config is how the auth provider authenticates: the JWT it signs, where it
// sends a visitor, where the application is reachable, and whether sessions
// take part. The provider resolves it in the configure phase and publishes it
// as *auth.Config.
//
// The cookie the JWT travels in takes its path, domain, Secure, HttpOnly and
// SameSite from *session.Config, so the two cookies agree. What only code
// can say — the Users, the social providers — stays in the Provider.
type Config struct {
	// JwtSecret signs and verifies the JWT. JWT_SECRET, falling back to
	// APP_KEY, which `lemmego new` always populates: an empty secret with
	// sessions disabled would leave nothing able to authenticate.
	JwtSecret string `secret:"true"`

	// JwtExpiration is how long a minted JWT lives. JWT_EXPIRATION, a
	// duration such as "24h"; default 24 hours.
	JwtExpiration time.Duration

	// LoginRoute is where Protected sends a browser that is not signed in,
	// remembering the page it asked for (see Intended). Empty keeps the 401
	// for every request. A request that wants JSON always gets the 401: a
	// script following a redirect to a login page reads HTML it cannot use.
	// AUTH_LOGIN_ROUTE.
	LoginRoute string

	// HomeRoute is where Guest sends a visitor who is already signed in.
	// AUTH_HOME_ROUTE, default /home.
	HomeRoute string

	// AppURL is where this application is reachable, used to build a social
	// provider's redirect URI, which has to match what was registered with
	// the provider exactly — deriving it from the request's Host would mean
	// a proxy that rewrites Host silently breaks every sign-in. APP_URL.
	AppURL string

	// DisableSession authenticates by JWT alone, for an API with no cookie
	// jar to renew. A bearer token cannot be revoked before it expires.
	// AUTH_DISABLE_SESSION.
	DisableSession bool

	// RememberLifetime is how long a remember-me token lasts from the
	// sign-in that issued it, judged by the application's clock: each use
	// replaces the token but keeps its expiry. AUTH_REMEMBER_LIFETIME, a
	// duration such as "720h"; default 30 days.
	RememberLifetime time.Duration
}

// DefaultConfig is the auth configuration with nothing set.
func DefaultConfig() Config {
	return Config{JwtExpiration: 24 * time.Hour, HomeRoute: "/home", RememberLifetime: DefaultRememberLifetime}
}

// ConfigFromEnv reads the auth configuration from JWT_SECRET (falling back
// to APP_KEY), JWT_EXPIRATION, AUTH_LOGIN_ROUTE, AUTH_HOME_ROUTE, APP_URL,
// AUTH_DISABLE_SESSION and AUTH_REMEMBER_LIFETIME, starting from DefaultConfig.
//
// The provider reads the same variables over the application's own
// configuration, so its fallbacks are the resolved APP_KEY and APP_URL —
// whatever a WithAppConfig hook made of them.
func ConfigFromEnv(env *config.Env) Config {
	cfg := DefaultConfig()
	cfg.JwtSecret = env.String("APP_KEY", "")
	cfg.AppURL = env.String("APP_URL", "")
	return readEnv(env, cfg)
}

func readEnv(env *config.Env, cfg Config) Config {
	cfg.JwtSecret = env.String("JWT_SECRET", cfg.JwtSecret)
	cfg.JwtExpiration = env.Duration("JWT_EXPIRATION", cfg.JwtExpiration)
	cfg.LoginRoute = env.String("AUTH_LOGIN_ROUTE", cfg.LoginRoute)
	cfg.HomeRoute = env.String("AUTH_HOME_ROUTE", cfg.HomeRoute)
	cfg.DisableSession = env.Bool("AUTH_DISABLE_SESSION", cfg.DisableSession)
	cfg.RememberLifetime = env.Duration("AUTH_REMEMBER_LIFETIME", cfg.RememberLifetime)
	return cfg
}

// Validate reports a configuration the provider cannot use.
func (c *Config) Validate() error {
	if c.JwtExpiration <= 0 {
		return config.Problem{Key: "JWT_EXPIRATION", Value: c.JwtExpiration.String(), Reason: "must be longer than zero"}
	}
	if c.RememberLifetime <= 0 {
		return config.Problem{Key: "AUTH_REMEMBER_LIFETIME", Value: c.RememberLifetime.String(), Reason: "must be longer than zero"}
	}
	return nil
}

// LoadConfig resolves the application's *auth.Config in the configure
// phase, over the application's key and URL.
func (ap *Provider) LoadConfig(c *app.ConfigContext) {
	appCfg := c.App()
	app.ResolveConfig(c, "auth", func(env *config.Env) Config {
		cfg := DefaultConfig()
		cfg.JwtSecret = appCfg.Key
		cfg.AppURL = appCfg.URL
		return readEnv(env, cfg)
	}, ap.Configure)
}
