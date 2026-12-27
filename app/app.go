// Package app provides the core application framework for Lemmego.
//
// This package contains the main application container, dependency injection system,
// HTTP routing, middleware pipeline, and service registration mechanisms.
// It serves as the central orchestrator for all framework components.
package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"maps"

	"lemmego.org/clock"
	"lemmego.org/event"
	"lemmego.org/session"

	"log"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"lemmego.org/config"
	"lemmego.org/req"
	"lemmego.org/shared"

	"github.com/spf13/cobra"
	"lemmego.org/migration/cmd"
)

// M is a convenience type for map[string]any: a JSON body, Inertia props, a
// replacement set.
//
//	return c.JSON(app.M{"message": "pong"})
//
// It also implements error, for one deprecated reason: a handler that
// returns an M as its error answers with the M's JSON and status 200,
// whether it returns the M itself or wraps it (fmt.Errorf's %w,
// errors.Join), and the first such answer in a process logs a warning naming
// the route. Write c.JSON(m) instead. In v0.9.0 M stops implementing error,
// and the compiler will point at every handler still returning one.
type M map[string]any

// Error returns the map encoded as JSON.
//
// Deprecated: M will stop implementing error in v0.9.0. A handler answers
// with return c.JSON(m), and an M that should be an error is an error
// value of its own, such as c.BadRequest(err).
func (m M) Error() string {
	jsonEncoded, err := json.Marshal(m)
	if err != nil {
		return err.Error()
	}
	return string(jsonEncoded)
}

// Bootstrapper defines the interface for configuring and starting the application.
// It provides a fluent API for registering various application components before
// the application starts handling requests.
type Bootstrapper interface {
	// WithCommands registers CLI commands with the application
	WithCommands(commands []Command) Bootstrapper
	WithPreBootCommands(commands []Command) Bootstrapper

	// WithMiddlewares registers global middleware that runs before route handlers
	WithMiddlewares(middlewares []Handler) Bootstrapper

	// WithHTTPMiddlewares registers HTTP-level middleware in the request pipeline
	WithHTTPMiddlewares(middlewares []HTTPMiddleware) Bootstrapper

	// WithRoutes registers route callback functions for defining application routes
	WithRoutes(routeCallbacks []RouteCallback) Bootstrapper

	// WithProviders registers service providers that configure application services
	WithProviders(providers []Provider) Bootstrapper

	// WithErrMap registers errMap that handles custom errors caught by the router
	WithErrMap(errMap ErrMap) Bootstrapper

	// Run starts the application, either as a web server or CLI command processor
	Run()

	// Handler boots the application and returns the http.Handler that Run
	// would serve, without binding a port.
	//
	// It exists so a test can drive a fully booted application through
	// httptest: providers registered, middleware and routes installed, the
	// session wrapper in place. Run is this plus a listener and signal
	// handling, so the handler under test is the handler that ships.
	//
	// Repeated calls return the same handler. Use Run for server timeouts
	// and graceful shutdown.
	Handler() http.Handler
}

// AppCore defines the core functionality available to the application.
// It provides access to configuration, routing, sessions, file systems,
// and service management capabilities.
type AppCore interface {
	// Config returns the application's typed configuration (APP_* and the
	// generated-code paths), resolved in the configure phase. It is never nil.
	Config() *Config

	// Router returns the HTTP router for registering routes
	Router() Router

	// FileSystem resolves storage disks. It is nil when no filesystem
	// provider is registered, which the file methods on Context handle.
	FileSystem() FileSystem

	// RunningInConsole returns true if the application is running as a CLI command
	RunningInConsole() bool

	// InProduction returns true if the application is running in production environment
	InProduction() bool

	// Services returns a read view of this application's services.
	Services() ServiceView

	// HealthChecker returns the application's health checker.
	//
	// One per application, so a check registered by a provider at boot is
	// the same check the HTTP handler runs. See health.go.
	HealthChecker() *HealthChecker

	// Clock is the application's clock, which the framework reads wherever
	// time decides what happens — timestamps, expiry, rate-limit windows, when
	// a job is due — and which a test can freeze or move. It is never nil.
	Clock() *clock.Clock

	// Events is the application's table of typed event listeners, which
	// event.Listen adds to and event.Dispatch reaches through any context
	// the application hands out. It is never nil.
	Events() *event.Listeners

	// EventEmitter is the string-named events of v0.7.
	//
	// Deprecated: use typed events — event.Listen and event.Dispatch. The
	// string API keeps working through v0.8.x and is removed in v0.9.0.
	EventEmitter
}

// App represents the main application interface that combines core functionality.
// It serves as the primary interface for application instances.
type App interface {
	AppCore
}

// AppEngine combines bootstrapping and core functionality.
// It represents the complete application engine that can be configured and run.
type AppEngine interface {
	Boot() error
	Shutdown(context.Context) error

	// PopulateRoutes invokes the route callbacks so Router().Routes()
	// reports the routing table, without serving or binding a port. Safe to
	// call repeatedly.
	//
	// It is part of the lifecycle, with Boot and Shutdown, rather than of
	// App: a handler or a provider holding an App has no business building
	// the routing table. Code that only reads the table and is handed an App
	// — a console command — asserts it to RoutePopulator.
	PopulateRoutes()

	Bootstrapper
	AppCore
}

// application is the main application implementation that manages the entire
// framework lifecycle including configuration, routing, middleware, services,
// and request handling.
type application struct {
	mu                sync.Mutex       // Mutex for thread-safe operations
	router            *HTTPRouter      // HTTP router for handling requests
	routeCallbacks    []RouteCallback  // Route registration callbacks
	commands          []Command        // CLI commands
	preBootCommands   []Command        // CLI commands dispatched before providers boot
	middleware        []Handler        // Application-level middleware
	httpMiddleware    []HTTPMiddleware // HTTP-level middleware
	errMap            ErrMap           // Application-level middleware
	runningInConsole  bool             // True if running as CLI command
	routeCallbacksRun int

	publishables []*Publishable // Assets and files that can be published
	providers    []Provider     // Service providers for dependency injection
	// providerSlots is providers in the order they start — sorted by their
	// declared needs in the configure phase — with where each was listed.
	providerSlots []providerSlot
	// trace times the boot when LEMMEGO_BOOT_TRACE is set; nil otherwise,
	// and then nothing is timed. traceOut is where it is printed (stderr).
	trace           *bootTrace
	traceOut        io.Writer
	serviceRegistry *ServiceRegistry // Container for registered services
	eventRegistry   *eventRegistry   // the deprecated string events
	events          *event.Listeners // typed events; see Events

	// healthChecker is created once, lazily. See HealthChecker.
	healthChecker *HealthChecker
	healthOnce    sync.Once

	// clock is the application's clock; its zero value reads the system
	// clock. See Clock.
	clock clock.Clock

	lifecycleMu      sync.Mutex
	bootAttempted    bool
	bootErr          error
	closed           bool
	shutdownErr      error
	startedProviders []Provider
	handler          http.Handler

	// shuttingDown is set when Shutdown starts; a request arriving after
	// that answers 503. Atomic, because every request reads it.
	shuttingDown atomic.Bool

	// mAsErrorWarned records that the deprecation of returning an M as an
	// error has been logged, so it is logged once per process.
	mAsErrorWarned atomic.Bool

	// contextValues are what providers set with SetContextValue, answered
	// by every context the application hands out. See context_values.go.
	contextValues atomic.Pointer[contextValues]

	// errMatch is errMap prepared when the application starts serving, so a
	// request's error is matched with map lookups along its chain.
	errMatch *errMatcher

	// The configure phase: what the options asked for, and what it resolved.
	options       *Options
	configureOnce sync.Once
	configureErr  error
	appConfig     atomic.Pointer[Config]
	configs       *configStore
	env           *config.Env
}

// Clock returns the application's clock.
func (a *application) Clock() *clock.Clock { return &a.clock }

// Events returns the application's typed event listeners.
func (a *application) Events() *event.Listeners { return a.events }

// On registers a listener for a string-named event.
//
// Deprecated: use event.Listen with a typed event. On keeps working through
// v0.8.x and is removed in v0.9.0.
func (a *application) On(name string, listener EventListener) {
	a.eventRegistry.On(name, listener)
}

// Dispatch delivers a string-named event to its listeners with no context.
//
// Deprecated: use event.Dispatch with a typed event. Dispatch keeps working
// through v0.8.x and is removed in v0.9.0.
func (a *application) Dispatch(name string, payload ...any) {
	a.DispatchContext(ContextWithApp(context.Background(), a), name, payload...)
}

// DispatchContext delivers a string-named event to its listeners.
//
// A single payload reaches a listener as itself, so a listener registered for
// one value can assert its type directly. Several payloads reach it as
// []any.
//
// Listeners run synchronously on the calling goroutine, in registration
// order. A listener's error is logged rather than returned, and a listener's
// panic is contained.
//
// ServerStarted and ServerStopping are announced to typed listeners too, as
// ServerStartedEvent and ServerStoppingEvent, so a listener of either kind
// hears the framework's lifecycle while both exist.
//
// Deprecated: use event.Dispatch with a typed event, whose listeners' errors
// come back to the caller. DispatchContext keeps working through v0.8.x and
// is removed in v0.9.0.
func (a *application) DispatchContext(ctx context.Context, name string, payload ...any) {
	switch len(payload) {
	case 0:
		a.eventRegistry.Dispatch(ctx, name, nil)
	case 1:
		a.eventRegistry.Dispatch(ctx, name, payload[0])
	default:
		a.eventRegistry.Dispatch(ctx, name, payload)
	}
	var err error
	switch name {
	case ServerStarted:
		err = event.DispatchTo(a.events, ctx, ServerStartedEvent{})
	case ServerStopping:
		err = event.DispatchTo(a.events, ctx, ServerStoppingEvent{})
	default:
		return
	}
	if err != nil {
		slog.ErrorContext(ctx, "an event listener failed", "event", name, "error", err)
	}
}

func (a *application) WithProviders(providers []Provider) Bootstrapper {
	a.providers = append(a.providers, providers...)
	return a
}

// Options contains configuration options for creating a new application instance.
// It allows specifying commands, routes, and providers during application
// initialization; configuration comes from the environment, through WithEnv,
// WithAppConfig, WithSettings and WithOverride.
type Options struct {
	Commands        []Command       // CLI commands to register
	PreBootCommands []Command       // CLI commands dispatched before providers boot
	Routes          []RouteCallback // Route registration callbacks
	Providers       []Provider      // Service providers to register
	ErrMap          ErrMap          // Service providers to register

	// Listeners register the application's event listeners when it is
	// configured, before any provider runs. Set by WithListeners.
	Listeners []func(*event.Listeners)

	// Set by WithEnv, WithAppConfig, WithSettings and WithOverride, and read
	// by the configure phase.
	env            map[string]string
	appConfigHooks []func(*Config, *ConfigContext)
	settings       []func(*ConfigContext)
	overrides      []*override

	// Set by WithSharedProcess. See process.go.
	sharedProcess bool
}

// OptFunc is a function that modifies Options during application configuration.
// It enables a functional options pattern for flexible application setup.
type OptFunc func(opts *Options)

// WithListeners registers event listeners on the application when it is
// configured, before any provider runs — the bundle's Listeners function,
// internal/listeners.Register in a scaffolded project:
//
//	func Register(l *event.Listeners) {
//		event.Listen(l, func(ctx context.Context, e events.UserRegistered) error { … })
//	}
func WithListeners(register ...func(*event.Listeners)) OptFunc {
	return func(opts *Options) {
		opts.Listeners = append(opts.Listeners, register...)
	}
}

func (a *application) Router() Router {
	return a.router
}

// FileSystem returns the registered filesystem, or nil when there is none.
//
// Lookup rather than Get: an application that never registered the
// provider has no business being taken down on the first request that
// merely *could* touch a file, and every caller here already tests for
// nil. Those tests were dead code while this panicked.
func (a *application) FileSystem() FileSystem {
	fm, _ := Lookup[FileSystem](a)
	return fm
}

func (a *application) Services() ServiceView {
	return ServiceView{registry: a.serviceRegistry}
}

// WithCommands returns an OptFunc that registers CLI commands with the application.
func WithCommands(commands []Command) OptFunc {
	return func(opts *Options) {
		opts.Commands = commands
	}
}

// WithPreBootCommands registers commands that run before providers are booted.
// These commands must not depend on provider-registered services.
func WithPreBootCommands(commands []Command) OptFunc {
	return func(opts *Options) { opts.PreBootCommands = commands }
}

// WithRoutes returns an OptFunc that registers route callbacks with the application.
func WithRoutes(routes []RouteCallback) OptFunc {
	return func(opts *Options) {
		opts.Routes = routes
	}
}

// WithProviders returns an OptFunc that registers service providers with the application.
func WithProviders(providers []Provider) OptFunc {
	return func(opts *Options) {
		opts.Providers = providers
	}
}

// WithErrMap returns an OptFunc that registers error map with the application.
func WithErrMap(errMap ErrMap) OptFunc {
	return func(opts *Options) {
		opts.ErrMap = errMap
	}
}

// Configure creates and configures a new application instance using functional options.
// It initializes the application with the provided configuration, commands, routes, and providers.
func Configure(optFuncs ...OptFunc) AppEngine {
	opts := &Options{}

	for _, optFunc := range optFuncs {
		optFunc(opts)
	}

	i := &application{
		mu:               sync.Mutex{},
		router:           newRouter(),
		runningInConsole: len(os.Args) > 1,
		serviceRegistry:  newServiceRegistry(),
		eventRegistry:    newEventRegistry(),
		events:           event.New(),
		options:          opts,
		configs:          newConfigStore(),
	}

	if opts.Commands != nil && len(opts.Commands) > 0 {
		i.commands = append(i.commands, opts.Commands...)
	}
	i.preBootCommands = append(i.preBootCommands, opts.PreBootCommands...)

	if opts.Routes != nil {
		i.routeCallbacks = append(i.routeCallbacks, opts.Routes...)
	}

	if opts.Providers != nil {
		i.providers = append(i.providers, opts.Providers...)
	}
	i.errMap = opts.ErrMap
	for _, register := range opts.Listeners {
		if register != nil {
			register(i.events)
		}
	}

	return i
}

// InProduction reports whether this application's APP_ENV is "production".
func (a *application) InProduction() bool {
	return a.Config().InProduction()
}

func (a *application) RunningInConsole() bool {
	return a.runningInConsole
}

// WithRoutes calls the provided callback and registers the routes
func (a *application) WithRoutes(routeCallbacks []RouteCallback) Bootstrapper {
	a.routeCallbacks = append(a.routeCallbacks, routeCallbacks...)
	return a
}

// WithMiddlewares accepts a slice of global middleware
func (a *application) WithMiddlewares(middlewares []Handler) Bootstrapper {
	a.middleware = append(a.middleware, middlewares...)
	return a
}

// WithHTTPMiddlewares accepts a slice of global middleware
func (a *application) WithHTTPMiddlewares(httpMiddlewares []HTTPMiddleware) Bootstrapper {
	a.httpMiddleware = append(a.httpMiddleware, httpMiddlewares...)
	return a
}

// WithCommands registers the commands
func (a *application) WithCommands(commands []Command) Bootstrapper {
	a.commands = commands
	return a
}

func (a *application) WithPreBootCommands(commands []Command) Bootstrapper {
	a.preBootCommands = append(a.preBootCommands, commands...)
	return a
}

// WithErrMap registers the error map
func (a *application) WithErrMap(errMap ErrMap) Bootstrapper {
	a.errMap = errMap
	return a
}

// registerCommands runs the CLI and reports whether the command failed.
//
// It returns the error rather than panicking on it. Cobra has already printed
// the message and the usage by this point, so a panic would print it a second
// time under a goroutine dump — which makes a mistyped command or an ordinary
// expected failure look like the framework crashed. Returning it also lets the
// caller shut down cleanly before exiting.
func (a *application) registerCommands() error {
	for _, command := range a.commands {
		rootCmd.AddCommand(command(a))
	}

	rootCmd.AddCommand(publishCmd)

	rootCmd.AddCommand(cmd.MigrateCmd)

	// The application rides on the command's context, so a command's RunE
	// reaches it — and its configuration — through cmd.Context().
	return rootCmd.ExecuteContext(ContextWithApp(context.Background(), a))
}

func (a *application) registerProviders() error {
	slots := a.providerSlots
	if slots == nil {
		// Not sorted by a configure phase: the order listed.
		slots = make([]providerSlot, len(a.providers))
		for i, p := range a.providers {
			slots[i] = providerSlot{provider: p, listed: i + 1}
		}
	}
	for _, slot := range slots {
		label := slot.label()
		// A required need is checked before the provider starts, so the
		// error names what is missing rather than whatever the provider
		// does without it.
		if err := a.checkNeeds(slot, slots); err != nil {
			return err
		}
		a.startedProviders = append(a.startedProviders, slot.provider)
		var started time.Time
		if a.trace != nil {
			started = time.Now()
		}
		err := a.registerProvider(slot.provider, label)
		if a.trace != nil {
			a.trace.provided(slot, time.Since(started), err)
		}
		if err != nil {
			return fmt.Errorf("%s: %w", label, err)
		}
	}
	return nil
}

func (a *application) registerProvider(provider Provider, label string) (err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("setup panicked (%T)", recovered)
		}
	}()
	if err := a.provide(provider, label); err != nil {
		return err
	}
	if cp, ok := provider.(CommandProvider); ok {
		a.commands = append(a.commands, cp.AddCommands()...)
	}
	if pp, ok := provider.(PublishableProvider); ok {
		a.publishables = append(a.publishables, pp.AddPublishables()...)
	}
	if mp, ok := provider.(MiddlewareProvider); ok {
		a.middleware = append(a.middleware, mp.AddMiddlewares()...)
	}
	if rp, ok := provider.(RouteProvider); ok {
		a.routeCallbacks = append(a.routeCallbacks, rp.AddRoutes())
	}
	if ep, ok := provider.(ErrMapProvider); ok {
		authErrMap := ep.AddErrMap()
		maps.Copy(authErrMap, a.errMap)
		a.errMap = authErrMap
	}
	return nil
}

func (a *application) registerMiddlewares() {
	if a.router != nil {
		for _, middleware := range a.httpMiddleware {
			a.router.Use(middleware)
		}

		for _, middleware := range a.middleware {
			a.router.UseBefore(middleware)
		}
	}
}

// PopulateRoutes invokes the route callbacks so Router().Routes() reports the
// application's routing table, without installing handlers on the mux, binding
// a port, or re-running providers.
//
// It exists because the table was only ever built on the way to serving HTTP:
// registerRoutes runs from serveHandler, so a console command saw an empty
// router however many routes the application serves. Anything that wants to
// *read* the table — a `routes` command, lemmego/mcp's list-routes — had no way
// to get it.
//
// Safe to call more than once, and safe to call before serving: the callbacks
// run at most once for the life of the application, so a later serveHandler
// reuses what this built rather than registering everything twice.
func (a *application) PopulateRoutes() {
	a.runRouteCallbacks()
}

// runRouteCallbacks invokes the route callbacks exactly once.
//
// Guarded because the callbacks append to a.router.routes, so running them
// twice would double every route — and the second registration would also hit
// the mux, where re-registering a pattern panics.
func (a *application) runRouteCallbacks() {
	for a.routeCallbacksRun < len(a.routeCallbacks) {
		cb := a.routeCallbacks[a.routeCallbacksRun]
		a.routeCallbacksRun++
		cb(a)
	}
}

func (a *application) registerRoutes() error {
	a.runRouteCallbacks()

	// Register the default before routes are copied into the mux.
	if !a.router.HasRoute("GET", "/error") {
		a.router.Get("/error", func(c Context) error {
			err, _ := c.PopSessionAs[string]("error")
			return c.SetStatus(http.StatusInternalServerError).HTML([]byte("<html><body><code>" + html.EscapeString(err) + "</code></body></html>"))
		})
	}

	// Each route's chain, its path template and the name index are built
	// here, once; a duplicate name or a constraint on a placeholder the path
	// lacks stops the application before anything is mounted.
	if err := a.router.freeze(); err != nil {
		return err
	}
	a.errMatch = newErrMatcher(a.errMap)

	for _, route := range a.router.routes {
		slog.Debug("Registering route", "method", route.Method, "path", route.Path)
		a.router.mux.HandleFunc(route.Method+" "+route.Path, a.routeHandler(route))
	}

	// Under the application's root, which is the working directory unless
	// something (apptest) says otherwise.
	appCfg := a.Config()
	a.router.mux.Handle("GET /static/", staticFiles("/static/", appCfg.Path("static")))
	a.router.mux.Handle("GET /public/", staticFiles("/public/", appCfg.Path("public")))

	// The built frontend bundle, which nothing served.
	//
	// Vite writes to public/build and lemmego/inertia emits manifest-based
	// tags under "/build/" (its BuildDir default), so a production page asks
	// for /build/assets/app-HASH.js — and /public/ does not match it. The
	// catch-all answered 404 for every asset.
	//
	// It could only ever have worked in development, where public/hot exists
	// and the tags point at the Vite dev server instead: so an Inertia
	// project was correct under `lemmego dev` and arrived in production with
	// server-rendered markup, no stylesheet and no hydration. A 200 with a
	// styled-looking page is what the SSR guard checks for, so nothing in the
	// stack reported it either.
	//
	// Harmless for a project with no frontend build: the directory is absent
	// and the handler answers 404, exactly as the catch-all did.
	a.router.mux.Handle("GET /build/", staticFiles("/build/", appCfg.Path("public/build")))

	// The icons a browser asks for at the site's root without being told:
	// /favicon.ico above all, which Brave and Safari fall back to when a page
	// names no icon. public/ answered only under /public/, so every app's
	// tab was blank in those browsers. An app's own route for one wins.
	for _, name := range rootIconFiles {
		if !a.router.HasRoute("GET", "/"+name) {
			a.router.mux.Handle("GET /"+name, staticFiles("/", appCfg.Path("public")))
		}
	}

	// Catch-all 404 — an unmatched route is answered as a handler returning
	// ErrNotFound is: the error map's entry, or the built-in 404 page.
	a.router.mux.HandleFunc("/{path...}", func(w http.ResponseWriter, r *http.Request) {
		ctx := &Ctx{app: a, request: r, writer: w, handlers: notFoundChain, index: -1, slots: a.ctxSeed()}
		routing(ctx)
		if err := ctx.Next(); err != nil {
			a.handleError(ctx, err)
		}
	})
	return nil
}

// notFoundChain is the catch-all's chain, shared by every unmatched request.
var notFoundChain = []Handler{func(_ Context) error { return ErrNotFound }}

// routeHandler serves one route. Everything it needs — the route's chain,
// the error handlers by type — was built when the application started
// serving, so a request allocates its Ctx and nothing else here.
func (a *application) routeHandler(route *Route) http.HandlerFunc {
	chain := route.chain
	return func(w http.ResponseWriter, r *http.Request) {
		notifyRouteObserver(r, route)
		if a.shuttingDown.Load() {
			http.Error(w, "Service Unavailable", http.StatusServiceUnavailable)
			return
		}
		ctx := &Ctx{app: a, request: r, writer: w, handlers: chain, index: -1, slots: a.ctxSeed()}
		routing(ctx)
		defer ctx.cleanupMultipartForm()
		if err := ctx.Next(); err != nil {
			a.handleError(ctx, err)
		}
	}
}

// handleError answers a request whose chain returned err: the application's
// error map first — the entry that is, or whose type is, the outermost error
// in the chain that has one — then the framework's own answers.
func (a *application) handleError(ctx *Ctx, err error) {
	err = notFoundAsHTTP(err)
	if h := a.errMatch.match(err); h != nil {
		ctx.Set("error", err)
		h(ctx)
		return
	}

	if errors.As(err, &shared.ValidationErrors{}) {
		ctx.ValidationError(err)
		return
	}

	var mfr *req.MalformedRequest
	if errors.As(err, &mfr) {
		a.renderError(ctx, mfr.Status, mfr)
		return
	}

	var httpErr HttpError
	if errors.As(err, &httpErr) {
		// The one place a standard HTTP message is rendered, and so the one
		// place it can be localised. The sentinels themselves are never
		// touched: see defaultHTTPMessage.
		message := httpErr.GetHttpMessage()
		// c.InternalServerError(err) and the other 5xx helpers carry their
		// cause in the message. In production the client gets the status's
		// standard message instead, as for a plain error, and the cause is
		// logged.
		if message.Status >= http.StatusInternalServerError && a.InProduction() {
			standard := defaultHTTPMessage[message.Status]
			if standard == "" {
				standard = http.StatusText(message.Status)
			}
			if message.Message != standard {
				r := ctx.Request()
				slog.Error("request failed", "error", err, "status", message.Status, "method", r.Method, "path", r.URL.Path)
				message.Message = standard
			}
		}
		a.renderError(ctx, message.Status, errors.New(ctx.translateHTTP(message)))
		return
	}

	// An M is an answer, not a failure: it renders as its JSON with 200,
	// wrapped (fmt.Errorf's %w, errors.Join) or not. The value errors.As
	// found is the one rendered — err itself is the wrapper when there is
	// one, and asserting it to M panicked. Deprecated, and said so once per
	// process: v0.9.0 removes M's Error method and this branch with it.
	var m M
	if errors.As(err, &m) {
		if a.mAsErrorWarned.CompareAndSwap(false, true) {
			r := ctx.Request()
			slog.Warn("a handler returned app.M as its error, which is deprecated: "+
				"return c.JSON(m) instead; app.M stops implementing error in v0.9.0",
				"method", r.Method, "path", r.URL.Path)
		}
		ctx.JSON(m)
		return
	}

	r := ctx.Request()
	slog.Error("request failed", "error", err, "method", r.Method, "path", r.URL.Path)
	if a.InProduction() {
		a.renderError(ctx, http.StatusInternalServerError, errors.New("Internal Server Error"))
		return
	}
	// Outside production an Inertia client shows a plain response in a
	// dialog, which is where a developer wants the error, so only HTML and
	// JSON get the built-in answer.
	if ctx.isInertia() {
		ctx.Error(http.StatusInternalServerError, err)
		return
	}
	a.renderError(ctx, http.StatusInternalServerError, err)
}

// serveHandler installs middleware and routes and returns the handler stack.
// Split out of Run so Handler can reach it without starting a listener.
func (a *application) serveHandler() (http.Handler, error) {
	a.Dispatch(MiddlewareRegistering)
	a.registerMiddlewares()
	a.Dispatch(MiddlewareRegistered)

	a.Dispatch(RoutesRegistering)
	if err := a.registerRoutes(); err != nil {
		return nil, err
	}
	a.Dispatch(RoutesRegistered)

	// An application without session.Provider has no session to load, and
	// that is a legitimate configuration — a pure JSON API has no cookie jar.
	// Session() resolves through Get, which panics on an unregistered
	// service, so resolving it unconditionally here would take the process
	// down at boot with "service *session.Session is not registered" rather
	// than serving the API it was configured to serve. Hence Lookup.
	// The memo outermost, so every context built from the request — by any
	// middleware, at any point in the chain — shares it.
	//
	// withApp outermost of all, so every context built from the request —
	// the session's, a middleware's, a handler's, an ORM hook's — can find
	// the application serving it, and with it that application's
	// configuration.
	if sess, ok := Lookup[*session.Session](a); ok && sess != nil {
		return withApp(a, withRequestMemo(sess.LoadAndSave(withSessionID(sess, withFlash(sess, a.router))))), nil
	}
	return withApp(a, withRequestMemo(a.router)), nil
}

// withSessionID puts the current session's id on the request context.
//
// Inside LoadAndSave, so scs has already loaded the session, and outside the
// router, so every HTTP middleware the router runs can see it. That placement
// is the whole point: this used to happen in the route dispatcher instead,
// which is inside the mux — so an HTTPMiddleware had already run and returned
// before the value existed, and anything installed with Router().Use that
// keyed on a session read nothing on every request.
//
// lemmego/inertia is what paid for it. Its flash provider keys on this value
// and gonertia restores flash data from its own middleware, which lemmego
// installs with Router().Use — so a message flashed on a redirect was stored
// under the session that set it and read back with no session at all. Writing
// worked; reading never did.
//
// A brand-new session still has no token here, because scs mints one when it
// commits. That is correct rather than a remaining hole: a visitor with no
// session has no per-session state to find.
func withSessionID(sess *session.Session, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if token := sess.Token(r.Context()); token != "" {
			r = r.WithContext(context.WithValue(r.Context(), "sessionID", token))
			slog.Debug("Current session ID: ", "sessionID", token)
		}
		next.ServeHTTP(w, r)
	})
}

// Handler boots the application and returns the handler Run would serve,
// without binding a port. See the Bootstrapper interface for the contract.
//
// It panics when the application cannot serve — boot failed, or the routing
// table has a problem (two routes with one name, say) — as Run exits on
// either.
func (a *application) Handler() http.Handler {
	h, err := a.handlerOrErr()
	if err != nil {
		panic(err)
	}
	return h
}

func (a *application) handlerOrErr() (http.Handler, error) {
	a.lifecycleMu.Lock()
	defer a.lifecycleMu.Unlock()
	if err := a.bootLocked(); err != nil {
		return nil, err
	}
	if a.handler == nil {
		h, err := a.serveHandler()
		if err != nil {
			return nil, err
		}
		a.handler = h
	}
	return a.handler, nil
}

func (a *application) Run() {
	if a.RunningInConsole() && a.hasPreBootCommand(os.Args[1:]) {
		os.Exit(a.runPreBootCommand(os.Args[1:], os.Stdout, os.Stderr))
	}

	// Quietening a command's logs is logger.Provider's job, not this one's.
	//
	// Installing a warn-level handler here for a CLI command would suppress
	// info chatter and also discard whatever the application configured,
	// making this a second owner of slog.SetDefault that wins or loses by an
	// ordering nobody controls. The provider reads RunningInConsole itself
	// and raises only the console, leaving the file at full level, so a
	// command that fails overnight still leaves a record.

	// Register providers — this also collects commands, routes, middlewares, etc.
	//
	// A configuration with problems is reported as the list it is, in plain
	// text on stderr, before any provider has opened anything: logging is
	// not configured yet, and a person reads this.
	if err := a.Boot(); err != nil {
		var problems config.Problems
		if errors.As(err, &problems) {
			fmt.Fprint(os.Stderr, problems.Report())
			os.Exit(1)
		}
		slog.Error("application boot failed", "error", err)
		os.Exit(1)
	}

	// Publish tagged assets
	publish(a.publishables)

	if a.RunningInConsole() {
		a.Dispatch(CommandsRegistering)
		err := a.registerCommands()
		a.Dispatch(CommandsRegistered)

		// Shut down either way, so a failed command still closes the
		// connections a successful one would have.
		a.shutDown()
		if err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}

	handler, err := a.handlerOrErr()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		a.shutDown()
		os.Exit(1)
	}

	appConfig := a.Config()
	host, port := appConfig.Host, appConfig.Port
	srv := &http.Server{
		Addr:              listenAddress(host, port),
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	// Start the server in a goroutine
	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			a.shutDown()
			log.Fatalf("listen: %s\n", err)
		}
	}()
	slog.Info(fmt.Sprintf("%s is running on port %d, Press Ctrl+C to close the server...", appConfig.Name, port))
	a.Dispatch(ServerStarted)
	a.HandleSignals(srv)
}

func (a *application) hasPreBootCommand(args []string) bool {
	if len(args) == 0 {
		return false
	}
	for _, factory := range a.allPreBootCommands() {
		command := factory(a)
		if command == nil {
			continue
		}
		fields := strings.Fields(command.Use)
		if len(fields) > 0 && fields[0] == args[0] {
			return true
		}
	}
	return false
}

// allPreBootCommands is the framework's pre-boot commands — config:check and
// config:paths — followed by the application's.
func (a *application) allPreBootCommands() []Command {
	return append([]Command{configCheckCommand, pathsCommand}, a.preBootCommands...)
}

// runPreBootCommand runs a command that needs no provider, and returns the
// process exit code.
//
// The configure phase runs first, so the command reads the resolved
// configuration; its problems are printed to stderr as a warning, because
// these commands — printing the paths, generating a key — are often how a
// configuration gets fixed. config:check is the exception: reporting them is
// its job, and it fails when there are any.
func (a *application) runPreBootCommand(args []string, stdout, stderr io.Writer) int {
	if err := a.configure(); err != nil && (len(args) == 0 || args[0] != configCheckUse) {
		var problems config.Problems
		if errors.As(err, &problems) {
			fmt.Fprint(stderr, problems.Warning())
		}
	}
	root := &cobra.Command{Use: "lemmego", SilenceUsage: true}
	root.SetOut(stdout)
	root.SetErr(stderr)
	for _, factory := range a.allPreBootCommands() {
		if command := factory(a); command != nil {
			root.AddCommand(command)
		}
	}
	root.SetArgs(args)
	if err := root.ExecuteContext(ContextWithApp(context.Background(), a)); err != nil {
		if !errors.Is(err, errConfigCheckFailed) {
			slog.Error("pre-boot command failed", "error", err)
		}
		return 1
	}
	return 0
}

func (a *application) HandleSignals(srv *http.Server) {
	signalChannel := make(chan os.Signal, 1)
	signal.Notify(signalChannel,
		syscall.SIGINT,
		syscall.SIGTERM,
	)

	sig := <-signalChannel
	switch sig {
	case syscall.SIGINT, syscall.SIGTERM:
		// In development, detect if this is likely from Air vs manual Ctrl+C
		// Air will send SIGTERM/SIGKILL shortly after SIGINT, so we can
		// detect this by checking if we receive another signal quickly
		isAirRestart := false
		if !a.InProduction() {
			// Set up a short-lived channel to detect follow-up signals from Air
			quickSignalCheck := make(chan os.Signal, 1)
			signal.Notify(quickSignalCheck, syscall.SIGTERM, syscall.SIGKILL)

			select {
			case <-quickSignalCheck:
				// Received SIGTERM/SIGKILL quickly after SIGINT - likely Air
				isAirRestart = true
			case <-time.After(500 * time.Millisecond):
				// No follow-up signal - likely manual Ctrl+C
				isAirRestart = false
			}
			signal.Stop(quickSignalCheck)
		}

		// Use very short timeout for Air restarts, longer for manual shutdown
		timeout := 30 * time.Second
		if !a.InProduction() {
			if isAirRestart {
				timeout = 100 * time.Millisecond // Very fast for Air
			} else {
				timeout = 2 * time.Second // Still fast for manual dev shutdown
			}
		}

		// Announced before Shutdown, not after, so a provider holding
		// long-lived connections can let them go while Shutdown is still
		// waiting for them. Its own Shutdown runs afterwards, by which point
		// those connections have already held the server for the full
		// timeout.
		a.Dispatch(ServerStopping)

		// Gracefully shutdown the server
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		if err := srv.Shutdown(ctx); err != nil {
			log.Printf("Server forced to shutdown: %v", err)
		}

		// Skip expensive DB cleanup for Air restarts in development
		if !isAirRestart {
			a.shutDown()
		}
		os.Exit(0)
	}
}

func (a *application) shutDown() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := a.Shutdown(ctx); err != nil {
		slog.Error("application shutdown failed", "error", err)
	}
}
