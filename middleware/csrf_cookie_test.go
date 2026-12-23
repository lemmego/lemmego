package middleware

import (
	"testing"
	"time"

	"lemmego.org/app"
	sessionprovider "lemmego.org/providers/session"
)

func bootWithSession(t *testing.T, env map[string]string) app.App {
	t.Helper()
	a := app.Configure(app.WithEnv(env), app.WithProviders([]app.Provider{&sessionprovider.Provider{}}))
	if err := a.Boot(); err != nil {
		t.Fatal(err)
	}
	return a
}

// The token cookie used to read its lifetime straight out of a configuration
// map, so a project without a session section panicked on the first request
// that set it. Without a session it gets the defaults.
func TestTheTokenCookieWithoutASession(t *testing.T) {
	got := csrfCookieSettings(nil)
	if got.lifetime != defaultCSRFCookieLifetime || got.path != "/" || got.domain != "" || got.secure {
		t.Errorf("cookie = %+v, want the defaults", got)
	}

	a := app.Configure(app.WithEnv(map[string]string{"APP_ENV": "production"}))
	if err := a.Boot(); err != nil {
		t.Fatal(err)
	}
	if got := csrfCookieSettings(a); !got.secure || got.lifetime != defaultCSRFCookieLifetime {
		t.Errorf("cookie in production without a session = %+v, want Secure and the default lifetime", got)
	}
}

// The token lives as long as the session it protects and is sent wherever
// the session cookie is. SESSION_LIFETIME as bare minutes is how existing
// .env files spell it, and is what a scaffolded .env holds.
func TestTheTokenCookieFollowsTheSessionCookie(t *testing.T) {
	a := bootWithSession(t, map[string]string{
		"SESSION_DRIVER":        "memory",
		"SESSION_LIFETIME":      "45",
		"SESSION_PATH":          "/app",
		"SESSION_DOMAIN":        "example.test",
		"SESSION_SECURE_COOKIE": "true",
	})
	got := csrfCookieSettings(a)
	want := csrfCookie{lifetime: 45 * time.Minute, path: "/app", domain: "example.test", secure: true}
	if got != want {
		t.Errorf("cookie = %+v, want %+v", got, want)
	}
}

// A lifetime with a unit is read as written.
func TestTheTokenCookieTakesADurationLifetime(t *testing.T) {
	a := bootWithSession(t, map[string]string{"SESSION_DRIVER": "memory", "SESSION_LIFETIME": "90m"})
	if got := csrfCookieSettings(a).lifetime; got != 90*time.Minute {
		t.Errorf("lifetime = %v, want 90m", got)
	}
}
