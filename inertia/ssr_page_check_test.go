package inertia_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"lemmego.org/app"
	"lemmego.org/apptest"
	"lemmego.org/inertia"
)

const (
	serverRenderedPage = `<!DOCTYPE html><html><body><div id="app" data-server-rendered="true"><h1>Help</h1></div></body></html>`
	fallbackPage       = `<!DOCTYPE html><html><body><div id="app" data-page="{}"></div></body></html>`
)

// pages answers as an application would: a server-rendered home page, a
// fallback on /broken, a 500 on /error, and the host each was asked on.
func pages(seen *atomic.Value) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if seen != nil {
			seen.Store(r.Host + " " + r.Header.Get("Accept") + " " + r.Header.Get("X-Inertia"))
		}
		switch r.URL.Path {
		case "/":
			_, _ = w.Write([]byte(serverRenderedPage))
		case "/broken":
			_, _ = w.Write([]byte(fallbackPage))
		default:
			http.Error(w, "boom", http.StatusInternalServerError)
		}
	})
}

// A document with the marker passes; one that fell back answers 200 and
// fails, which is the case a status-code check never catches; anything but
// 200 fails. The page is asked for as a browser would — HTML, not an
// Inertia visit — on the host given.
func TestCheckSSRPageReadsTheDocumentNotTheStatus(t *testing.T) {
	var seen atomic.Value
	h := pages(&seen)

	if err := inertia.CheckSSRPage(context.Background(), h, inertia.SSRPage{Host: "acme.example.com"}); err != nil {
		t.Fatalf("a server-rendered page failed: %v", err)
	}
	if got := seen.Load(); got != "acme.example.com text/html " {
		t.Errorf("the page was requested as %q", got)
	}

	err := inertia.CheckSSRPage(context.Background(), h, inertia.SSRPage{Path: "/broken"})
	if err == nil || !strings.Contains(err.Error(), `data-server-rendered="true"`) || !strings.Contains(err.Error(), "answered 200") {
		t.Fatalf("a fallback page = %v, want the missing marker reported", err)
	}

	err = inertia.CheckSSRPage(context.Background(), h, inertia.SSRPage{Path: "/error"})
	if err == nil || !strings.Contains(err.Error(), "answered 500") {
		t.Fatalf("a 500 = %v, want it reported", err)
	}
}

// ssrProject writes the files an Inertia application boots from.
func ssrProject(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range map[string]string{
		"go.mod":                     "module example.com/app\n",
		"resources/views/root.html":  `<!doctype html><html><head>{{ .inertiaHead }}</head><body>{{ .inertia }}</body></html>`,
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
	return dir
}

// The registered check drives a real page through the application —
// routes, Inertia, the renderer — and the health checker reports degraded,
// not unhealthy, when that page falls back, and healthy again when it
// renders.
func TestSSRPageCheckReportsDegradedWhenThePageFallsBack(t *testing.T) {
	var broken atomic.Bool
	renderer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if broken.Load() {
			// What a renderer whose bundle throws on this page answers.
			http.Error(w, `{"error":"Cannot read properties of undefined"}`, http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte(`{"head":[],"body":"<div id=\"app\" data-server-rendered=\"true\"><h1>Help</h1></div>"}`))
	}))
	defer renderer.Close()

	a := apptest.New(t,
		apptest.WithProjectRoot(ssrProject(t)),
		apptest.WithProviders(&inertia.Provider{Configure: func(cfg *inertia.Config, _ *app.ConfigContext) {
			cfg.SSR = true
			cfg.SSRURL = renderer.URL
		}}),
		apptest.WithRoutes(func(a app.App) {
			a.Router().Get("/help", func(c app.Context) error {
				return inertia.Respond(c, "Help/Index", map[string]any{})
			})
			a.HealthChecker().RegisterCheck("ssr:help", inertia.SSRPageCheck(a, inertia.SSRPage{Path: "/help"}))
		}),
	)
	checker := a.App().HealthChecker()
	checker.SetCacheDuration(0)

	status := checker.Check(context.Background())
	if status.Status != "healthy" || status.Checks["ssr:help"].Status != "pass" {
		t.Fatalf("with the page rendering: %s, %+v", status.Status, status.Checks["ssr:help"])
	}

	broken.Store(true)
	status = checker.Check(context.Background())
	result := status.Checks["ssr:help"]
	if status.Status != "degraded" || result.Status != "fail" || result.Critical {
		t.Fatalf("with the page falling back: %s, %+v", status.Status, result)
	}
	if !strings.Contains(result.Error, "/help") || !strings.Contains(result.Error, `data-server-rendered="true"`) {
		t.Errorf("the failure does not say which page or why: %q", result.Error)
	}

	broken.Store(false)
	if status := checker.Check(context.Background()); status.Status != "healthy" {
		t.Fatalf("after the renderer recovered: %s, %+v", status.Status, status.Checks["ssr:help"])
	}
}

// With rendering turned off nothing is server-rendered, and the check says
// that rather than blaming the page.
func TestSSRPageCheckSaysWhenRenderingIsOff(t *testing.T) {
	a := apptest.New(t,
		apptest.WithProjectRoot(ssrProject(t)),
		apptest.WithProviders(&inertia.Provider{Configure: func(cfg *inertia.Config, _ *app.ConfigContext) { cfg.SSR = false }}),
		apptest.WithRoutes(func(a app.App) {
			a.Router().Get("/", func(c app.Context) error { return inertia.Respond(c, "Home", map[string]any{}) })
		}),
	)
	err := inertia.SSRPageCheck(a.App(), inertia.SSRPage{}).CheckFunc(context.Background())
	if err == nil || !strings.Contains(err.Error(), "turned off") {
		t.Fatalf("err = %v, want rendering reported as off", err)
	}
}
