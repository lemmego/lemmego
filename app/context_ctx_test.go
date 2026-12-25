package app_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"lemmego.org/app"
)

type ctxTestKey string

// A handler passes c where a context is wanted; it answers as the request's
// context does, including after a middleware replaced the request.
func TestCtxIsTheRequestContext(t *testing.T) {
	base, cancel := context.WithDeadline(context.WithValue(context.Background(), ctxTestKey("a"), "1"), time.Now().Add(time.Hour))
	r := httptest.NewRequest(http.MethodGet, "/", nil).WithContext(base)
	c := app.NewContext(nil, httptest.NewRecorder(), r)

	var ctx context.Context = c
	if got := ctx.Value(ctxTestKey("a")); got != "1" {
		t.Fatalf("Value = %v, want the request context's 1", got)
	}
	if d, ok := ctx.Deadline(); !ok || d.IsZero() {
		t.Fatalf("Deadline = %v, %v, want the request's", d, ok)
	}

	c.SetRequest(c.Request().WithContext(context.WithValue(c.RequestContext(), ctxTestKey("b"), "2")))
	if got := ctx.Value(ctxTestKey("b")); got != "2" {
		t.Fatalf("after SetRequest, Value = %v, want 2", got)
	}

	if ctx.Err() != nil {
		t.Fatal("Err before cancel")
	}
	cancel()
	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("Done not closed when the request's context was cancelled")
	}
	if !errors.Is(ctx.Err(), context.Canceled) {
		t.Fatalf("Err = %v, want context.Canceled", ctx.Err())
	}
}

// The application serving the request is found on c without the chain.
func TestCtxCarriesItsApplication(t *testing.T) {
	a := app.Configure(app.WithEnv(map[string]string{"APP_NAME": "ctxapp", "APP_ENV": "test"}))
	c := app.NewContext(a, httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
	got, ok := app.FromContext(c)
	if !ok || got != a {
		t.Fatalf("FromContext(c) = %v, %v, want the application", got, ok)
	}
}

var (
	slotA = app.NewCtxKey("a")
	slotB = app.NewCtxKey("b")
	slotC = app.NewCtxKey("c")
	slotD = app.NewCtxKey("d")
	slotE = app.NewCtxKey("e")
)

// SetValue is seen through c, through the request context and through a
// context derived from either — beyond the fields a Ctx keeps as well.
func TestCtxSetValue(t *testing.T) {
	c := app.NewContext(nil, httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
	keys := []*app.CtxKey{slotA, slotB, slotC, slotD, slotE}
	for i, k := range keys {
		c.SetValue(k, i)
	}
	c.SetValue(slotB, "replaced")
	derived := context.WithValue(c, ctxTestKey("x"), "y")
	for i, k := range keys {
		want := any(i)
		if k == slotB {
			want = "replaced"
		}
		for name, ctx := range map[string]context.Context{"c": c, "RequestContext": c.RequestContext(), "derived": derived} {
			if got := ctx.Value(k); got != want {
				t.Errorf("%s.Value(%s) = %v, want %v", name, k, got, want)
			}
		}
	}
	if c.Value(app.NewCtxKey("unset")) != nil {
		t.Error("an unset key has a value")
	}
}

// A request whose context is derived from the Ctx itself would make every
// lookup loop; SetRequest refuses it with a message saying what to do.
func TestCtxSetRequestRefusesACycle(t *testing.T) {
	c := app.NewContext(nil, httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
	defer func() {
		r := recover()
		if r == nil || !strings.Contains(r.(string), "c.RequestContext()") {
			t.Fatalf("recover() = %v, want a panic naming c.RequestContext()", r)
		}
	}()
	c.SetRequest(c.Request().WithContext(context.WithValue(c, ctxTestKey("k"), "v")))
}

// Looking a key up on c costs no allocation, from a field or the chain.
func TestCtxValueDoesNotAllocate(t *testing.T) {
	c := app.NewContext(nil, httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
	c.SetValue(slotA, 1)
	if n := testing.AllocsPerRun(100, func() { _ = c.Value(slotA); _ = c.Value(ctxTestKey("none")) }); n != 0 {
		t.Fatalf("Value allocates %v times", n)
	}
}

func BenchmarkCtxValue(b *testing.B) {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	ctx := r.Context()
	for i := range 8 {
		ctx = context.WithValue(ctx, ctxTestKey(rune('a'+i)), i)
	}
	c := app.NewContext(nil, httptest.NewRecorder(), r.WithContext(ctx))
	c.SetValue(slotA, 1)
	b.Run("slot", func(b *testing.B) {
		for b.Loop() {
			_ = c.Value(slotA)
		}
	})
	b.Run("chain", func(b *testing.B) {
		for b.Loop() {
			_ = c.Value(ctxTestKey("a"))
		}
	})
}
