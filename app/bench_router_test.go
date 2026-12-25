package app_test

// What the router costs per request and per boot:
//
//	go test -run XXX -bench 'BenchmarkRoute|BenchmarkAppBoot' -benchmem -count 10 ./app
//
// It uses only API that v0.7.0 already had, so the same file measures the
// release before handler chains were built once at boot, and benchstat can
// compare the two.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"lemmego.org/app"
)

// discardWriter is a ResponseWriter that keeps nothing, so a benchmark
// measures the router rather than a recorder's buffer.
type discardWriter struct {
	header http.Header
	code   int
}

func (w *discardWriter) Header() http.Header         { return w.header }
func (w *discardWriter) Write(p []byte) (int, error) { return len(p), nil }
func (w *discardWriter) WriteHeader(code int)        { w.code = code }

type teapotError struct{}

func (teapotError) Error() string { return "teapot" }

type benchErrA struct{}

func (benchErrA) Error() string { return "a" }

type benchErrB struct{}

func (*benchErrB) Error() string { return "b" }

func benchEnv() app.OptFunc {
	return app.WithEnv(map[string]string{"APP_NAME": "bench", "APP_PORT": "0", "APP_ENV": "test"})
}

func benchServe(b *testing.B, h http.Handler, target string, wantCode int) {
	b.Helper()
	r := httptest.NewRequest(http.MethodGet, target, nil)
	w := &discardWriter{header: http.Header{}}
	h.ServeHTTP(w, r)
	if w.code != wantCode && !(wantCode == http.StatusOK && w.code == 0) {
		b.Fatalf("GET %s = %d, want %d", target, w.code, wantCode)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		clear(w.header)
		w.code = 0
		h.ServeHTTP(w, r)
	}
}

func benchEngine(b *testing.B, engine app.AppEngine) http.Handler {
	b.Helper()
	h := engine.Handler()
	b.Cleanup(func() { _ = engine.Shutdown(context.Background()) })
	return h
}

var hello = []byte("hello")

func BenchmarkRouteHello(b *testing.B) {
	engine := app.Configure(benchEnv(), app.WithRoutes([]app.RouteCallback{func(a app.App) {
		a.Router().Get("/hello", func(c app.Context) error { return c.Text(hello) })
	}}))
	benchServe(b, benchEngine(b, engine), "/hello", http.StatusOK)
}

func BenchmarkRouteParam(b *testing.B) {
	engine := app.Configure(benchEnv(), app.WithRoutes([]app.RouteCallback{func(a app.App) {
		a.Router().Get("/posts/{id}", func(c app.Context) error {
			if c.Param("id") != "42" {
				return c.NotFound()
			}
			return c.Text(hello)
		})
	}}))
	benchServe(b, benchEngine(b, engine), "/posts/42", http.StatusOK)
}

// Three application middlewares, one route middleware and two net/http
// middlewares in front of the same handler.
func BenchmarkRouteMiddleware3(b *testing.B) {
	pass := func(c app.Context) error { return c.Next() }
	httpPass := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { next.ServeHTTP(w, r) })
	}
	engine := app.Configure(benchEnv(), app.WithRoutes([]app.RouteCallback{func(a app.App) {
		a.Router().Get("/hello", func(c app.Context) error { return c.Text(hello) }).UseBefore(pass)
	}}))
	engine.WithMiddlewares([]app.Handler{pass, pass, pass})
	engine.WithHTTPMiddlewares([]app.HTTPMiddleware{httpPass, httpPass})
	benchServe(b, benchEngine(b, engine), "/hello", http.StatusOK)
}

// A handler whose error the application's error map answers, among six
// entries.
func BenchmarkRouteErrMap(b *testing.B) {
	mapped := func(c app.Context) error { return c.SetStatus(http.StatusTeapot).Text(hello) }
	errMap := app.ErrMap{
		app.ErrUnauthorized: mapped,
		app.ErrForbidden:    mapped,
		app.ErrBadRequest:   mapped,
		benchErrA{}:         mapped,
		&benchErrB{}:        mapped,
		teapotError{}:       mapped,
	}
	engine := app.Configure(benchEnv(), app.WithErrMap(errMap), app.WithRoutes([]app.RouteCallback{func(a app.App) {
		a.Router().Get("/teapot", func(c app.Context) error { return teapotError{} })
	}}))
	benchServe(b, benchEngine(b, engine), "/teapot", http.StatusTeapot)
}

// Booting an application with 200 routes in groups, to the handler Run
// would serve: configure, providers (none), middleware, routes, mux.
func BenchmarkAppBoot(b *testing.B) {
	pass := func(c app.Context) error { return c.Next() }
	h := func(c app.Context) error { return nil }
	routes := func(a app.App) {
		r := a.Router()
		for i := range 40 {
			g := r.Group(fmt.Sprintf("/r%d", i))
			g.UseBefore(pass)
			g.Get("/", h)
			g.Post("/", h)
			g.Get("/{id}", h)
			g.Put("/{id}", h)
			g.Delete("/{id}", h)
		}
	}
	b.ReportAllocs()
	for b.Loop() {
		engine := app.Configure(benchEnv(), app.WithRoutes([]app.RouteCallback{routes}))
		engine.WithMiddlewares([]app.Handler{pass})
		if engine.Handler() == nil {
			b.Fatal("no handler")
		}
		if err := engine.Shutdown(context.Background()); err != nil && !errors.Is(err, context.Canceled) {
			b.Fatal(err)
		}
	}
}
