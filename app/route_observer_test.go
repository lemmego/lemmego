package app

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"lemmego.org/config"
)

func observedEndpoint(c Context) error { return c.JSON(M{"ok": true}) }

// Code wrapping the router from outside learns which route served the
// request, once, through the context it passed in.
func TestObserveRouteReportsTheMatchedRoute(t *testing.T) {
	a := Configure(WithConfig(config.M{"app": config.M{"name": "test"}}), WithRoutes([]RouteCallback{func(a App) {
		a.Router().Get("/posts/{id}", observedEndpoint)
	}}))
	if err := a.Boot(); err != nil {
		t.Fatal(err)
	}

	var seen []RouteInfo
	observe := func(r *http.Request) *http.Request {
		return r.WithContext(ObserveRoute(r.Context(), func(info RouteInfo) { seen = append(seen, info) }))
	}
	a.Handler().ServeHTTP(httptest.NewRecorder(), observe(httptest.NewRequest(http.MethodGet, "/posts/7", nil)))
	if len(seen) != 1 {
		t.Fatalf("observer called %d times, want once", len(seen))
	}
	if seen[0].Method != http.MethodGet || seen[0].Path != "/posts/{id}" || !strings.HasSuffix(seen[0].Handler, ".observedEndpoint") {
		t.Fatalf("observed %+v, want the matched route and its handler", seen[0])
	}

	seen = nil
	a.Handler().ServeHTTP(httptest.NewRecorder(), observe(httptest.NewRequest(http.MethodGet, "/nowhere", nil)))
	if len(seen) != 0 {
		t.Fatalf("a request no route matched was reported as %+v", seen)
	}
}
