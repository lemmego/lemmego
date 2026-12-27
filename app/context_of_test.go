package app_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"lemmego.org/app"
)

// ContextOf finds the router's Context from the request an http.Handler
// middleware saw before routing — as i18n's late locale hook holds it — with
// what the route has set since and the writer that answers the request. In
// the middleware itself there is none yet, and outside a request none at all.
func TestContextOfFindsTheRoutersContext(t *testing.T) {
	var (
		early        *http.Request
		inMiddleware bool
		found        app.Context
		routed       app.Context
	)
	engine := app.Configure(benchEnv(), app.WithRoutes([]app.RouteCallback{func(a app.App) {
		a.Router().Use(func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				early = r
				_, inMiddleware = app.ContextOf(r.Context())
				next.ServeHTTP(w, r)
			})
		})
		a.Router().Get("/of", func(c app.Context) error {
			c.Set("tenant", "acme")
			routed = c
			found, _ = app.ContextOf(early.Context())
			return c.Text([]byte("ok"))
		})
	}}))
	h := engine.Handler()
	t.Cleanup(func() { _ = engine.Shutdown(context.Background()) })

	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/of", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET /of = %d %s", w.Code, w.Body)
	}
	if inMiddleware {
		t.Error("ContextOf answered in an http.Handler middleware, before the router built a Context")
	}
	if found == nil || found != routed {
		t.Fatalf("ContextOf(the middleware's request) = %v; want the route's Context %v", found, routed)
	}
	if found.Get("tenant") != "acme" || found.ResponseWriter() == nil {
		t.Fatalf("the Context found has tenant %v and writer %v; want what the route set and a writer", found.Get("tenant"), found.ResponseWriter())
	}
	if _, ok := app.ContextOf(context.Background()); ok {
		t.Error("ContextOf answered outside a request")
	}
}

// A Context with no response writer has nowhere to set a cookie: SetCookie
// does nothing rather than panic, so code handed such a Context — a hook's —
// does not take the request down with it.
func TestSetCookieOnAWriterlessContextDoesNotPanic(t *testing.T) {
	c := app.NewContext(nil, nil, httptest.NewRequest(http.MethodGet, "/", nil))
	if got := c.SetCookie(&http.Cookie{Name: "remember_token", Value: "x"}); got == nil {
		t.Fatal("SetCookie returned nil; want the Context, for chaining")
	}
}
