package session_test

import (
	"errors"
	"net/http"
	"testing"
	"time"

	"lemmego.org/config"
	"lemmego.org/session"
)

func problemKeys(t *testing.T, env *config.Env) map[string]config.Problem {
	t.Helper()
	keys := map[string]config.Problem{}
	var problems config.Problems
	if err := env.Err(); err != nil && !errors.As(err, &problems) {
		t.Fatalf("Err() = %T", err)
	}
	for _, p := range problems {
		keys[p.Key] = p
	}
	return keys
}

// With nothing set, the session is what a scaffolded application has always
// had: files, two hours, a host-only lax cookie named lemmego_session.
func TestConfigFromEnvDefaults(t *testing.T) {
	env := config.MapEnv(nil)
	cfg := session.ConfigFromEnv(env)
	if ps := problemKeys(t, env); len(ps) != 0 {
		t.Fatalf("problems: %v", ps)
	}
	want := session.DefaultConfig()
	if cfg.Driver != want.Driver || cfg.Lifetime != 120*time.Minute || cfg.Files != "./storage/session" || cfg.Cookie != want.Cookie {
		t.Errorf("config = %+v, want %+v", cfg, want)
	}
	if cfg.Cookie.Name != "lemmego_session" || cfg.Cookie.Secure || !cfg.Cookie.HTTPOnly || cfg.Cookie.SameSite != http.SameSiteLaxMode {
		t.Errorf("cookie = %+v", cfg.Cookie)
	}
	if err := cfg.Validate(); err != nil {
		t.Errorf("Validate: %v", err)
	}
}

// Each variable reaches its field, SESSION_COOKIE as a prefix of the cookie's
// name and SESSION_LIFETIME as bare minutes.
func TestConfigFromEnvReadsEveryVariable(t *testing.T) {
	env := config.MapEnv(map[string]string{
		"SESSION_DRIVER":          "redis",
		"SESSION_LIFETIME":        "45",
		"SESSION_EXPIRE_ON_CLOSE": "true",
		"SESSION_FILES":           "/srv/sessions",
		"SESSION_COOKIE":          "acme",
		"SESSION_DOMAIN":          "acme.test",
		"SESSION_PATH":            "/app",
		"SESSION_HTTP_ONLY":       "false",
		"SESSION_SECURE_COOKIE":   "true",
		"SESSION_SAME_SITE":       "strict",
		"REDIS_HOST":              "cache.internal",
		"REDIS_PORT":              "6380",
	})
	cfg := session.ConfigFromEnv(env)
	if ps := problemKeys(t, env); len(ps) != 0 {
		t.Fatalf("problems: %v", ps)
	}
	want := session.Config{
		Driver: "redis", Lifetime: 45 * time.Minute, ExpireOnClose: true, Files: "/srv/sessions",
		Cookie: session.CookieConfig{Name: "acme_session", Domain: "acme.test", Path: "/app", HTTPOnly: false, Secure: true, SameSite: http.SameSiteStrictMode},
		Redis:  config.RedisSettings{Host: "cache.internal", Port: 6380},
	}
	if cfg != want {
		t.Errorf("config = %+v\nwant     %+v", cfg, want)
	}
	if cookie := cfg.SessionCookie(); cookie.Persist || cookie.Name != "acme_session" {
		t.Errorf("SessionCookie() = %+v, want a non-persistent acme_session", cookie)
	}
}

// The cookie is Secure by default in production, and SESSION_SECURE_COOKIE
// still decides when it is set.
func TestTheCookieIsSecureByDefaultInProduction(t *testing.T) {
	if !session.ConfigFromEnv(config.MapEnv(map[string]string{"APP_ENV": "production"})).Cookie.Secure {
		t.Error("a production cookie is not Secure by default")
	}
	if session.ConfigFromEnv(config.MapEnv(map[string]string{"APP_ENV": "production", "SESSION_SECURE_COOKIE": "false"})).Cookie.Secure {
		t.Error("SESSION_SECURE_COOKIE=false did not win in production")
	}
}

// Unreadable values are problems against their own keys, and the build
// carries on with the defaults.
func TestUnreadableValuesAreProblems(t *testing.T) {
	env := config.MapEnv(map[string]string{
		"SESSION_LIFETIME":  "2 hrs",
		"SESSION_DRIVER":    "memcached",
		"SESSION_SAME_SITE": "sometimes",
		"SESSION_HTTP_ONLY": "maybe",
	})
	cfg := session.ConfigFromEnv(env)
	ps := problemKeys(t, env)
	for _, key := range []string{"SESSION_LIFETIME", "SESSION_DRIVER", "SESSION_SAME_SITE", "SESSION_HTTP_ONLY"} {
		if _, ok := ps[key]; !ok {
			t.Errorf("no problem for %s; got %v", key, ps)
		}
	}
	if got := ps["SESSION_LIFETIME"]; got.Value != "2 hrs" {
		t.Errorf("SESSION_LIFETIME problem = %+v", got)
	}
	if cfg.Lifetime != 120*time.Minute {
		t.Errorf("an unreadable lifetime left %v, want the default", cfg.Lifetime)
	}
}

// A SameSite=None cookie that is not Secure is dropped by every current
// browser, which signs everybody out with nothing in the log.
func TestValidateRefusesAnInsecureSameSiteNoneCookie(t *testing.T) {
	cfg := session.ConfigFromEnv(config.MapEnv(map[string]string{"SESSION_SAME_SITE": "none"}))
	var problems config.Problems
	if err := cfg.Validate(); !errors.As(err, &problems) || problems[0].Key != "SESSION_SAME_SITE" {
		t.Errorf("Validate() = %v, want a SESSION_SAME_SITE problem", err)
	}
	cfg.Cookie.Secure = true
	if err := cfg.Validate(); err != nil {
		t.Errorf("Validate() with Secure = %v", err)
	}
}
