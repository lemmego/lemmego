package inertia

import (
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"testing/fstest"

	"lemmego.org/app"
	"lemmego.org/config"
)

func TestViteResolvesManifestEntriesAndReportsInvalidInput(t *testing.T) {
	manifest := filepath.Join(t.TempDir(), "manifest.json")
	if err := os.WriteFile(manifest, []byte(`{"resources/app.ts":{"file":"assets/app-abc.js"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	resolve := Vite(manifest, "build")
	if got, err := resolve("resources/app.ts"); err != nil || got != "/build/assets/app-abc.js" {
		t.Fatalf("Vite() = %q, %v", got, err)
	}
	if _, err := resolve("missing.ts"); err == nil {
		t.Fatal("Vite() returned no error for an absent manifest entry")
	}
	if err := os.WriteFile(manifest, []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Vite(manifest, "build")("app.ts"); err == nil {
		t.Fatal("Vite() returned no error for invalid JSON")
	}
}

func TestEveryViteOptionSetsItsDocumentedValue(t *testing.T) {
	manifestFS := fstest.MapFS{"version": &fstest.MapFile{Data: []byte("v1")}}
	var embedded fs.FS = manifestFS
	cfg := defaultViteConfig()
	for _, option := range []ViteOption{
		WithHotFile("tmp/hot"), WithBuildManifest("dist/manifest.json"),
		WithFallbackManifest("fallback.json"), WithBuildDir("dist"),
		WithHotReloadPort(":5174"), WithEntryPoints("app.ts", "admin.ts"),
		WithIntegrity(), WithAggressivePreload(), WithWaterfallPreload(8),
		WithViteEmbedFS(embedded),
	} {
		option(&cfg)
	}
	if cfg.HotFile != "tmp/hot" || cfg.BuildManifest != "dist/manifest.json" ||
		cfg.FallbackManifest != "fallback.json" || cfg.BuildDir != "dist" ||
		cfg.HotReloadPort != ":5174" || len(cfg.EntryPoints) != 2 || !cfg.IntegrityEnabled ||
		cfg.PreloadStrategy != PreloadWaterfall || cfg.PreloadConcurrent != 8 || !reflect.DeepEqual(cfg.EmbedFS, embedded) {
		t.Fatalf("Vite options did not populate config: %#v", cfg)
	}
	WithoutPreloading()(&cfg)
	if cfg.PreloadStrategy != PreloadNone || cfg.PreloadConcurrent != 0 {
		t.Fatalf("WithoutPreloading() config = %#v", cfg)
	}
}

func TestInertiaTemplateSharingAndSubresourceMiddleware(t *testing.T) {
	root := filepath.Join(t.TempDir(), "root.html")
	if err := os.WriteFile(root, []byte("<!doctype html><html><body><div id=\"app\"></div></body></html>"), 0o600); err != nil {
		t.Fatal(err)
	}
	application := app.Configure(app.WithConfig(config.M{"app": config.M{"env": "test"}}))
	i, err := NewInertiaWithError(application, root, WithVite(WithBuildManifest("manifest.json")))
	if err != nil {
		t.Fatal(err)
	}
	if err := i.ShareTemplateFunc("json", func(v any) (string, error) {
		encoded, err := json.Marshal(v)
		return string(encoded), err
	}); err != nil {
		t.Fatalf("ShareTemplateFunc() = %v", err)
	}
	i.ShareTemplateData("appName", "Lemmego")
	i.ShareProp("locale", "en")

	called := false
	handler := i.Middleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true }))
	request := httptest.NewRequest(http.MethodGet, "/logo.svg", nil)
	request.Header.Set("Sec-Fetch-Dest", "image")
	handler.ServeHTTP(httptest.NewRecorder(), request)
	if !called {
		t.Fatal("non-Inertia subresource did not bypass Inertia middleware")
	}

	response := &InertiaResponse{filePath: "Dashboard/Index"}
	if got := response.ViewName(); got != "Dashboard/Index" {
		t.Fatalf("ViewName() = %q", got)
	}
}
