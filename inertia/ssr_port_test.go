package inertia

import (
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"lemmego.org/app"
	"lemmego.org/config"
)

// The scaffold's .env.example moves the standalone renderer with
// INERTIA_SSR_PORT, and the renderer and `lemmego dev` both honour it. The
// application did not: it rendered against 127.0.0.1:13714 whatever the port
// said, so a project on another port fell back to client rendering — an
// error in the log and a page that still answered 200.
func TestINERTIA_SSR_PORTMovesTheStandaloneRenderer(t *testing.T) {
	var reached atomic.Int32
	renderer := stubRenderer(t, &reached)

	body := renderHome(t, map[string]string{EnvSSRPort: portOf(t, renderer.URL)})
	if !strings.Contains(body, ServerRenderedMarker) {
		t.Fatalf("the page was not server-rendered:\n%s", body)
	}
	if reached.Load() == 0 {
		t.Fatal("the renderer on INERTIA_SSR_PORT was never asked")
	}
}

// INERTIA_SSR_URL names the whole address, so with both set the port is not
// consulted.
func TestINERTIA_SSR_URLBeatsINERTIA_SSR_PORT(t *testing.T) {
	var named, onPort atomic.Int32
	renderer := stubRenderer(t, &named)
	decoy := stubRenderer(t, &onPort)

	body := renderHome(t, map[string]string{EnvSSRURL: renderer.URL, EnvSSRPort: portOf(t, decoy.URL)})
	if !strings.Contains(body, ServerRenderedMarker) {
		t.Fatalf("the page was not server-rendered:\n%s", body)
	}
	if named.Load() == 0 || onPort.Load() != 0 {
		t.Errorf("INERTIA_SSR_URL's renderer was asked %d times and INERTIA_SSR_PORT's %d, want only the URL's",
			named.Load(), onPort.Load())
	}
}

func TestINERTIA_SSR_PORTIsReadAndChecked(t *testing.T) {
	if cfg := ConfigFromEnv(config.MapEnv(map[string]string{EnvSSRPort: ""})); cfg.SSRPort != DefaultSSRPort {
		t.Errorf("an empty INERTIA_SSR_PORT gave port %d, want the default %d", cfg.SSRPort, DefaultSSRPort)
	}
	env := config.MapEnv(map[string]string{EnvSSRPort: "14715"})
	if cfg := ConfigFromEnv(env); cfg.SSRPort != 14715 || env.Err() != nil {
		t.Errorf("INERTIA_SSR_PORT=14715 gave port %d (%v)", cfg.SSRPort, env.Err())
	}
	env = config.MapEnv(map[string]string{EnvSSRPort: "thirteen"})
	if ConfigFromEnv(env); env.Err() == nil {
		t.Error("an INERTIA_SSR_PORT that is not a number was accepted")
	}
	for _, port := range []int{0, 65536} {
		cfg := DefaultConfig()
		cfg.SSRPort = port
		if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), EnvSSRPort) {
			t.Errorf("Validate() with port %d = %v, want a problem naming %s", port, err, EnvSSRPort)
		}
	}
}

func stubRenderer(t *testing.T, reached *atomic.Int32) *httptest.Server {
	t.Helper()
	renderer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"head":[],"body":"<div id=\"app\" data-server-rendered=\"true\">Home</div>"}`))
	}))
	t.Cleanup(renderer.Close)
	return renderer
}

func portOf(t *testing.T, rawURL string) string {
	t.Helper()
	_, port, err := net.SplitHostPort(strings.TrimPrefix(rawURL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := strconv.Atoi(port); err != nil {
		t.Fatal(err)
	}
	return port
}

// renderHome boots an application in production — lenient, so a failed
// render is a fallback in the body rather than an error — with server-side
// rendering on, and returns the document GET / answers with.
func renderHome(t *testing.T, env map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.MkdirAll(filepath.Join(dir, "public", "build"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "public", "build", "manifest.json"), []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(dir, "root.html")
	if err := os.WriteFile(root, []byte("<!doctype html><html><body>{{ .inertia }}</body></html>"), 0o600); err != nil {
		t.Fatal(err)
	}
	vars := map[string]string{"APP_NAME": "port", "APP_ENV": "production", EnvDevTools: "false",
		EnvSSR: "true", EnvSSRURL: "", EnvSSRPort: ""}
	for key, value := range env {
		vars[key] = value
	}
	a := app.Configure(app.WithEnv(vars),
		app.WithProviders([]app.Provider{&Provider{Configure: func(cfg *Config, _ *app.ConfigContext) { cfg.RootTemplate = root }}}),
		app.WithRoutes([]app.RouteCallback{func(a app.App) {
			a.Router().Get("/", func(c app.Context) error {
				return Respond(c, "Home", map[string]any{"greeting": "hello"})
			})
		}}))
	if err := a.Boot(); err != nil {
		t.Fatal(err)
	}
	recorder := httptest.NewRecorder()
	a.Handler().ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/", nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("GET / = %d:\n%s", recorder.Code, recorder.Body.String())
	}
	return recorder.Body.String()
}
