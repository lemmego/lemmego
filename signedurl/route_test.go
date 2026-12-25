package signedurl_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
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

// A link expires by the application's clock: signed for an hour, it is
// refused once the clock has moved past it, without sleeping.
func TestALinkExpiresByTheApplicationsClock(t *testing.T) {
	const key = "test-key-0123456789"
	var link string
	engine := app.Configure(app.WithEnv(map[string]string{
		"APP_NAME": "signed", "APP_ENV": "test", "APP_URL": "https://example.test", "APP_KEY": key,
	}), app.WithRoutes([]app.RouteCallback{func(a app.App) {
		r := a.Router()
		r.Get("/invites/{id}", func(c app.Context) error { return c.Text([]byte("welcome")) }).
			Name("invites.accept").
			UseBefore(signedurl.Middleware(func() []byte { return []byte(key) }))
		r.Get("/issue", func(c app.Context) error {
			var err error
			link, err = signedurl.Route(c, "invites.accept", time.Hour, 7)
			return err
		})
	}}))
	defer engine.Shutdown(context.Background())
	at := time.Date(2000, 1, 1, 9, 0, 0, 0, time.UTC)
	engine.Clock().Freeze(at)
	h := engine.Handler()
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/issue", nil))
	if want := "expires=" + strconv.FormatInt(at.Add(time.Hour).Unix(), 10); !strings.Contains(link, want) {
		t.Fatalf("link %q does not expire an hour after the frozen clock (%s)", link, want)
	}
	path := strings.TrimPrefix(link, "https://example.test")
	get := func() int {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		return w.Code
	}
	if code := get(); code != http.StatusOK {
		t.Fatalf("a fresh link answered %d", code)
	}
	engine.Clock().Travel(61 * time.Minute)
	if code := get(); code != http.StatusForbidden {
		t.Fatalf("a link an hour and a minute old answered %d, want 403", code)
	}
}
