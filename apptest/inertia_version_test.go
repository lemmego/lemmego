package apptest

import (
	"os"
	"path/filepath"
	"testing"

	"lemmego.org/app"
	"lemmego.org/inertia"
)

// An application whose "/" redirects — to a login, or to a tenant — renders
// no page there, so a version discovered by rendering "/" was "". Every
// Inertia request then sent none, and the application, versioning its Vite
// manifest, answered each one 409.
func TestAnInertiaVisitIsServedWhenTheRootRedirects(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", "module example.com/app\n")
	write("resources/views/root.html", `<!doctype html><html><body>{{ .inertia }}</body></html>`)
	write("public/build/manifest.json", `{"resources/js/app.tsx":{"file":"assets/app-abc123.js","isEntry":true}}`)

	a := New(t,
		WithWorkingDir(dir),
		WithProviders(&inertia.Provider{}),
		WithRoutes(func(a app.App) {
			a.Router().Get("/{$}", func(c app.Context) error { return c.Redirect("/login") })
			a.Router().Get("/dashboard", func(c app.Context) error {
				return inertia.Respond(c, "dashboard", map[string]any{"greeting": "hello"})
			})
		}),
	)

	response := a.Get("/dashboard").Inertia().Send().AssertStatus(200)
	page := inertia.AssertFromBytes(t, response.Body)
	page.AssertComponent("dashboard")
	if page.Version() == "" {
		t.Fatal("the page carries no version, so the manifest was not versioned and this test proves nothing")
	}
}
