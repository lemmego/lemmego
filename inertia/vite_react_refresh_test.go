package inertia

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	gonertia "github.com/romsar/gonertia/v3"
)

// The preamble @vitejs/plugin-react needs is imported from the dev server
// the hot file names. A template that hardcoded localhost:5173 failed every
// page with "can't detect preamble" once Vite ran on another port.
func TestReactRefreshFollowsTheHotFile(t *testing.T) {
	hot := filepath.Join(t.TempDir(), "hot")
	if err := os.WriteFile(hot, []byte("http://localhost:5492\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got := string(viteReactRefresh(hot)())

	if !strings.Contains(got, `import RefreshRuntime from '//localhost:5492/@react-refresh'`) {
		t.Errorf("preamble does not import from the hot file's server:\n%s", got)
	}
	if !strings.Contains(got, "window.__vite_plugin_react_preamble_installed__ = true") {
		t.Errorf("preamble does not mark itself installed:\n%s", got)
	}
	if strings.Contains(got, "5173") {
		t.Errorf("preamble still names the default port:\n%s", got)
	}
}

// Without a dev server there is nothing to refresh, and a production page
// must not import from localhost.
func TestReactRefreshIsEmptyWithoutADevServer(t *testing.T) {
	if got := viteReactRefresh(filepath.Join(t.TempDir(), "absent-hot"))(); got != "" {
		t.Errorf("preamble without a hot file = %q, want nothing", got)
	}
}

// setupVite makes it available to the root template, and it is this one, not
// gonertia's, which decided at boot whether a dev server was running: a
// process started before Vite wrote its hot file — as `lemmego dev` can —
// served every page without a preamble until restarted.
func TestSetupVitesPreambleFindsADevServerStartedAfterBoot(t *testing.T) {
	dir := t.TempDir()
	hot := filepath.Join(dir, "hot")
	root := filepath.Join(dir, "root.html")
	if err := os.WriteFile(root, []byte("<html><body>{{ .inertia }}{{ viteReactRefresh }}</body></html>"), 0o600); err != nil {
		t.Fatal(err)
	}
	gi, err := gonertia.NewFromFile(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := setupVite(gi, &ViteConfig{HotFile: hot, BuildManifest: filepath.Join(dir, "manifest.json"), BuildDir: "/build/"}, func(p string) string { return p }); err != nil {
		t.Fatal(err)
	}
	// Vite starts now, after the application booted.
	if err := os.WriteFile(hot, []byte("http://localhost:5492"), 0o600); err != nil {
		t.Fatal(err)
	}

	w := httptest.NewRecorder()
	if err := gi.Render(w, httptest.NewRequest(http.MethodGet, "/", nil), "Home"); err != nil {
		t.Fatalf("render: %v", err)
	}
	if !strings.Contains(w.Body.String(), "//localhost:5492/@react-refresh") {
		t.Errorf("rendered page has no preamble:\n%s", w.Body.String())
	}
}
