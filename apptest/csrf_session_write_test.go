package apptest

import (
	"net/http"
	"testing"

	"lemmego.org/app"
	"lemmego.org/config"
	"lemmego.org/middleware"
	sessionprovider "lemmego.org/providers/session"
)

// The CSRF middleware put the session's token back on every read, so every
// GET marked the session changed: a write to the session store and a new
// session cookie on each response, images and JSON included, and a response
// that sets a cookie is one a CDN will not cache. A token already in the
// session is left as it is.
func TestAReadDoesNotRewriteTheSession(t *testing.T) {
	ok := func(c app.Context) error { return c.JSON(app.M{"ok": true}) }
	a := New(t,
		WithConfig(config.M{"app": config.M{"env": "test"}}),
		WithEnv(map[string]string{"SESSION_DRIVER": "memory", "SESSION_COOKIE": "app"}),
		WithProviders(&sessionprovider.Provider{}),
		WithMiddlewares(middleware.VerifyCSRF(&middleware.CSRFOpts{})),
		WithRoutes(func(a app.App) {
			a.Router().Get("/{$}", ok)
		}),
	)
	sessionCookie := func(response *Response) *http.Cookie {
		for _, cookie := range response.Cookies() {
			if cookie.Name == "app_session" {
				return cookie
			}
		}
		return nil
	}

	if first := a.Get("/").Send().AssertStatus(200); sessionCookie(first) == nil {
		t.Fatal("the first visit started no session")
	}
	if again := a.Get("/").Send().AssertStatus(200); sessionCookie(again) != nil {
		t.Error("a second read rewrote the session and set its cookie again")
	}
}
