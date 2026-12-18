package session

import (
	"net/http"
	"time"

	"github.com/alexedwards/scs/v2"
	"lemmego.org/config"
)

// Config is how the application keeps sessions: where they are stored, how
// long they last, and the cookie that carries them. The session provider
// resolves it in the configure phase and publishes it as *session.Config,
// which auth, the CSRF middleware and tenancy read too, so the session cookie
// and the cookies issued beside it agree.
type Config struct {
	// Driver is where sessions are stored: memory, file, redis or database.
	// SESSION_DRIVER, default file.
	Driver string
	// Lifetime is how long a session lives. SESSION_LIFETIME, a duration
	// ("2h") or bare minutes ("120"); default 120 minutes.
	Lifetime time.Duration
	// ExpireOnClose makes the cookie a browser-session cookie, gone when the
	// browser closes. SESSION_EXPIRE_ON_CLOSE, default false.
	ExpireOnClose bool
	// Files is the file driver's directory. SESSION_FILES, default
	// ./storage/session.
	Files string
	// Cookie is the session cookie.
	Cookie CookieConfig
	// Redis is the redis driver's connection: the shared REDIS_* settings.
	Redis config.RedisSettings
}

// CookieConfig is the session cookie.
type CookieConfig struct {
	// Name is SESSION_COOKIE followed by "_session" — "lemmego_session" by
	// default — as the scaffold's configuration has always named it.
	Name string
	// Domain is SESSION_DOMAIN, default empty: a host-only cookie. A
	// multi-tenant application must leave it empty.
	Domain string
	// Path is SESSION_PATH, default "/".
	Path string
	// HTTPOnly is SESSION_HTTP_ONLY, default true.
	HTTPOnly bool
	// Secure is SESSION_SECURE_COOKIE, default true when APP_ENV is
	// production and false otherwise.
	Secure bool
	// SameSite is SESSION_SAME_SITE: lax (the default), strict or none.
	SameSite http.SameSite
}

// DefaultConfig is the file driver, a 120-minute lifetime and a host-only,
// HTTP-only, SameSite=Lax cookie named lemmego_session.
func DefaultConfig() Config {
	return Config{
		Driver:   DriverFile,
		Lifetime: 120 * time.Minute,
		Files:    "./storage/session",
		Cookie: CookieConfig{
			Name:     "lemmego_session",
			Path:     "/",
			HTTPOnly: true,
			SameSite: http.SameSiteLaxMode,
		},
		Redis: config.RedisSettings{Host: "localhost", Port: 6379},
	}
}

// ConfigFromEnv reads the session configuration from SESSION_DRIVER,
// SESSION_LIFETIME, SESSION_EXPIRE_ON_CLOSE, SESSION_FILES, SESSION_COOKIE,
// SESSION_DOMAIN, SESSION_PATH, SESSION_HTTP_ONLY, SESSION_SECURE_COOKIE,
// SESSION_SAME_SITE and the shared REDIS_* settings, starting from
// DefaultConfig. The cookie is Secure by default when APP_ENV is production.
func ConfigFromEnv(env *config.Env) Config {
	cfg := DefaultConfig()
	cfg.Driver = env.OneOf("SESSION_DRIVER", cfg.Driver, DriverMemory, DriverFile, DriverRedis, DriverDatabase)
	cfg.Lifetime = env.Value("SESSION_LIFETIME", cfg.Lifetime, config.DurationOrMinutes)
	cfg.ExpireOnClose = env.Bool("SESSION_EXPIRE_ON_CLOSE", cfg.ExpireOnClose)
	cfg.Files = env.String("SESSION_FILES", cfg.Files)
	if prefix, ok := env.Lookup("SESSION_COOKIE"); ok {
		cfg.Cookie.Name = prefix + "_session"
	}
	cfg.Cookie.Domain = env.String("SESSION_DOMAIN", cfg.Cookie.Domain)
	cfg.Cookie.Path = env.String("SESSION_PATH", cfg.Cookie.Path)
	cfg.Cookie.HTTPOnly = env.Bool("SESSION_HTTP_ONLY", cfg.Cookie.HTTPOnly)
	cfg.Cookie.Secure = env.Bool("SESSION_SECURE_COOKIE", env.String("APP_ENV", "") == "production")
	cfg.Cookie.SameSite = env.Value("SESSION_SAME_SITE", cfg.Cookie.SameSite, config.ParseSameSite)
	cfg.Redis = config.SharedRedis(env)
	return cfg
}

// Validate reports a session configuration no browser or store will honour.
func (c *Config) Validate() error {
	var problems config.Problems
	add := func(key, value, reason string) {
		problems = append(problems, config.Problem{Key: key, Value: value, Reason: reason})
	}
	switch c.Driver {
	case DriverMemory, DriverFile, DriverRedis, DriverDatabase:
	default:
		add("SESSION_DRIVER", c.Driver, "not one of memory, file, redis, database")
	}
	if c.Lifetime <= 0 {
		add("SESSION_LIFETIME", c.Lifetime.String(), "must be longer than zero")
	}
	if c.Cookie.Name == "" {
		add("SESSION_COOKIE", "", "the session cookie needs a name")
	}
	if c.Driver == DriverFile && c.Files == "" {
		add("SESSION_FILES", "", "the file driver needs a directory")
	}
	if c.Cookie.SameSite == http.SameSiteNoneMode && !c.Cookie.Secure {
		add("SESSION_SAME_SITE", "none", "needs SESSION_SECURE_COOKIE=true: browsers drop a SameSite=None cookie that is not Secure")
	}
	if len(problems) == 0 {
		return nil
	}
	return problems
}

// SessionCookie is the cookie as scs takes it. Persist is the opposite of
// ExpireOnClose.
func (c *Config) SessionCookie() scs.SessionCookie {
	return scs.SessionCookie{
		Name:     c.Cookie.Name,
		Domain:   c.Cookie.Domain,
		HttpOnly: c.Cookie.HTTPOnly,
		Path:     c.Cookie.Path,
		Persist:  !c.ExpireOnClose,
		SameSite: c.Cookie.SameSite,
		Secure:   c.Cookie.Secure,
	}
}
