// Package app provides HTTP routing functionality including route registration,
// middleware management, and request handling for the Lemmego framework.
package app

import (
	"net/http"
	"path"
	"reflect"
	"runtime"
	"slices"

	"lemmego.org/req"
)

const HTTPInKey = "input"

type Handler func(c Context) error

type Middleware func(next Handler) Handler

type HTTPMiddleware func(http.Handler) http.Handler

type RouteCallback func(a App)

type route struct {
	Method           string
	Path             string
	Handlers         []Handler
	BeforeMiddleware []Handler
	AfterMiddleware  []Handler
	router           *httpRouter
}

// RouteInfo describes one registered route, for enumeration.
//
// Counts rather than the handler slices themselves: exposing the chain would
// invite callers to depend on an order the router is free to change. The one
// name given is the last handler's, which is the endpoint itself and what a
// reader looking for "the code serving this URL" wants.
type RouteInfo struct {
	Method      string `json:"method"`
	Path        string `json:"path"`
	Handlers    int    `json:"handlers"`
	Middlewares int    `json:"middlewares"`

	// Handler is the final handler's function name, package-qualified, such
	// as "example.com/app/internal/handlers/post.PostStoreHandler". A closure
	// reads as its enclosing function with a ".funcN" suffix. Empty for a
	// route with no handlers.
	Handler string `json:"handler,omitempty"`
}

// handlerName is a handler's function name, as the runtime knows it.
func handlerName(h Handler) string {
	if h == nil {
		return ""
	}
	fn := runtime.FuncForPC(reflect.ValueOf(h).Pointer())
	if fn == nil {
		return ""
	}
	return fn.Name()
}

type httpRouter struct {
	routes           []*route
	httpMiddlewares  []HTTPMiddleware
	basePrefix       string
	mux              *http.ServeMux
	beforeMiddleware []Handler
	afterMiddleware  []Handler
}

type routeGroup struct {
	router           *httpRouter
	prefix           string
	beforeMiddleware []Handler
	afterMiddleware  []Handler
}

func (g *routeGroup) Group(prefix string) *routeGroup {
	return &routeGroup{
		router:           g.router,
		prefix:           path.Join(g.prefix, prefix),
		beforeMiddleware: append([]Handler{}, g.beforeMiddleware...),
		afterMiddleware:  append([]Handler{}, g.afterMiddleware...),
	}
}

func (g *routeGroup) UseBefore(handlers ...Handler) {
	g.beforeMiddleware = append(g.beforeMiddleware, handlers...)
}

func (g *routeGroup) UseAfter(handlers ...Handler) {
	g.afterMiddleware = append(handlers, g.afterMiddleware...)
}

func (g *routeGroup) addRoute(method, pattern string, handlers ...Handler) *route {
	fullPath := path.Join(g.prefix, pattern)
	route := &route{
		Method:           method,
		Path:             fullPath,
		Handlers:         handlers,
		BeforeMiddleware: append(append([]Handler{}, g.router.beforeMiddleware...), g.beforeMiddleware...),
		AfterMiddleware:  append(append([]Handler{}, g.afterMiddleware...), g.router.afterMiddleware...),
		router:           g.router,
	}
	g.router.routes = append(g.router.routes, route)
	return route
}

func (g *routeGroup) Get(pattern string, handlers ...Handler) *route {
	return g.addRoute(http.MethodGet, pattern, handlers...)
}

func (g *routeGroup) Post(pattern string, handlers ...Handler) *route {
	return g.addRoute(http.MethodPost, pattern, handlers...)
}

func (g *routeGroup) Put(pattern string, handlers ...Handler) *route {
	return g.addRoute(http.MethodPut, pattern, handlers...)
}

func (g *routeGroup) Patch(pattern string, handlers ...Handler) *route {
	return g.addRoute(http.MethodPatch, pattern, handlers...)
}

func (g *routeGroup) Delete(pattern string, handlers ...Handler) *route {
	return g.addRoute(http.MethodDelete, pattern, handlers...)
}

// newRouter creates a new httpRouter-based router
func newRouter() *httpRouter {
	return &httpRouter{
		routes:           []*route{},
		httpMiddlewares:  []HTTPMiddleware{},
		mux:              http.NewServeMux(),
		beforeMiddleware: []Handler{},
		afterMiddleware:  []Handler{},
	}
}

func (r *httpRouter) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	var handler http.Handler = r.mux
	for i := len(r.httpMiddlewares) - 1; i >= 0; i-- {
		handler = r.httpMiddlewares[i](handler)
	}
	handler.ServeHTTP(w, req)
}

func (r *httpRouter) Group(prefix string) *routeGroup {
	return &routeGroup{
		router:           r,
		prefix:           prefix,
		beforeMiddleware: []Handler{},
		afterMiddleware:  []Handler{},
	}
}

func (r *httpRouter) UseBefore(handlers ...Handler) {
	r.beforeMiddleware = append(r.beforeMiddleware, handlers...)
}

func (r *httpRouter) UseAfter(handlers ...Handler) {
	r.afterMiddleware = append(handlers, r.afterMiddleware...)
}

func (r *httpRouter) HasRoute(method string, pattern string) bool {
	return slices.ContainsFunc(r.routes, func(route *route) bool {
		return route.Method == method && route.Path == pattern
	})
}

// Routes reports every route registered through this router, in registration
// order.
//
// HasRoute could already answer "is this one route registered", which is the
// question a provider asks before adding its own. This answers "what is
// registered at all", which is the question a person or a tool asks — and
// until now nothing could, so the only way to see an application's routing
// table was to read its source.
//
// RouteInfo is a copy rather than the live *route: a caller enumerating the
// table must not be able to rewrite it, and the handler chain is not
// meaningfully inspectable from outside anyway.
//
// Routes registered with Handle or HandleFunc are absent, because they go
// straight to the ServeMux and this router never sees them. A caller must not
// read an empty result as "nothing is served".
func lastHandlerName(handlers []Handler) string {
	if len(handlers) == 0 {
		return ""
	}
	return handlerName(handlers[len(handlers)-1])
}

func (r *httpRouter) Routes() []RouteInfo {
	infos := make([]RouteInfo, 0, len(r.routes))
	for _, route := range r.routes {
		infos = append(infos, RouteInfo{
			Method:      route.Method,
			Path:        route.Path,
			Handlers:    len(route.Handlers),
			Middlewares: len(route.BeforeMiddleware) + len(route.AfterMiddleware),
			Handler:     lastHandlerName(route.Handlers),
		})
	}
	return infos
}

func (r *httpRouter) Handle(pattern string, handler http.Handler) {
	r.mux.Handle(pattern, handler)
}

func (r *httpRouter) HandleFunc(pattern string, handler func(http.ResponseWriter, *http.Request)) {
	r.mux.HandleFunc(pattern, handler)
}

func (r *httpRouter) Get(pattern string, handlers ...Handler) *route {
	return r.addRoute(http.MethodGet, pattern, handlers...)
}

func (r *httpRouter) Post(pattern string, handlers ...Handler) *route {
	return r.addRoute(http.MethodPost, pattern, handlers...)
}

func (r *httpRouter) Put(pattern string, handlers ...Handler) *route {
	return r.addRoute(http.MethodPut, pattern, handlers...)
}

func (r *httpRouter) Patch(pattern string, handlers ...Handler) *route {
	return r.addRoute(http.MethodPatch, pattern, handlers...)
}

func (r *httpRouter) Delete(pattern string, handlers ...Handler) *route {
	return r.addRoute(http.MethodDelete, pattern, handlers...)
}

func (r *httpRouter) Connect(pattern string, handlers ...Handler) *route {
	return r.addRoute(http.MethodConnect, pattern, handlers...)
}

func (r *httpRouter) Head(pattern string, handlers ...Handler) *route {
	return r.addRoute(http.MethodHead, pattern, handlers...)
}

func (r *httpRouter) Options(pattern string, handlers ...Handler) *route {
	return r.addRoute(http.MethodOptions, pattern, handlers...)
}

func (r *httpRouter) Trace(pattern string, handlers ...Handler) *route {
	return r.addRoute(http.MethodTrace, pattern, handlers...)
}

// Use adds one or more standard net/http middleware to the router
func (r *httpRouter) Use(middlewares ...HTTPMiddleware) {
	r.httpMiddlewares = append(r.httpMiddlewares, middlewares...)
}

func (r *httpRouter) addRoute(method, pattern string, handlers ...Handler) *route {
	fullPath := path.Join(r.basePrefix, pattern)
	route := &route{
		Method:   method,
		Path:     fullPath,
		Handlers: handlers,
		// Copy rather than alias. route.UseBefore appends to these slices,
		// and appending to a shared backing array lets two router-level
		// routes silently overwrite each other's middleware. routeGroup's
		// addRoute already copies; this is the same fix for the router.
		BeforeMiddleware: append([]Handler{}, r.beforeMiddleware...),
		AfterMiddleware:  append([]Handler{}, r.afterMiddleware...),
		router:           r,
	}
	r.routes = append(r.routes, route)
	return route
}

func (r *route) UseBefore(handlers ...Handler) *route {
	r.BeforeMiddleware = append(r.BeforeMiddleware, handlers...)
	return r
}

func (r *route) UseAfter(handlers ...Handler) *route {
	r.AfterMiddleware = append(handlers, r.AfterMiddleware...)
	return r
}

// Input binds the request onto a copy of inputStruct and stashes it on the
// context, for a route that wants its input bound before the handler runs.
// Input binds the request onto a fresh copy of inputStruct and stashes it on
// the context, for a route that wants its input bound before the handler runs.
//
// A fresh copy per request, never inputStruct itself: the value passed here
// is captured once when the route is declared, so writing into it would share
// one struct between every concurrent request on that route.
func Input(inputStruct any) Middleware {
	return func(next Handler) Handler {
		return func(ctx Context) error {
			decoded := reflect.New(reflect.TypeOf(inputStruct).Elem()).Interface()
			if err := req.ParseInput(ctx, decoded); err != nil {
				return err
			}
			ctx.Set(HTTPInKey, decoded)
			return next(ctx)
		}
	}
}

type Router interface {
	Group(prefix string) *routeGroup
	UseBefore(handlers ...Handler)
	UseAfter(handlers ...Handler)
	HasRoute(method string, pattern string) bool
	Routes() []RouteInfo
	Handle(pattern string, handler http.Handler)
	HandleFunc(pattern string, handler func(http.ResponseWriter, *http.Request))
	Get(pattern string, handlers ...Handler) *route
	Post(pattern string, handlers ...Handler) *route
	Put(pattern string, handlers ...Handler) *route
	Patch(pattern string, handlers ...Handler) *route
	Delete(pattern string, handlers ...Handler) *route
	Connect(pattern string, handlers ...Handler) *route
	Head(pattern string, handlers ...Handler) *route
	Options(pattern string, handlers ...Handler) *route
	Trace(pattern string, handlers ...Handler) *route
	Use(middlewares ...HTTPMiddleware)
}
