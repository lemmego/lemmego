package inertia

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"lemmego.org/app"
	"lemmego.org/config"
)

// The version Version reports is the one the middleware accepts: an Inertia
// visit sending it is served, and one sending anything else is answered 409.
// A test client has no other way to learn it, short of rendering a page —
// and an application whose "/" redirects renders none.
func TestVersionIsTheOneTheMiddlewareAccepts(t *testing.T) {
	root := filepath.Join(t.TempDir(), "root.html")
	if err := os.WriteFile(root, []byte(`<html><body>{{ .inertia }}</body></html>`), 0o600); err != nil {
		t.Fatal(err)
	}
	application := app.Configure(app.WithConfig(config.M{"app": config.M{"env": "test"}}))
	i, err := NewInertiaWithError(application, root, WithVersion("assets-v1"))
	if err != nil {
		t.Fatal(err)
	}
	version := i.Version()
	if version == "" {
		t.Fatal("Version() = \"\", want the configured version's hash")
	}

	served := i.inner.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := i.inner.Render(w, r, "dashboard"); err != nil {
			t.Errorf("render: %v", err)
		}
	}))
	visit := func(sent string) int {
		request := httptest.NewRequest(http.MethodGet, "/dashboard", nil)
		request.Header.Set("X-Inertia", "true")
		request.Header.Set("X-Inertia-Version", sent)
		recorder := httptest.NewRecorder()
		served.ServeHTTP(recorder, request)
		return recorder.Code
	}
	if got := visit(version); got != http.StatusOK {
		t.Fatalf("a visit sending Version() = %d, want 200", got)
	}
	if got := visit("stale"); got != http.StatusConflict {
		t.Fatalf("a visit sending a stale version = %d, want 409", got)
	}
}

func TestVersionOfNoInstanceIsEmpty(t *testing.T) {
	var i *Inertia
	if got := i.Version(); got != "" {
		t.Fatalf("Version() = %q, want \"\"", got)
	}
}
