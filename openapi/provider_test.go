package openapi

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"lemmego.org/app"
)

// Without an Authorize hook the docs are open only in a development
// environment — the application's resolved APP_ENV, not the process's, so a
// test overlay or a WithAppConfig hook decides it like everything else.
func TestTheDocsAreClosedOutsideDevelopment(t *testing.T) {
	for env, want := range map[string]int{
		"development": http.StatusOK,
		"testing":     http.StatusOK,
		"production":  http.StatusForbidden,
		"staging":     http.StatusForbidden,
	} {
		t.Run(env, func(t *testing.T) {
			engine := app.Configure(app.WithEnv(map[string]string{"APP_ENV": env}))
			engine.WithProviders([]app.Provider{&Provider{}})
			if err := engine.Boot(); err != nil {
				t.Fatal(err)
			}
			recorder := httptest.NewRecorder()
			engine.Handler().ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/docs/api.json", nil))
			if recorder.Code != want {
				t.Errorf("APP_ENV=%s: status %d, want %d", env, recorder.Code, want)
			}
		})
	}
}
