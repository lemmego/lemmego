package app

import (
	"context"
	"net/http"
)

type routeObserverKey struct{}

// ObserveRoute returns a context in which the router reports the route it
// matched to observe, once, before the route's middleware and handlers run.
//
// It is for code that wraps the router from outside, such as an HTTP
// middleware recording requests, and so runs before any route is known: it
// puts the observer on the request it passes on, and learns which route
// served the request when the router calls it. A request no registered route
// matched — a file server, the 404 catch-all — is never reported.
func ObserveRoute(ctx context.Context, observe func(RouteInfo)) context.Context {
	return context.WithValue(ctx, routeObserverKey{}, observe)
}

func notifyRouteObserver(r *http.Request, route *route) {
	if observe, ok := r.Context().Value(routeObserverKey{}).(func(RouteInfo)); ok && observe != nil {
		observe(route.info())
	}
}

func (r *route) info() RouteInfo {
	return RouteInfo{
		Method:      r.Method,
		Path:        r.Path,
		Handlers:    len(r.Handlers),
		Middlewares: len(r.BeforeMiddleware) + len(r.AfterMiddleware),
		Handler:     lastHandlerName(r.Handlers),
	}
}
