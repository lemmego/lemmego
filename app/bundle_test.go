package app

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/spf13/cobra"
)

// A Bundle's Configure registers every field, in the bundle's order, and
// applies extra options after the bundle's own.
func TestBundleConfiguresEveryField(t *testing.T) {
	provider := regressionProvider{}
	errMap := ErrMap{ErrNotFound: func(Context) error { return nil }}
	var order []string
	b := Bundle{
		Options:   []OptFunc{WithEnv(map[string]string{"APP_NAME": "bundled"})},
		Providers: []Provider{provider},
		Routes: []RouteCallback{func(a App) {
			a.Router().Get("/bundled", func(c Context) error {
				order = append(order, "handler")
				return c.Text([]byte("ok"))
			})
		}},
		Middlewares: []Handler{func(c Context) error {
			order = append(order, "middleware")
			return c.Next()
		}},
		HTTPMiddlewares: []HTTPMiddleware{func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				order = append(order, "http")
				next.ServeHTTP(w, r)
			})
		}},
		Commands: []Command{func(App) *cobra.Command { return &cobra.Command{Use: "bundled"} }},
		ErrMap:   errMap,
	}
	engine := b.Configure(WithEnv(map[string]string{"APP_NAME": "overridden"}))
	configured := engine.(*application)
	if len(configured.providers) != 1 || configured.providers[0] != provider ||
		len(configured.commands) != 1 || configured.errMap[ErrNotFound] == nil {
		t.Fatalf("the bundle's providers, commands or error map were not registered")
	}
	if err := engine.Boot(); err != nil {
		t.Fatal(err)
	}
	if got := engine.Config().Name; got != "overridden" {
		t.Fatalf("APP_NAME = %q: an extra option must apply after the bundle's", got)
	}
	handler := configured.Handler()
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/bundled", nil))
	if w.Code != http.StatusOK || len(order) != 3 || order[0] != "http" || order[1] != "middleware" || order[2] != "handler" {
		t.Fatalf("GET /bundled = %d, ran %v", w.Code, order)
	}

	// An empty bundle is an empty application.
	if empty := (Bundle{}).Configure().(*application); len(empty.providers) != 0 || empty.errMap != nil {
		t.Fatal("an empty bundle registered something")
	}
}
