package signedurl_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"lemmego.org/app"
	"lemmego.org/signedurl"
)

// A signed link to a named route verifies on that route and stops verifying
// once its path is changed.
func TestRouteSignsANamedRoute(t *testing.T) {
	const key = "test-key-0123456789"
	var link string
	engine := app.Configure(app.WithEnv(map[string]string{
		"APP_NAME": "signed", "APP_ENV": "test", "APP_URL": "https://example.test", "APP_KEY": key,
	}), app.WithRoutes([]app.RouteCallback{func(a app.App) {
		r := a.Router()
		r.Get("/unsubscribe/{id}", func(c app.Context) error { return c.Text([]byte("bye")) }).
			Name("newsletter.unsubscribe").
			UseBefore(signedurl.Middleware(func() []byte { return []byte(key) }))
		r.Get("/issue", func(c app.Context) error {
			var err error
			link, err = signedurl.Route(c, "newsletter.unsubscribe", time.Hour, 42)
			return err
		})
	}}))
	defer engine.Shutdown(context.Background())
	h := engine.Handler()
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/issue", nil))
	if !strings.HasPrefix(link, "https://example.test/unsubscribe/42?expires=") {
		t.Fatalf("link = %q", link)
	}
	path := strings.TrimPrefix(link, "https://example.test")
	for target, want := range map[string]int{path: 200, strings.Replace(path, "/42?", "/43?", 1): 403} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, target, nil))
		if w.Code != want {
			t.Errorf("GET %s = %d, want %d", target, w.Code, want)
		}
	}
}

func TestRouteNeedsAnApplication(t *testing.T) {
	_, err := signedurl.Route(context.Background(), "x", time.Hour)
	if err == nil || !strings.Contains(err.Error(), "no application") {
		t.Fatalf("err = %v", err)
	}
}
