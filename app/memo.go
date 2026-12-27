package app

import (
	"context"
	"net/http"
	"sync"
)

// requestMemo holds what Memo has loaded during one request.
//
// It is put on the request's context once, before any middleware runs, and
// it is a pointer: every context later derived from that request shares it.
// That is what c.Set cannot do. A value set on one Context is invisible to a
// second Context built from the same request earlier in the chain — which is
// exactly what i18n's late locale hook builds — so the user it loaded was
// loaded again by the route's own authentication.
type requestMemo struct {
	mu     sync.Mutex
	values map[string]any

	// routed is the router's Context for the request, once the router has
	// built it; see ContextOf.
	routed *Ctx
}

type requestMemoKey struct{}

// withRequestMemo gives every request a memo of its own. A pointer rather
// than an http.HandlerFunc, so the handler stays comparable, as the router it
// wraps is.
func withRequestMemo(next http.Handler) http.Handler { return &memoHandler{next: next} }

type memoHandler struct{ next http.Handler }

func (h *memoHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.next.ServeHTTP(w, r.WithContext(WithMemo(r.Context())))
}

// WithMemo returns a context with a fresh memo, for work that is not an
// HTTP request but wants one: a queued job, say, so a job's run reads the
// tenant's settings once. Every request is given one already.
func WithMemo(ctx context.Context) context.Context {
	return context.WithValue(ctx, requestMemoKey{}, &requestMemo{values: map[string]any{}})
}

func memoFrom(ctx context.Context) *requestMemo {
	memo, _ := ctx.Value(requestMemoKey{}).(*requestMemo)
	return memo
}

// Memo returns what load returned the first time key was asked for during
// this request, calling load only then. Use it for anything several parts of
// one request read — the current tenant's settings, a user's permissions —
// so it is read from the database once rather than once per reader.
//
// An error is not kept: the next caller tries again. Outside a request, as in
// a queued job, there is nothing to keep values in and load runs every time.
//
// The lock is not held while load runs, so a load may call Memo itself. Two
// callers racing on one key may both load; the last to finish is kept.
func Memo[T any](c Context, key string, load func() (T, error)) (T, error) {
	return MemoContext(c.RequestContext(), key, load)
}

// MemoContext is Memo for code that has a context.Context rather than an
// app.Context, such as a repository.
func MemoContext[T any](ctx context.Context, key string, load func() (T, error)) (T, error) {
	memo := memoFrom(ctx)
	if memo == nil {
		return load()
	}
	memo.mu.Lock()
	if value, ok := memo.values[key]; ok {
		memo.mu.Unlock()
		if typed, ok := value.(T); ok {
			return typed, nil
		}
	} else {
		memo.mu.Unlock()
	}

	value, err := load()
	if err != nil {
		return value, err
	}
	memo.mu.Lock()
	memo.values[key] = value
	memo.mu.Unlock()
	return value, nil
}

// ForgetMemo drops what Memo kept under key, so the rest of the request
// reads it afresh: after the request itself has changed it, for instance.
func ForgetMemo(ctx context.Context, key string) {
	if memo := memoFrom(ctx); memo != nil {
		memo.mu.Lock()
		delete(memo.values, key)
		memo.mu.Unlock()
	}
}

// ContextOf returns the router's Context for the request ctx belongs to: the
// one its middleware and handler run on, with the request as they have set it
// and the response writer that answers it. False before the router has built
// one — in an http.Handler middleware, say — and outside a request.
//
// It is for a hook handed only the request's context.Context or
// *http.Request, which runs during the request and must act on it rather
// than on a Context of its own: i18n's late locale hook, whose reader
// lookup may sign a reader in with a remember-me cookie and has to send the
// cookie that replaces it. A Context built with NewContext instead has no
// writer unless given one, and does not see what the route's middleware set.
// Like the Context itself, it belongs to the request and is not kept past it.
func ContextOf(ctx context.Context) (Context, bool) {
	memo := memoFrom(ctx)
	if memo == nil {
		return nil, false
	}
	memo.mu.Lock()
	defer memo.mu.Unlock()
	if memo.routed == nil {
		return nil, false
	}
	return memo.routed, true
}

// routing records c as the router's Context for its request.
func routing(c *Ctx) {
	if memo := memoFrom(c.request.Context()); memo != nil {
		memo.mu.Lock()
		memo.routed = c
		memo.mu.Unlock()
	}
}
