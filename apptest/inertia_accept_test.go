package apptest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"lemmego.org/app"
	"lemmego.org/inertia"
)

// An Inertia page answers by the X-Inertia header and nothing else, as the
// protocol says: a request that prefers JSON but sends no X-Inertia is a
// document request — a curl, a crawler, a page opened from an API client —
// and is answered the HTML page, rendered as a browser's is, with the same
// root template data. The page's JSON is for a visit, which says so with
// X-Inertia; answering it by Accept as well would make one URL two
// documents a cache keyed on Vary: X-Inertia cannot tell apart.
//
// What WantsJSON does decide is the framework's own answers — an error, a
// failed validation, an unauthenticated request — which have no page to
// render.
func TestAJSONRequestWithoutXInertiaIsAnsweredThePage(t *testing.T) {
	dir := t.TempDir()
	for name, content := range map[string]string{
		"go.mod":                     "module example.com/app\n",
		"resources/views/root.html":  `<!doctype html><html><body data-component="{{ .inertiaComponent }}">{{ .inertia }}</body></html>`,
		"public/build/manifest.json": `{}`,
	} {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	a := New(t,
		WithProjectRoot(dir),
		WithEnv(map[string]string{"INERTIA_SSR": "false"}),
		WithProviders(&inertia.Provider{}),
		WithRoutes(func(a app.App) {
			a.Router().Get("/dashboard", func(c app.Context) error {
				return inertia.Respond(c, "Dashboard", map[string]any{"greeting": "hello"})
			})
		}),
	)

	for _, accept := range []string{"application/json", "application/json, text/plain, */*"} {
		response := a.Get("/dashboard").Header("Accept", accept).Send().AssertStatus(200)
		if got := response.Header.Get("Content-Type"); !strings.HasPrefix(got, "text/html") {
			t.Errorf("Accept %q: Content-Type %q, want the HTML page", accept, got)
		}
		response.AssertSee(`data-component="Dashboard"`)
		if got := response.Header.Get("Vary"); !strings.Contains(got, "X-Inertia") {
			t.Errorf("Accept %q: Vary %q, want X-Inertia", accept, got)
		}
	}

	visit := a.Get("/dashboard").Inertia().Header("Accept", "application/json").Send().AssertStatus(200)
	inertia.AssertFromBytes(t, visit.Body).AssertComponent("Dashboard")
}
