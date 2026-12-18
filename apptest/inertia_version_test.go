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
		WithProjectRoot(dir),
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

// A test boot is lenient about a failed server-side render however the
// application's environment would decide, and WithStrictSSR makes it strict
// again — through the App's own *inertia.Config, which is also what its
// Inertia instance was built from.
func TestATestBootIsLenientAboutSSRUnlessAsked(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "resources", "views"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "public", "build"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "public", "build", "manifest.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/app\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "resources", "views", "root.html"), []byte(`<html><body>{{ .inertia }}</body></html>`), 0o600); err != nil {
		t.Fatal(err)
	}
	// Development, where the application would be strict.
	env := WithEnv(map[string]string{"APP_ENV": "development", "INERTIA_SSR": "", "INERTIA_SSR_URL": ""})

	lenient := New(t, WithProjectRoot(dir), env, WithProviders(&inertia.Provider{}))
	if cfg := app.Get[*inertia.Config](lenient.App()); cfg.StrictSSR || inertia.Get(lenient.App()).StrictSSR() {
		t.Errorf("a test boot is strict (config %v, instance %v), want lenient", cfg.StrictSSR, inertia.Get(lenient.App()).StrictSSR())
	}

	strict := New(t, WithProjectRoot(dir), env, WithStrictSSR(), WithProviders(&inertia.Provider{}))
	if cfg := app.Get[*inertia.Config](strict.App()); !cfg.StrictSSR || !inertia.Get(strict.App()).StrictSSR() {
		t.Errorf("WithStrictSSR left the boot lenient (config %v, instance %v)", cfg.StrictSSR, inertia.Get(strict.App()).StrictSSR())
	}
}

// A test App boots with APP_ENV=production while public/hot exists, which a
// deployed application refuses: the developer's Vite dev server writes the
// file while it runs, and the environment describes the behaviour under
// test rather than a deploy.
func TestAProductionTestAppBootsWhileTheViteDevServerRuns(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	files := map[string]string{
		"go.mod":                     "module example.com/app\n",
		"resources/views/root.html":  `<!doctype html><html><body>{{ .inertia }}</body></html>`,
		"public/build/manifest.json": "{}",
		"public/hot":                 "http://localhost:5173",
	}
	for name, content := range files {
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
		WithEnv(map[string]string{"APP_ENV": "production", "INERTIA_SSR": "false", "INERTIA_SSR_URL": ""}),
		WithProviders(&inertia.Provider{}),
	)
	if !a.App().InProduction() {
		t.Fatal("the App is not in production, so this test proves nothing")
	}
}
