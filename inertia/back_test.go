package inertia_test

import (
	"os"
	"path/filepath"
	"testing"

	"lemmego.org/app"
	"lemmego.org/apptest"
	"lemmego.org/inertia"
)

// Back returns to the Referer, and without one to the home page. gonertia
// redirected a request with no Referer to "", which net/http resolves
// against the current path: /roadmaps/main/edit went to /roadmaps/main/,
// which nothing serves.
func TestBackWithoutARefererGoesHome(t *testing.T) {
	dir := t.TempDir()
	for name, content := range map[string]string{
		"go.mod":                     "module example.com/app\n",
		"resources/views/root.html":  `<!doctype html><html><body>{{ .inertia }}</body></html>`,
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
	a := apptest.New(t,
		apptest.WithProjectRoot(dir),
		apptest.WithProviders(&inertia.Provider{}),
		apptest.WithRoutes(func(a app.App) {
			back := func(c app.Context) error { inertia.Back(c); return nil }
			a.Router().Get("/roadmaps/{slug}/edit", back)
			a.Router().Delete("/roadmaps/{slug}", back)
		}),
	)

	a.Get("/roadmaps/main/edit").Send().AssertStatus(302).AssertRedirect("/")
	a.Get("/roadmaps/main/edit").Header("Referer", "http://apptest.local/roadmaps").Send().
		AssertStatus(302).AssertRedirect("http://apptest.local/roadmaps")
	// A DELETE goes back with 303, or the browser repeats the DELETE.
	a.Delete("/roadmaps/main").Send().AssertStatus(303).AssertRedirect("/")
}
