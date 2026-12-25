package app

import (
	"context"
	"net/http"
)

// appContextKey is the key an application stores itself under on a context.
type appContextKey struct{}

// ContextWithApp returns a copy of ctx carrying a.
//
// The application calls it on every context it hands out, so code that holds
// only a context.Context can reach the application it is running in:
//
//   - every HTTP request, before the first middleware runs, so a handler's
//     c.RequestContext() — and the ORM hooks a query made with it calls —
//     carries it;
//   - every job a worker runs, through the queue provider;
//   - every command, as cmd.Context(), and so every scheduled job the
//     scheduler dispatches from one;
//   - every event dispatched with Dispatch;
//   - the context apptest.App.Ctx returns.
//
// Read it back with FromContext, the application's configuration with
// ConfigFrom, and a module's or the project's with GetFrom. The context also
// answers every value a provider set with ProviderContext.SetContextValue —
// the default database connection, for one. Call it yourself
// only where you build a context outside the application, such as a
// goroutine started from Background.
func ContextWithApp(ctx context.Context, a App) context.Context {
	if a == nil {
		return ctx
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return &appCtx{Context: ctx, app: a, values: contextValuesOf(a)}
}

// FromContext returns the application ctx belongs to, and whether there is
// one. See ContextWithApp for which contexts carry it.
func FromContext(ctx context.Context) (App, bool) {
	if ctx == nil {
		return nil, false
	}
	a, ok := ctx.Value(appContextKey{}).(App)
	return a, ok && a != nil
}

// withApp puts the application on every request's context, outermost, so the
// HTTP middleware, the router, a raw handler mounted on it and anything those
// call all see the application that is serving the request.
//
// A pointer rather than an http.HandlerFunc, so the handler Handler returns
// stays comparable, as the router it wraps was.
func withApp(a App, next http.Handler) http.Handler {
	return &appHandler{app: a, next: next}
}

type appHandler struct {
	app  App
	next http.Handler
}

func (h *appHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.next.ServeHTTP(w, r.WithContext(ContextWithApp(r.Context(), h.app)))
}

// requestWithApp returns r with a on its context, unless it is already there.
func requestWithApp(a App, r *http.Request) *http.Request {
	if a == nil || r == nil {
		return r
	}
	if current, ok := FromContext(r.Context()); ok && current == a {
		return r
	}
	return r.WithContext(ContextWithApp(r.Context(), a))
}
