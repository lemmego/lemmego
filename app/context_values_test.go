package app_test

import (
	"context"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"lemmego.org/app"
)

var (
	defaultKey  = app.NewCtxKey("default")
	defaultKey2 = app.NewCtxKey("default2")
)

// A value a provider sets with SetContextValue is answered by the request's
// Ctx, its request context, contexts derived from either, and every context
// the application hands out — and a value set nearer the caller wins.
func TestSetContextValueReachesEveryContext(t *testing.T) {
	// A context made before the provider ran — as a command's is — still
	// sees the value, so ContextWithApp must read it when asked.
	var early context.Context
	engine := app.Configure(benchEnv(),
		app.WithProviders([]app.Provider{app.ProviderFunc(func(p *app.ProviderContext) error {
			if err := p.SetContextValue(defaultKey, "first"); err != nil {
				return err
			}
			if err := p.SetContextValue(defaultKey2, 2); err != nil {
				return err
			}
			return p.SetContextValue(defaultKey, "conn")
		})}),
		app.WithRoutes([]app.RouteCallback{func(a app.App) {
			early = app.ContextWithApp(context.Background(), a)
			a.Router().Get("/v", func(c app.Context) error {
				ctx := c
				derived := context.WithValue(ctx, ctxTestKey("x"), "y")
				for name, got := range map[string]any{
					"c":              ctx.Value(defaultKey),
					"RequestContext": ctx.RequestContext().Value(defaultKey),
					"derived":        derived.Value(defaultKey),
				} {
					if got != "conn" {
						t.Errorf("%s.Value = %v, want conn", name, got)
					}
				}
				if got := ctx.Value(defaultKey2); got != 2 {
					t.Errorf("second value = %v, want 2", got)
				}
				// Nearer the caller wins: a derived context, then SetValue.
				if got := context.WithValue(ctx, defaultKey, "block").Value(defaultKey); got != "block" {
					t.Errorf("derived override = %v, want block", got)
				}
				ctx.SetValue(defaultKey, "request")
				if ctx.Value(defaultKey) != "request" || ctx.RequestContext().Value(defaultKey) != "request" {
					t.Errorf("SetValue did not replace the default: %v, %v", ctx.Value(defaultKey), ctx.RequestContext().Value(defaultKey))
				}
				return c.Text([]byte("ok"))
			})
		}}))
	h := engine.Handler()
	t.Cleanup(func() { _ = engine.Shutdown(context.Background()) })

	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/v", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET /v = %d %s", w.Code, w.Body)
	}
	for name, ctx := range map[string]context.Context{
		"early":          early,
		"ContextWithApp": app.ContextWithApp(context.Background(), engine),
		"NewContext":     app.NewContext(engine, httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil)),
	} {
		if got := ctx.Value(defaultKey); got != "conn" {
			t.Errorf("%s.Value = %v, want conn", name, got)
		}
	}
	if got := context.Background().Value(defaultKey); got != nil {
		t.Errorf("a context the application did not make answers %v", got)
	}
}

// SetContextValue is a boot-time call: after Provide returns it is refused.
func TestSetContextValueOnlyDuringProvide(t *testing.T) {
	var saved *app.ProviderContext
	engine := app.Configure(benchEnv(), app.WithProviders([]app.Provider{app.ProviderFunc(func(p *app.ProviderContext) error {
		saved = p
		return nil
	})}))
	if err := engine.Boot(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = engine.Shutdown(context.Background()) })
	if err := saved.SetContextValue(defaultKey, 1); !errors.Is(err, app.ErrRegistrationClosed) {
		t.Fatalf("SetContextValue after Provide = %v, want ErrRegistrationClosed", err)
	}
	if err := saved.SetContextValue(nil, 1); err == nil {
		t.Fatal("a nil key was accepted")
	}
}

// The value is read from a field on every request: no allocation, and a
// lookup no slower than SetValue's.
func TestSetContextValueCostsARequestNothing(t *testing.T) {
	engine := app.Configure(benchEnv(), app.WithProviders([]app.Provider{app.ProviderFunc(func(p *app.ProviderContext) error {
		return p.SetContextValue(defaultKey, "conn")
	})}))
	if err := engine.Boot(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = engine.Shutdown(context.Background()) })
	c := app.NewContext(engine, httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
	if n := testing.AllocsPerRun(100, func() { _ = c.Value(defaultKey) }); n != 0 {
		t.Fatalf("Value allocates %v times", n)
	}
	// From a field of the Ctx, not the request's context: a request
	// replaced by one that knows nothing of the application still answers.
	c.SetRequest(c.Request().WithContext(context.Background()))
	if got := c.Value(defaultKey); got != "conn" {
		t.Fatalf("Value after SetRequest = %v, want conn from the Ctx's field", got)
	}
}

func TestCtxPage(t *testing.T) {
	for query, want := range map[string]int{
		"":                                       1,
		"?page=":                                 1,
		"?page=3":                                3,
		"?page=0":                                1,
		"?page=-4":                               1,
		"?page=abc":                              1,
		"?page=2.5":                              1,
		"?page=" + strconv.Itoa(math.MaxInt32+1): math.MaxInt32,
		"?page=99999999999999999999999":          math.MaxInt32,
	} {
		c := app.NewContext(nil, httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/"+query, nil))
		if got := c.Page(); got != want {
			t.Errorf("Page() for %q = %d, want %d", query, got, want)
		}
	}
}
