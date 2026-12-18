package apptest

import (
	"testing"

	"lemmego.org/app"
	"lemmego.org/config"
	"lemmego.org/middleware"
	sessionprovider "lemmego.org/providers/session"
)

// The token is issued per host — the XSRF-TOKEN cookie names no domain — so
// it must come from the host the request goes to. The harness fetched it
// from the base URL whatever the target, and a request sent to a tenant's
// subdomain with Host arrived with no token and was answered 419.
func TestTheCSRFTokenComesFromTheTargetHost(t *testing.T) {
	ok := func(c app.Context) error { return c.JSON(app.M{"ok": true}) }
	a := New(t,
		WithConfig(config.M{"app": config.M{"env": "test"}}),
		WithEnv(map[string]string{"SESSION_DRIVER": "memory"}),
		WithProviders(&sessionprovider.Provider{}),
		WithMiddlewares(middleware.VerifyCSRF(&middleware.CSRFOpts{})),
		WithRoutes(func(a app.App) {
			a.Router().Get("/{$}", ok)
			a.Router().Post("/submit", ok)
		}),
	)

	a.Post("/submit").Host("tenant.apptest.local").JSON(nil).Send().AssertStatus(200)
	a.Post("/submit").JSON(nil).Send().AssertStatus(200)
}
