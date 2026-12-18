package inertia

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lemmego.org/app"
)

const preloadManifest = `{
	"resources/js/app.tsx": {"file": "assets/app-1.js", "isEntry": true, "imports": ["_runtime-2.js"], "css": ["assets/app-3.css"]},
	"_runtime-2.js": {"file": "assets/runtime-2.js"},
	"resources/js/pages/Dashboard.tsx": {"file": "assets/Dashboard-4.js", "isDynamicEntry": true, "imports": ["_card-5.js", "_runtime-2.js"], "css": ["assets/Dashboard-6.css"]},
	"_card-5.js": {"file": "assets/card-5.js", "imports": ["_runtime-2.js"]}
}`

func writeManifest(t *testing.T, contents string) (dir, manifest string) {
	t.Helper()
	dir = t.TempDir()
	manifest = filepath.Join(dir, "manifest.json")
	if err := os.WriteFile(manifest, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir, manifest
}

// What an entry imports statically was found only once the entry had
// downloaded and run, one request after another.
func TestABuiltEntryPreloadsWhatItImports(t *testing.T) {
	dir, manifest := writeManifest(t, preloadManifest)
	html, err := viteTags(filepath.Join(dir, "absent-hot"), manifest, "build")("resources/js/app.tsx")
	if err != nil {
		t.Fatal(err)
	}
	got := string(html)
	if !strings.Contains(got, `<link rel="modulepreload" href="/build/assets/runtime-2.js">`) {
		t.Errorf("the entry's import isn't preloaded:\n%s", got)
	}
}

// A page's own code was requested only after the application bundle had run
// and asked for it. vitePreload names it and its imports up front, each
// once, and leaves its stylesheets to Vite's runtime: the entry's tags link
// the ones they share, and naming them here too linked them twice.
func TestAPagesChunkIsPreloadedWithItsImports(t *testing.T) {
	dir, manifest := writeManifest(t, preloadManifest)
	html, err := vitePreload(filepath.Join(dir, "absent-hot"), manifest, "build")("resources/js/pages/Dashboard.tsx", "resources/js/pages/Missing.tsx")
	if err != nil {
		t.Fatal(err)
	}
	got := string(html)
	for _, want := range []string{
		`<link rel="modulepreload" href="/build/assets/Dashboard-4.js">`,
		`<link rel="modulepreload" href="/build/assets/card-5.js">`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %s in:\n%s", want, got)
		}
	}
	if n := strings.Count(got, "runtime-2.js"); n != 1 {
		t.Errorf("a chunk two others import was preloaded %d times, want once:\n%s", n, got)
	}
	if strings.Contains(got, "<script") || strings.Contains(got, "stylesheet") {
		t.Errorf("a preload ran a script or linked a stylesheet:\n%s", got)
	}
}

// The dev server serves modules one at a time; there is no chunk to name.
func TestNothingIsPreloadedFromTheDevServer(t *testing.T) {
	dir, manifest := writeManifest(t, preloadManifest)
	hot := filepath.Join(dir, "hot")
	if err := os.WriteFile(hot, []byte("http://localhost:5173"), 0o600); err != nil {
		t.Fatal(err)
	}
	if html, _ := vitePreload(hot, manifest, "build")("resources/js/pages/Dashboard.tsx"); html != "" {
		t.Errorf("preloaded in development: %s", html)
	}
}

// The manifest is parsed once per build, and read again when a new build
// replaces it.
func TestANewBuildsManifestIsReadAgain(t *testing.T) {
	dir, manifest := writeManifest(t, `{"resources/js/app.tsx": {"file": "assets/app-old.js", "isEntry": true}}`)
	render := viteTags(filepath.Join(dir, "absent-hot"), manifest, "build")
	if html, _ := render("resources/js/app.tsx"); !strings.Contains(string(html), "app-old.js") {
		t.Fatalf("first build: %s", html)
	}
	if err := os.WriteFile(manifest, []byte(`{"resources/js/app.tsx": {"file": "assets/app-new.js", "isEntry": true}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(time.Second)
	if err := os.Chtimes(manifest, later, later); err != nil {
		t.Fatal(err)
	}
	if html, _ := render("resources/js/app.tsx"); !strings.Contains(string(html), "app-new.js") {
		t.Errorf("after a new build the page still names the old one: %s", html)
	}
}

// A page names its build at the URL the build was made for, /build/, and its
// root template knows which page it renders, so it can preload that page's
// code. Tags naming /public/build/ made Vite's runtime fetch every lazy
// chunk's dependencies twice, once under each URL.
func TestAPageNamesTheBuildWhereViteLooksAndPreloadsItsOwnCode(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.MkdirAll(filepath.Join(dir, "public", "build"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "public", "build", "manifest.json"), []byte(preloadManifest), 0o600); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(dir, "root.html")
	template := `<!doctype html><html><head>{{ vitePreload (printf "resources/js/pages/%s.tsx" .inertiaComponent) }}{{ viteTags "resources/js/app.tsx" }}</head><body>{{ .inertia }}</body></html>`
	if err := os.WriteFile(root, []byte(template), 0o600); err != nil {
		t.Fatal(err)
	}
	a := app.Configure(app.WithEnv(map[string]string{"APP_NAME": "preload", "APP_ENV": "test", EnvSSR: "false", EnvSSRURL: ""}),
		app.WithProviders([]app.Provider{&Provider{Configure: func(cfg *Config, _ *app.ConfigContext) { cfg.RootTemplate = root }}}),
		app.WithRoutes([]app.RouteCallback{func(a app.App) {
			a.Router().Get("/dashboard", func(c app.Context) error {
				return Get(c.App()).Respond(c, "Dashboard", map[string]any{})
			})
		}}))
	if err := a.Boot(); err != nil {
		t.Fatal(err)
	}
	recorder := httptest.NewRecorder()
	a.Handler().ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/dashboard", nil))
	body := recorder.Body.String()
	if recorder.Code != http.StatusOK {
		t.Fatalf("status %d:\n%s", recorder.Code, body)
	}
	for _, want := range []string{
		`<script type="module" src="/build/assets/app-1.js">`,
		`<link rel="modulepreload" href="/build/assets/Dashboard-4.js">`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %s in:\n%s", want, body)
		}
	}
	if strings.Contains(body, "/public/build/") {
		t.Errorf("the page names the build under /public/build/:\n%s", body)
	}
}
