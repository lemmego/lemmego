// Package app provides HTTP routing functionality including route registration,
// middleware management, and request handling for the Lemmego framework.
package app

import (
	"fmt"
	"net/http"
	"path"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"

	"lemmego.org/req"
)

const HTTPInKey = "input"

type Handler func(c Context) error

type Middleware func(next Handler) Handler

type HTTPMiddleware func(http.Handler) http.Handler

type RouteCallback func(a App)

// Router is the application's router, as a.Router() returns it.
//
// It is a pointer to the concrete HTTPRouter rather than an interface: there
// is one implementation, and an interface could not grow a method without
// breaking whoever implemented it. Code that declared a parameter as
// app.Router keeps compiling.
type Router = *HTTPRouter

// HTTPRouter registers the application's routes and serves them.
//
// Routes are registered while the application boots — by route callbacks
// and providers — and the table is frozen when it starts serving: each
// route's middleware and handlers are joined into one chain, the net/http
// middleware is composed around the mux once, and route names are indexed.
// Registering a route or a net/http middleware after that panics, because
// nothing would ever run it.
type HTTPRouter struct {
	routes           []*Route
	httpMiddlewares  []HTTPMiddleware
	basePrefix       string
	mux              *http.ServeMux
	beforeMiddleware []Handler
	afterMiddleware  []Handler

	// Set by freeze. handler is the net/http middleware composed around the
	// mux; names indexes the named routes. Neither changes afterwards, so
	// requests read them without a lock.
	frozen  bool
	handler http.Handler
	names   map[string]*Route

	// problems found while routes were registered, reported with the rest
	// of the table's when it is frozen.
	problems []error
}

// Route is one registered route. Its methods configure it and return it, so
// they chain:
//
//	r.Get("/posts/{id}", post.Show).Name("posts.show").Where("id", app.Digits)
type Route struct {
	Method           string
	Path             string
	Handlers         []Handler
	BeforeMiddleware []Handler
	AfterMiddleware  []Handler

	router      *HTTPRouter
	name        string
	namePrefix  string
	constraints []paramConstraint

	// Built by freeze: the chain always, the template for a named or
	// constrained route (others build theirs on first use).
	chain    []Handler
	template atomic.Pointer[routeTemplate]
	infoMemo atomic.Pointer[RouteInfo]
}

type paramConstraint struct {
	param string
	check Constraint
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

	// Name is the route's name, such as "posts.show", or empty for a route
	// with none.
	Name string `json:"name,omitempty"`

	// Params are the path's placeholders in order, such as ["id"].
	Params []string `json:"params,omitempty"`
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

func lastHandlerName(handlers []Handler) string {
	if len(handlers) == 0 {
		return ""
	}
	return handlerName(handlers[len(handlers)-1])
}

// Group is a set of routes under one path prefix, sharing middleware and a
// name prefix. A group made from a group inherits all three.
type Group struct {
	router           *HTTPRouter
	prefix           string
	namePrefix       string
	beforeMiddleware []Handler
	afterMiddleware  []Handler
}

// Group returns a group under prefix, inside this one.
func (g *Group) Group(prefix string) *Group {
	return &Group{
		router:           g.router,
		prefix:           path.Join(g.prefix, prefix),
		namePrefix:       g.namePrefix,
		beforeMiddleware: slices.Clone(g.beforeMiddleware),
		afterMiddleware:  slices.Clone(g.afterMiddleware),
	}
}

// Name adds prefix to the name of every route this group names from now on,
// and to its subgroups':
//
//	admin := r.Group("/admin").Name("admin.")
//	admin.Get("/", dashboard).Name("dashboard") // admin.dashboard
func (g *Group) Name(prefix string) *Group {
	g.namePrefix += prefix
	return g
}

// UseBefore adds middleware to the routes this group registers from now on.
func (g *Group) UseBefore(handlers ...Handler) *Group {
	g.beforeMiddleware = append(g.beforeMiddleware, handlers...)
	return g
}

// UseAfter adds handlers that run after the routes this group registers from
// now on, ahead of those added before.
func (g *Group) UseAfter(handlers ...Handler) *Group {
	g.afterMiddleware = append(slices.Clone(handlers), g.afterMiddleware...)
	return g
}

func (g *Group) addRoute(method, pattern string, handlers ...Handler) *Route {
	g.router.mustBeOpen("register " + method + " " + pattern)
	route := &Route{
		Method:           method,
		Path:             path.Join(g.prefix, pattern),
		Handlers:         handlers,
		BeforeMiddleware: slices.Concat(g.router.beforeMiddleware, g.beforeMiddleware),
		AfterMiddleware:  slices.Concat(g.afterMiddleware, g.router.afterMiddleware),
		router:           g.router,
		namePrefix:       g.namePrefix,
	}
	g.router.routes = append(g.router.routes, route)
	return route
}

func (g *Group) Get(pattern string, handlers ...Handler) *Route {
	return g.addRoute(http.MethodGet, pattern, handlers...)
}

func (g *Group) Post(pattern string, handlers ...Handler) *Route {
	return g.addRoute(http.MethodPost, pattern, handlers...)
}

func (g *Group) Put(pattern string, handlers ...Handler) *Route {
	return g.addRoute(http.MethodPut, pattern, handlers...)
}

func (g *Group) Patch(pattern string, handlers ...Handler) *Route {
	return g.addRoute(http.MethodPatch, pattern, handlers...)
}

func (g *Group) Delete(pattern string, handlers ...Handler) *Route {
	return g.addRoute(http.MethodDelete, pattern, handlers...)
}

func (g *Group) Head(pattern string, handlers ...Handler) *Route {
	return g.addRoute(http.MethodHead, pattern, handlers...)
}

func (g *Group) Options(pattern string, handlers ...Handler) *Route {
	return g.addRoute(http.MethodOptions, pattern, handlers...)
}

// newRouter creates a new router.
func newRouter() *HTTPRouter {
	return &HTTPRouter{
		routes:           []*Route{},
		httpMiddlewares:  []HTTPMiddleware{},
		mux:              http.NewServeMux(),
		beforeMiddleware: []Handler{},
		afterMiddleware:  []Handler{},
	}
}

// ServeHTTP serves a request through the net/http middleware and the mux.
//
// Once the table is frozen the middleware is already composed. Before that —
// a router driven directly, as a test may — it is composed per request.
func (r *HTTPRouter) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	if r.handler != nil {
		r.handler.ServeHTTP(w, req)
		return
	}
	r.compose().ServeHTTP(w, req)
}

func (r *HTTPRouter) compose() http.Handler {
	var handler http.Handler = r.mux
	for i := len(r.httpMiddlewares) - 1; i >= 0; i-- {
		handler = r.httpMiddlewares[i](handler)
	}
	return handler
}

// Group returns a group of routes under prefix.
func (r *HTTPRouter) Group(prefix string) *Group {
	return &Group{
		router:           r,
		prefix:           prefix,
		beforeMiddleware: []Handler{},
		afterMiddleware:  []Handler{},
	}
}

// UseBefore adds middleware to every route registered from now on.
func (r *HTTPRouter) UseBefore(handlers ...Handler) {
	r.mustBeOpen("add middleware")
	r.beforeMiddleware = append(r.beforeMiddleware, handlers...)
}

// UseAfter adds handlers that run after every route registered from now on,
// ahead of those added before.
func (r *HTTPRouter) UseAfter(handlers ...Handler) {
	r.mustBeOpen("add middleware")
	r.afterMiddleware = append(slices.Clone(handlers), r.afterMiddleware...)
}

func (r *HTTPRouter) HasRoute(method string, pattern string) bool {
	return slices.ContainsFunc(r.routes, func(route *Route) bool {
		return route.Method == method && route.Path == pattern
	})
}

// Routes reports every route registered through this router, in registration
// order.
//
// HasRoute could already answer "is this one route registered", which is the
// question a provider asks before adding its own. This answers "what is
// registered at all", which is the question a person or a tool asks.
//
// RouteInfo is a copy rather than the live *Route: a caller enumerating the
// table must not be able to rewrite it.
//
// Routes registered with Handle or HandleFunc are absent, because they go
// straight to the ServeMux and this router never sees them. A caller must not
// read an empty result as "nothing is served".
func (r *HTTPRouter) Routes() []RouteInfo {
	infos := make([]RouteInfo, 0, len(r.routes))
	for _, route := range r.routes {
		infos = append(infos, route.info())
	}
	return infos
}

func (r *HTTPRouter) Handle(pattern string, handler http.Handler) {
	r.mux.Handle(pattern, handler)
}

func (r *HTTPRouter) HandleFunc(pattern string, handler func(http.ResponseWriter, *http.Request)) {
	r.mux.HandleFunc(pattern, handler)
}

func (r *HTTPRouter) Get(pattern string, handlers ...Handler) *Route {
	return r.addRoute(http.MethodGet, pattern, handlers...)
}

func (r *HTTPRouter) Post(pattern string, handlers ...Handler) *Route {
	return r.addRoute(http.MethodPost, pattern, handlers...)
}

func (r *HTTPRouter) Put(pattern string, handlers ...Handler) *Route {
	return r.addRoute(http.MethodPut, pattern, handlers...)
}

func (r *HTTPRouter) Patch(pattern string, handlers ...Handler) *Route {
	return r.addRoute(http.MethodPatch, pattern, handlers...)
}

func (r *HTTPRouter) Delete(pattern string, handlers ...Handler) *Route {
	return r.addRoute(http.MethodDelete, pattern, handlers...)
}

func (r *HTTPRouter) Connect(pattern string, handlers ...Handler) *Route {
	return r.addRoute(http.MethodConnect, pattern, handlers...)
}

func (r *HTTPRouter) Head(pattern string, handlers ...Handler) *Route {
	return r.addRoute(http.MethodHead, pattern, handlers...)
}

func (r *HTTPRouter) Options(pattern string, handlers ...Handler) *Route {
	return r.addRoute(http.MethodOptions, pattern, handlers...)
}

func (r *HTTPRouter) Trace(pattern string, handlers ...Handler) *Route {
	return r.addRoute(http.MethodTrace, pattern, handlers...)
}

// Use adds one or more standard net/http middleware to the router. They are
// composed around the mux once, when the application starts serving.
func (r *HTTPRouter) Use(middlewares ...HTTPMiddleware) {
	r.mustBeOpen("add net/http middleware")
	r.httpMiddlewares = append(r.httpMiddlewares, middlewares...)
}

func (r *HTTPRouter) addRoute(method, pattern string, handlers ...Handler) *Route {
	r.mustBeOpen("register " + method + " " + pattern)
	route := &Route{
		Method:   method,
		Path:     path.Join(r.basePrefix, pattern),
		Handlers: handlers,
		// Copies rather than aliases: route.UseBefore appends to these
		// slices, and appending to a shared backing array would let two
		// routes overwrite each other's middleware.
		BeforeMiddleware: slices.Clone(r.beforeMiddleware),
		AfterMiddleware:  slices.Clone(r.afterMiddleware),
		router:           r,
	}
	r.routes = append(r.routes, route)
	return route
}

// mustBeOpen panics when the table is already frozen: whatever is being
// added would never run.
func (r *HTTPRouter) mustBeOpen(what string) {
	if r.frozen {
		panic("app: cannot " + what + " after the application started serving; register routes and middleware in a route callback or a provider")
	}
}

// UseBefore adds middleware to this route, after any it already has.
func (r *Route) UseBefore(handlers ...Handler) *Route {
	r.router.mustBeOpen("add middleware to " + r.Method + " " + r.Path)
	r.BeforeMiddleware = append(r.BeforeMiddleware, handlers...)
	return r
}

// UseAfter adds handlers that run after this route's, ahead of those it
// already has.
func (r *Route) UseAfter(handlers ...Handler) *Route {
	r.router.mustBeOpen("add middleware to " + r.Method + " " + r.Path)
	r.AfterMiddleware = append(slices.Clone(handlers), r.AfterMiddleware...)
	return r
}

// Name names the route, after the name prefix of the group that registered
// it, so a URL can be built from the name instead of the path:
//
//	r.Get("/posts/{id}", post.Show).Name("posts.show")
//	url, err := c.URL("posts.show", post.ID)
//
// Two routes with one name stop the application at boot.
func (r *Route) Name(name string) *Route {
	r.router.mustBeOpen("name " + r.Method + " " + r.Path)
	r.name = r.namePrefix + name
	return r
}

// RouteName returns the route's full name, or "" for an unnamed route.
func (r *Route) RouteName() string { return r.name }

// Where constrains a placeholder of the route's path: a request whose value
// fails check answers 404, and a URL built with such a value is an error.
//
//	r.Get("/posts/{id}", post.Show).Where("id", app.Digits)
//
// A placeholder the path does not have stops the application at boot.
func (r *Route) Where(param string, check Constraint) *Route {
	r.router.mustBeOpen("constrain " + r.Method + " " + r.Path)
	for i := range r.constraints {
		if r.constraints[i].param == param {
			r.constraints[i].check = check
			return r
		}
	}
	r.constraints = append(r.constraints, paramConstraint{param: param, check: check})
	return r
}

// info describes the route. Once the table is frozen it is built on first
// use and kept, since an observer asks for it on every request.
func (r *Route) info() RouteInfo {
	if p := r.infoMemo.Load(); p != nil {
		return *p
	}
	info := r.buildInfo()
	if r.router.frozen {
		r.infoMemo.Store(&info)
	}
	return info
}

// pathTemplate is the route's compiled path, built once the table is
// frozen and on every call before.
func (r *Route) pathTemplate() (*routeTemplate, error) {
	if t := r.template.Load(); t != nil {
		return t, nil
	}
	t, err := compileTemplate(r.Path)
	if err == nil && r.router.frozen {
		r.template.Store(t)
	}
	return t, err
}

func (r *Route) buildInfo() RouteInfo {
	info := RouteInfo{
		Method:      r.Method,
		Path:        r.Path,
		Handlers:    len(r.Handlers),
		Middlewares: len(r.BeforeMiddleware) + len(r.AfterMiddleware),
		Handler:     lastHandlerName(r.Handlers),
		Name:        r.name,
	}
	if t, _ := r.pathTemplate(); t != nil && len(t.params) > 0 {
		info.Params = t.params
	}
	return info
}

// freeze builds what serving needs, once: each route's path template and
// handler chain, the name index, and the net/http middleware composed around
// the mux. It returns every problem in the table at once — duplicate names,
// constraints on placeholders the path lacks, paths that cannot be parsed.
// Calling it again does nothing.
func (r *HTTPRouter) freeze() error {
	if r.frozen {
		return nil
	}
	problems := slices.Clone(r.problems)
	names := make(map[string]*Route)
	for _, route := range r.routes {
		route.chain = route.buildChain()
		if route.name == "" && len(route.constraints) == 0 {
			continue
		}
		t, err := compileTemplate(route.Path)
		if err != nil {
			problems = append(problems, fmt.Errorf("%s %s: %w", route.Method, route.Path, err))
			continue
		}
		route.template.Store(t)
		for _, c := range route.constraints {
			if !slices.Contains(t.params, c.param) {
				problems = append(problems, fmt.Errorf("%s %s: Where(%q) names a placeholder the path does not have", route.Method, route.Path, c.param))
			}
			if c.check == nil {
				problems = append(problems, fmt.Errorf("%s %s: Where(%q) has a nil constraint", route.Method, route.Path, c.param))
			}
		}
		if route.name != "" {
			if prior, ok := names[route.name]; ok {
				problems = append(problems, fmt.Errorf("route name %q is given to both %s %s and %s %s", route.name, prior.Method, prior.Path, route.Method, route.Path))
			} else {
				names[route.name] = route
			}
		}
	}
	if len(problems) > 0 {
		for _, route := range r.routes {
			route.template.Store(nil)
		}
		return &RouteTableError{Problems: problems}
	}
	r.names = names
	r.handler = r.compose()
	r.frozen = true
	return nil
}

// buildChain joins the route's middleware and handlers into the one slice
// every request on it walks. A route with constraints checks them first.
func (r *Route) buildChain() []Handler {
	chain := make([]Handler, 0, 1+len(r.BeforeMiddleware)+len(r.Handlers)+len(r.AfterMiddleware))
	if len(r.constraints) > 0 {
		constraints := slices.Clone(r.constraints)
		chain = append(chain, func(c Context) error {
			for _, pc := range constraints {
				if !pc.check(c.Param(pc.param)) {
					return ErrNotFound
				}
			}
			return c.Next()
		})
	}
	chain = append(chain, r.BeforeMiddleware...)
	chain = append(chain, r.Handlers...)
	return append(chain, r.AfterMiddleware...)
}

// RouteTableError is every problem found in the routing table when the
// application started serving. The application does not start with one.
type RouteTableError struct {
	Problems []error
}

func (e *RouteTableError) Error() string {
	var b strings.Builder
	b.WriteString("the routing table has ")
	if len(e.Problems) == 1 {
		b.WriteString("a problem:")
	} else {
		fmt.Fprintf(&b, "%d problems:", len(e.Problems))
	}
	for _, p := range e.Problems {
		b.WriteString("\n  - ")
		b.WriteString(p.Error())
	}
	return b.String()
}

func (e *RouteTableError) Unwrap() []error { return e.Problems }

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
