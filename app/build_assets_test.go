package app

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"lemmego.org/config"
)

// The built frontend was served by nothing.
//
// Vite writes the bundle to public/build, and lemmego/inertia emits
// manifest-based tags under its BuildDir default of "/build/" — so a
// production page asks for /build/assets/app-HASH.js. The mux carried
// /static/ and /public/ and neither matches that, so every asset fell through
// to the catch-all and answered 404.
//
// It passed unnoticed because development takes a different branch entirely:
// with public/hot present the tags point at the Vite dev server, so the page
// is correct under `lemmego dev` and arrives in production with
// server-rendered markup, no stylesheet and no hydration. The SSR guard looks
// for server-rendered markup, which was there, so nothing reported it either.
func TestTheBuiltFrontendIsServedAtBuild(t *testing.T) {
	root := t.TempDir()
	assets := filepath.Join(root, "public", "build", "assets")
	if err := os.MkdirAll(assets, 0o755); err != nil {
		t.Fatal(err)
	}
	const bundle = "console.log('hydrated')"
	if err := os.WriteFile(filepath.Join(assets, "app-BqS5Qndi.js"), []byte(bundle), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)

	handler := Configure(WithConfig(config.M{"app": config.M{"name": "test"}})).Handler()

	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/build/assets/app-BqS5Qndi.js", nil))

	if response.Code != http.StatusOK {
		t.Fatalf("GET /build/assets/app-BqS5Qndi.js = %d, want 200 — the built "+
			"bundle is unreachable, so a production page renders unstyled and "+
			"never hydrates", response.Code)
	}
	if got := response.Body.String(); got != bundle {
		t.Errorf("body = %q, want %q", got, bundle)
	}
}

// A project with no frontend build must not change behaviour: the directory is
// absent and the handler answers 404, which is what the catch-all already did.
func TestAMissingBuildDirectoryStillAnswers404(t *testing.T) {
	t.Chdir(t.TempDir())

	handler := Configure(WithConfig(config.M{"app": config.M{"name": "test"}})).Handler()

	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/build/assets/nothing.js", nil))

	if response.Code != http.StatusNotFound {
		t.Errorf("GET a missing asset = %d, want 404", response.Code)
	}
}

// A missing asset is never cached: during a rolling deploy a page from the
// new release can ask the old one for an asset only the new release has.
// That 404, cached by the CDN for one host, left a portal without its
// stylesheet for hours while every other host was fine. A hashed asset that
// is there is cached for good, its name changing with its content.
func TestAssetCaching(t *testing.T) {
	root := t.TempDir()
	assets := filepath.Join(root, "public", "build", "assets")
	if err := os.MkdirAll(assets, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(assets, "app-C4N2RF6k.css"), []byte("body{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "public", "robots.txt"), []byte("User-agent: *"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	handler := Configure(WithConfig(config.M{"app": config.M{"name": "test"}})).Handler()

	for path, want := range map[string]struct {
		status int
		cache  string
	}{
		"/public/build/assets/app-C4N2RF6k.css": {200, "public, max-age=31536000, immutable"},
		"/build/assets/app-C4N2RF6k.css":        {200, "public, max-age=31536000, immutable"},
		"/public/build/assets/app-NEWHASH.css":  {404, "no-store"},
		"/build/assets/app-NEWHASH.css":         {404, "no-store"},
		"/public/robots.txt":                    {200, ""},
	} {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		if response.Code != want.status || response.Header().Get("Cache-Control") != want.cache {
			t.Errorf("GET %s = %d, Cache-Control %q; want %d, %q", path, response.Code, response.Header().Get("Cache-Control"), want.status, want.cache)
		}
	}
}

// A browser asks for /favicon.ico at the site's root without being told,
// and Brave and Safari show nothing else when a page names no icon. public/
// answered only under /public/, so every app's tab was blank in them.
func TestTheFaviconIsServedAtTheRoot(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "public"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "public", "favicon.ico"), []byte("icon"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	handler := Configure(WithConfig(config.M{"app": config.M{"name": "test"}})).Handler()

	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/favicon.ico", nil))
	if response.Code != http.StatusOK || response.Body.String() != "icon" {
		t.Fatalf("GET /favicon.ico = %d %q, want public/favicon.ico", response.Code, response.Body.String())
	}

	// An icon the app doesn't have is a 404 that isn't cached.
	missing := httptest.NewRecorder()
	handler.ServeHTTP(missing, httptest.NewRequest(http.MethodGet, "/apple-touch-icon.png", nil))
	if missing.Code != http.StatusNotFound || missing.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("a missing icon = %d, Cache-Control %q; want an uncached 404", missing.Code, missing.Header().Get("Cache-Control"))
	}
}
