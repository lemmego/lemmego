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

	"lemmego.org/session"

	"log"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"reflect"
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

// M is a convenience type for map[string]any, commonly used for JSON responses
// and error payloads. It implements the error interface for use in error handling.
type M map[string]any

// Error returns a string representation of the JSON-encoded map.
// This allows M to be used as an error type that can be serialized to JSON.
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
	// WithConfig sets the configuration map for the application
	WithConfig(c config.M) Bootstrapper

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
	// Config returns the application configuration instance
	Config() config.Configuration

	// AppConfig returns the application's typed configuration (APP_* and the
	// generated-code paths), resolved in the configure phase. It is never nil.
	AppConfig() *Config

	// Router returns the HTTP router for registering routes
	Router() Router

	// PopulateRoutes invokes the route callbacks so Router().Routes()
	// reports the routing table, without serving or binding a port. Safe to
	// call repeatedly.
	PopulateRoutes()

	// Session returns the session manager instance
	Session() *session.Session

	// FileSystem resolves storage disks. It is nil when no filesystem
	// provider is registered, which the file methods on Context handle.
	FileSystem() FileSystem

	// RunningInConsole returns true if the application is running as a CLI command
	RunningInConsole() bool

	// Bootstrapped returns true if the application has completed bootstrap phase
	Bootstrapped() bool

	// InProduction returns true if the application is running in production environment
	InProduction() bool

	// Env checks if the application is running in the specified environment
	Env(environment string) bool

	// Services returns a read view of this application's services.
	Services() ServiceView

	// GetHealthChecker returns the application's health checker.
	//
	// One per application, so a check registered by a provider at boot is
	// the same check the HTTP handler runs. See health.go.
	GetHealthChecker() *HealthChecker

	// EventEmitter provides event publishing and subscription capabilities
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
	Bootstrapper
	AppCore
}

// application is the main application implementation that manages the entire
// framework lifecycle including configuration, routing, middleware, services,
// and request handling.
type application struct {
	mu                sync.Mutex           // Mutex for thread-safe operations
	config            config.Configuration // Application configuration
	router            *httpRouter          // HTTP router for handling requests
	routeCallbacks    []RouteCallback      // Route registration callbacks
	commands          []Command            // CLI commands
	preBootCommands   []Command            // CLI commands dispatched before providers boot
	middleware        []Handler            // Application-level middleware
	httpMiddleware    []HTTPMiddleware     // HTTP-level middleware
	errMap            ErrMap               // Application-level middleware
	runningInConsole  bool                 // True if running as CLI command
	bootstrapped      atomic.Bool
	routeCallbacksRun int

	publishables    []*Publishable   // Assets and files that can be published
	providers       []Provider       // Service providers for dependency injection
	serviceRegistry *ServiceRegistry // Container for registered services
	eventRegistry   *eventRegistry   // Event system for application events

	// healthChecker is created once, lazily. See GetHealthChecker.
	healthChecker *HealthChecker
	healthOnce    sync.Once

	lifecycleMu      sync.Mutex
	bootAttempted    bool
	bootErr          error
	closed           bool
	shutdownErr      error
	startedProviders []Provider
	handler          http.Handler

	// Graceful shutdown tracking
	isShuttingDown bool // Flag to indicate shutdown is in progress

	// The configure phase: what the options asked for, and what it resolved.
	options       *Options
	configureOnce sync.Once
	configureErr  error
	appConfig     atomic.Pointer[Config]
	configs       *configStore
	env           *config.Env
}

func (a *application) On(event string, listener EventListener) {
	a.eventRegistry.On(event, listener)
}

// Dispatch delivers an event to its listeners with no context.
//
// For a caller that has one — a handler, a service, anything inside a
// request — DispatchContext is the one to use: without it a listener cannot
// tell which request caused the event, and neither can anything watching the
// emitter.
func (a *application) Dispatch(event string, payload ...any) {
	a.DispatchContext(ContextWithApp(context.Background(), a), event, payload...)
}

// DispatchContext delivers an event to its listeners.
//
// A single payload reaches a listener as itself, so a listener registered for
// one value can assert its type directly. Several payloads reach it as
// []any.
//
// Listeners run synchronously on the calling goroutine, in registration
// order. A listener's error is logged rather than returned, and a listener's
// panic is contained — so anything slow belongs on a queue rather than in a
// listener, and anything that must succeed does not belong in one at all.
func (a *application) DispatchContext(ctx context.Context, event string, payload ...any) {
	switch len(payload) {
	case 0:
		a.eventRegistry.Dispatch(ctx, event, nil)
	case 1:
		a.eventRegistry.Dispatch(ctx, event, payload[0])
	default:
		a.eventRegistry.Dispatch(ctx, event, payload)
	}
}

func (a *application) WithProviders(providers []Provider) Bootstrapper {
	a.providers = append(a.providers, providers...)
	return a
}

// Options contains configuration options for creating a new application instance.
// It allows specifying configuration, commands, routes, and providers during
// application initialization.
type Options struct {
	Config          config.M        // Configuration map
	Commands        []Command       // CLI commands to register
	PreBootCommands []Command       // CLI commands dispatched before providers boot
	Routes          []RouteCallback // Route registration callbacks
	Providers       []Provider      // Service providers to register
	ErrMap          ErrMap          // Service providers to register

	// Set by WithEnv, WithAppConfig, WithSettings and WithOverride, and read
	// by the configure phase.
	env            map[string]string
	appConfigHooks []func(*Config, *ConfigContext)
	settings       []func(*ConfigContext)
	overrides      []*override
}

// OptFunc is a function that modifies Options during application configuration.
// It enables a functional options pattern for flexible application setup.
type OptFunc func(opts *Options)

func (a *application) Router() Router {
	return a.router
}

func (a *application) Session() *session.Session {
	return Get[*session.Session](a)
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

func (a *application) Config() config.Configuration {
	return a.config
}

func (a *application) Services() ServiceView {
	return ServiceView{registry: a.serviceRegistry}
}

// WithConfig returns an OptFunc that sets the configuration map for the application.
func WithConfig(values config.M) OptFunc {
	return func(opts *Options) {
		opts.Config = values
	}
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
		config:           config.New(),
		runningInConsole: len(os.Args) > 1,
		serviceRegistry:  newServiceRegistry(),
		eventRegistry:    newEventRegistry(),
		options:          opts,
		configs:          newConfigStore(),
	}

	if opts.Config != nil {
		i.config.SetConfigMap(opts.Config)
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

	return i
}

// InProduction reports whether the process environment's APP_ENV is
// "production".
//
// It reads the process, not an application: prefer the method on App, which
// reads the application's own configuration and so sees a test's WithEnv.
func InProduction() bool {
	return os.Getenv("APP_ENV") == "production"
}

// Env reports whether the process environment's APP_ENV is environment.
// Prefer the method on App, as for InProduction.
func Env(environment string) bool {
	return os.Getenv("APP_ENV") == environment
}

// InProduction reports whether this application's APP_ENV is "production".
func (a *application) InProduction() bool {
	return a.AppConfig().InProduction()
}

// Env reports whether this application's APP_ENV is environment.
func (a *application) Env(environment string) bool {
	return a.AppConfig().Env == environment
}

func (a *application) RunningInConsole() bool {
	return a.runningInConsole
}

func (a *application) Bootstrapped() bool {
	return a.bootstrapped.Load()
}

// WithConfig sets the config map to the current config instance
func (a *application) WithConfig(c config.M) Bootstrapper {
	a.config.SetConfigMap(c)
	return a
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
	for i, provider := range a.providers {
		label := fmt.Sprintf("provider %d (%T)", i+1, provider)
		a.startedProviders = append(a.startedProviders, provider)
		if err := a.registerProvider(provider, label); err != nil {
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

func (a *application) registerRoutes() {
	a.runRouteCallbacks()

	// Register the default before routes are copied into the mux.
	if !a.router.HasRoute("GET", "/error") {
		a.router.Get("/error", func(c Context) error {
			err := c.PopSessionString("error")
			return c.SetStatus(http.StatusInternalServerError).HTML([]byte("<html><body><code>" + html.EscapeString(err) + "</code></body></html>"))
		})
	}

	for _, route := range a.router.routes {
		slog.Debug(fmt.Sprintf("Registering route: %s %s", route.Method, route.Path))
		a.router.mux.HandleFunc(route.Method+" "+route.Path, func(w http.ResponseWriter, req *http.Request) {
			notifyRouteObserver(req, route)
			makeHandlerFunc(a, route)(w, req)
		})
	}

	a.router.mux.Handle("GET /static/", staticFiles("/static/", "static"))
	a.router.mux.Handle("GET /public/", staticFiles("/public/", "public"))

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
	a.router.mux.Handle("GET /build/", staticFiles("/build/", "public/build"))

	// The icons a browser asks for at the site's root without being told:
	// /favicon.ico above all, which Brave and Safari fall back to when a page
	// names no icon. public/ answered only under /public/, so every app's
	// tab was blank in those browsers. An app's own route for one wins.
	for _, name := range rootIconFiles {
		if !a.router.HasRoute("GET", "/"+name) {
			a.router.mux.Handle("GET /"+name, staticFiles("/", "public"))
		}
	}

	// Catch-all 404 — unmatched routes render the error page
	a.router.mux.HandleFunc("/{path...}", func(w http.ResponseWriter, r *http.Request) {
		ctx := &ctx{app: a, request: r, writer: w, handlers: []Handler{func(_ Context) error { return ErrNotFound }}, index: -1}
		if err := ctx.Next(); err != nil {
			for e, h := range a.errMap {
				if reflect.TypeOf(err) == reflect.TypeOf(e) {
					ctx.Set("error", err)
					h(ctx)
					return
				}
			}
			http.NotFound(w, r)
		}
	})
}

func makeHandlerFunc(app *application, route *route) http.HandlerFunc {
	fn := func(w http.ResponseWriter, r *http.Request) {
		// Check if application is shutting down
		app.mu.Lock()
		shuttingDown := app.isShuttingDown
		app.mu.Unlock()

		if shuttingDown {
			http.Error(w, "Service Unavailable", http.StatusServiceUnavailable)
			return
		}

		slog.Debug("Handling request for route", "method", route.Method, "path", route.Path)
		if route.router == nil {
			http.Error(w, "Internal Server Error", http.StatusInternalServerError)
			return
		}

		allHandlers := append(append([]Handler{}, route.BeforeMiddleware...), route.Handlers...)
		allHandlers = append(allHandlers, route.AfterMiddleware...)

		ctx := &ctx{
			Mutex:    sync.Mutex{},
			app:      app,
			request:  r,
			writer:   w,
			handlers: allHandlers,
			index:    -1,
		}
		defer ctx.cleanupMultipartForm()

		if err := ctx.Next(); err != nil {
			for e, h := range app.errMap {
				if reflect.TypeOf(err) == reflect.TypeOf(e) {
					ctx.Set("error", err)
					h(ctx)
					return
				}
			}

			if errors.As(err, &shared.ValidationErrors{}) {
				ctx.ValidationError(err)
				return
			}

			var mfr *req.MalformedRequest
			if errors.As(err, &mfr) {
				ctx.Error(mfr.Status, mfr)
				return
			}

			var httpErr HttpError
			if errors.As(err, &httpErr) {
				// The one place a standard HTTP message is rendered, and so
				// the one place it can be localised. The sentinels themselves
				// are never touched: see defaultHTTPMessage.
				message := httpErr.GetHttpMessage()
				ctx.Error(message.Status, errors.New(ctx.translateHTTP(message)))
				return
			}

			if errors.As(err, &M{}) {
				ctx.JSON(err.(M))
				return
			}

			slog.Error("request failed", "error", err, "method", r.Method, "path", r.URL.Path)
			if app.InProduction() {
				ctx.Error(http.StatusInternalServerError, errors.New("Internal Server Error"))
				return
			}

			ctx.Error(http.StatusInternalServerError, err)
			return
		}
	}

	return fn
}

// serveHandler installs middleware and routes and returns the handler stack.
// Split out of Run so Handler can reach it without starting a listener.
func (a *application) serveHandler() http.Handler {
	a.Dispatch(MiddlewareRegistering)
	a.registerMiddlewares()
	a.Dispatch(MiddlewareRegistered)

	a.Dispatch(RoutesRegistering)
	a.registerRoutes()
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
		return withApp(a, withRequestMemo(sess.LoadAndSave(withSessionID(sess, a.router))))
	}
	return withApp(a, withRequestMemo(a.router))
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
func (a *application) Handler() http.Handler {
	a.lifecycleMu.Lock()
	defer a.lifecycleMu.Unlock()
	if err := a.bootLocked(); err != nil {
		panic(err)
	}
	if a.handler == nil {
		a.handler = a.serveHandler()
	}
	return a.handler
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

	appConfig := a.AppConfig()
	host, port := appConfig.Host, appConfig.Port
	srv := &http.Server{
		Addr:              listenAddress(host, port),
		Handler:           a.Handler(),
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
