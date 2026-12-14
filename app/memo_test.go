package app

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

// Every context built from one request shares its memo, however many layers
// apart they were built: a value loaded through one is there for the others.
func TestMemoIsSharedByEveryContextOfARequest(t *testing.T) {
	loads := 0
	load := func() (string, error) { loads++; return "settings", nil }

	var first, second string
	handler := withRequestMemo(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Two contexts from the same request, as a middleware and the route
		// each build one.
		early := r.WithContext(context.WithValue(r.Context(), struct{ k string }{"early"}, 1))
		late := r.WithContext(context.WithValue(r.Context(), struct{ k string }{"late"}, 2))
		first, _ = MemoContext(early.Context(), "tenant:1:settings", load)
		second, _ = MemoContext(late.Context(), "tenant:1:settings", load)
	}))
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))

	if loads != 1 || first != "settings" || second != "settings" {
		t.Fatalf("loaded %d times, got %q and %q; want one load shared", loads, first, second)
	}

	// The next request starts empty.
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
	if loads != 2 {
		t.Fatalf("a second request loaded %d times in all, want its own load", loads)
	}
}

// An error is not kept, ForgetMemo drops a value, and outside a request
// every call loads.
func TestMemoRetriesErrorsForgetsAndNeedsARequest(t *testing.T) {
	ctx := WithMemo(context.Background())
	calls := 0
	failing := func() (int, error) { calls++; return 0, errors.New("down") }
	_, _ = MemoContext(ctx, "k", failing)
	_, _ = MemoContext(ctx, "k", failing)
	if calls != 2 {
		t.Fatalf("a failed load was kept: %d calls, want 2", calls)
	}

	n := 0
	counting := func() (int, error) { n++; return n, nil }
	if v, _ := MemoContext(ctx, "count", counting); v != 1 {
		t.Fatalf("first = %d", v)
	}
	ForgetMemo(ctx, "count")
	if v, _ := MemoContext(ctx, "count", counting); v != 2 {
		t.Fatalf("after ForgetMemo = %d, want a fresh load", v)
	}

	bare := 0
	for range 2 {
		_, _ = MemoContext(context.Background(), "k", func() (int, error) { bare++; return bare, nil })
	}
	if bare != 2 {
		t.Fatalf("outside a request loaded %d times, want every call", bare)
	}
}
