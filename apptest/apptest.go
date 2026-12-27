// Package apptest boots a real Lemmego application in a test and drives it
// over HTTP, without binding a port.
//
// The point is that the application under test is the application that ships.
// It boots through app.Handler, so providers run, application and HTTP
// middleware are installed, routes are mounted and the session wrapper is in
// place — the same sequence Run performs before it starts listening. A harness
// that reassembled those pieces itself would drift from production, and a test
// that passes against a drifted harness is worse than no test.
//
// A minimal test:
//
//	func TestPing(t *testing.T) {
//	    a := apptest.New(t,
//	        apptest.WithSettings(configs.New),
//	        apptest.WithRoutes(bootstrap.LoadRoutes()...),
//	    )
//	    a.Get("/api/ping").Send().AssertStatus(200).AssertJSONPath("message", "pong")
//	}
package apptest

import (
	"context"
	"errors"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"

	"lemmego.org/app"
	"lemmego.org/auth"
	"lemmego.org/config"
	"lemmego.org/fake"
	"lemmego.org/inertia"
	"lemmego.org/orm"
)

// actingAsHeader carries the subject for Request.ActingAs.
//
// It is a header rather than a configure-time option because authentication is
// a property of a request, not of an application, and one App serves many
// requests in a test. The middleware that reads it is installed only by this
// package, so it cannot exist in a production stack.
const actingAsHeader = "X-Apptest-Acting-As"

// App is a booted application, served in-process.
type App struct {
	t       *testing.T
	engine  app.AppEngine
	handler http.Handler
	jar     *cookiejar.Jar
	baseURL *url.URL

	ctx                  context.Context
	cachedInertiaVersion string
	inertiaVersionKnown  bool
	skipCSRF             bool
	strictSSR            bool
	serverOnce           sync.Once        // guards server, so Server is callable more than once
	server               *httptest.Server // non-nil once Server has been called
	scratch              *scratchDB       // non-nil when WithScratchDB created a database
	cachePrefix          string           // the namespace this App's cache entries live under
	cacheDir             string           // where a filesystem-backed cache keeps this App's entries
	assertDB             *orm.DB          // the database assertions' handle, when the contexts carry none
	faker                *fake.Faker      // this App's Faker, seeded from the test's name
	seed                 *uint64          // WithSeed's seed, when given
	actingAs             string           // ActingAs's subject, sent with every request
	clockSaved           bool             // the clock's state is recorded, to put back at the end

	cookiesMu sync.Mutex
	cookieSet []setCookie // every cookie the jar was given, as given, for ForgetCookies
}

type options struct {
	env             map[string]string
	appOpts         []app.OptFunc // WithSettings and Override, in the order given
	providers       []app.Provider
	routes          []app.RouteCallback
	middlewares     []app.Handler
	httpMiddlewares []app.HTTPMiddleware
	errMap          app.ErrMap
	serverScratch   bool
	sqlite          bool
	libsql          bool
	migrate         bool
	projectRoot     string
	chdir           bool
	sharedCache     bool
	skipCSRF        bool
	strictSSR       bool
	baseURL         string
	adminDSN        string
	seed            *uint64
}

// Option configures the application a test boots.
type Option func(*options)

// baseURL is parsed in New rather than here so a malformed one fails the test
// with the harness's own message instead of a panic from net/url.

// WithEnv overlays values on the environment for this App only, as if they
// were exported before it started: every module reads them, and the process
// environment is neither read for these keys nor written — so two Apps in one
// test binary, parallel or not, each see their own. A key mapped to "" is
// unset for this App, whatever the machine exports.
//
//	a := apptest.New(t, apptest.WithEnv(map[string]string{
//	    "APP_ENV":     "production",
//	    "MAIL_MAILER": "log",
//	}))
//
// Several calls merge, a later value winning. Process-wide settings stay
// process-wide: BCRYPT_ROUNDS, and which .env file was loaded.
func WithEnv(values map[string]string) Option {
	return func(o *options) {
		if o.env == nil {
			o.env = make(map[string]string, len(values))
		}
		for key, value := range values {
			o.env[key] = value
		}
	}
}

// WithSettings registers the application's typed settings, as main does with
// app.WithSettings(configs.New): build reads them from this App's
// environment, and the result is registered as *T.
func WithSettings[T any](build func(env *config.Env) T) Option {
	return func(o *options) { o.appOpts = append(o.appOpts, app.WithSettings(build)) }
}

// Override changes a resolved configuration for this App, after the
// environment and the provider's Configure hook:
//
//	apptest.Override(func(cfg *app.Config) { cfg.URL = "https://acme.test" })
//
// An override nothing resolves fails the test at boot, which is how a
// misspelled type or a missing provider shows up.
func Override[T any](fn func(*T)) Option {
	return func(o *options) { o.appOpts = append(o.appOpts, app.WithOverride(fn)) }
}

// WithProviders registers providers, in order. Pass bootstrap.LoadProviders()
// to test against the real stack, or a subset to isolate one concern.
func WithProviders(p ...app.Provider) Option {
	return func(o *options) { o.providers = append(o.providers, p...) }
}

// WithRoutes registers route callbacks. Pass bootstrap.LoadRoutes()...
func WithRoutes(cb ...app.RouteCallback) Option {
	return func(o *options) { o.routes = append(o.routes, cb...) }
}

// WithMiddlewares registers application middleware.
//
// Note that a test which posts a form through the real middleware stack will
// meet VerifyCSRF, exactly as a browser does. Read the token from the page
// rather than disabling the middleware: a test that bypasses CSRF cannot tell
// you whether your form works.
func WithMiddlewares(h ...app.Handler) Option {
	return func(o *options) { o.middlewares = append(o.middlewares, h...) }
}

// WithHTTPMiddlewares registers net/http-level middleware.
func WithHTTPMiddlewares(m ...app.HTTPMiddleware) Option {
	return func(o *options) { o.httpMiddlewares = append(o.httpMiddlewares, m...) }
}

// WithErrMap registers the application's error map, so a test sees the status
// codes and pages the application really returns for its own error types.
func WithErrMap(m app.ErrMap) Option { return func(o *options) { o.errMap = m } }

// WithStrictSSR makes a failed server-side render a 500 in this test, as it
// is outside production.
//
// Off by default for a test boot, and that default is the interesting part.
// A test has no Node renderer under its control: whether one answers depends
// on whether somebody happens to be running `npm run dev` on this machine,
// and in CI nothing is. Strict mode would therefore turn every page
// assertion into a 500 on one machine and a 200 on another, which is a test
// suite that reports where it ran rather than whether the code works.
//
// So a test boot is lenient and a test that wants to assert on rendering says
// so. Pair it with Response.AssertServerRendered, and be aware that it needs
// a renderer actually running.
func WithStrictSSR() Option { return func(o *options) { o.strictSSR = true } }

// WithBaseURL sets the host every request from this App is sent to.
//
// The default is http://apptest.local, which is fine until the application
// routes on the host — a multi-tenant one resolving a workspace from a
// subdomain, say — at which point every request arrives at the wrong place
// and nothing about the failure points here.
//
// One App is one host, deliberately. The cookie jar is keyed on this base, so
// two Apps on two hosts get two independent jars, which is how a browser
// behaves and how a per-subdomain session actually isolates. Reusing one App
// and overriding the host per request would share one jar across hosts and
// quietly prove the opposite of what such a test is usually written to show —
// see Request.Host, which exists for a narrower job.
func WithBaseURL(raw string) Option {
	return func(o *options) { o.baseURL = raw }
}

// New boots an application and returns it ready to receive requests.
//
// It fails the test rather than returning an error: a harness that cannot boot
// has nothing useful to say, and threading an error through every call site
// buys nothing.
func New(t *testing.T, opts ...Option) *App {
	t.Helper()

	o := &options{}
	for _, opt := range opts {
		opt(o)
	}

	base := &url.URL{Scheme: "http", Host: "apptest.local"}
	if o.baseURL != "" {
		parsed, err := url.Parse(o.baseURL)
		if err != nil {
			t.Fatalf("apptest: WithBaseURL(%q): %v", o.baseURL, err)
		}
		if parsed.Scheme == "" || parsed.Host == "" {
			t.Fatalf("apptest: WithBaseURL(%q) needs a scheme and a host, such as http://acme.example.test:8083", o.baseURL)
		}
		base = &url.URL{Scheme: parsed.Scheme, Host: parsed.Host}
	}

	a := &App{t: t, baseURL: base, skipCSRF: o.skipCSRF, seed: o.seed}

	// The application's files are found under its root, not the working
	// directory, which is one per process — see workdir.go.
	root := rootFor(t, o)
	if o.chdir && root != "" {
		t.Chdir(root)
	}

	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("apptest: cookie jar: %v", err)
	}
	a.jar = jar

	if !o.sharedCache {
		o.appOpts = append(o.appOpts, a.cacheOverride())
	}
	// A test boot is lenient about a failed server-side render unless the
	// test asks otherwise — see WithStrictSSR — and boots with APP_ENV=
	// production while the developer's Vite dev server has written
	// public/hot, which a deployed application refuses. An override on this
	// App's own *inertia.Config, so one lenient test cannot relax another,
	// and optional, so an application without Inertia has nothing to
	// consume it.
	strictSSR := o.strictSSR
	o.appOpts = append(o.appOpts, app.WithOptionalOverride(func(cfg *inertia.Config) {
		cfg.StrictSSR = strictSSR
		cfg.AllowHotFile = true
	}))

	// Mutually exclusive rather than last-one-wins: an application has one
	// configured connection, so asking for both scratch kinds is a mistake in
	// the test, and silently honouring one of them would point the config at
	// a database the author did not expect.
	if more := countTrue(o.serverScratch, o.sqlite, o.libsql); more > 1 {
		t.Fatalf("apptest: WithScratchDB, WithScratchSQLite and WithScratchLibSQL are mutually exclusive; an application has one connection")
	}
	// The scratch database is made in the configure phase, from the
	// connection the application resolves — see scratch_config.go.
	providers := o.providers
	if o.serverScratch || o.sqlite || o.libsql {
		o.appOpts = append(o.appOpts, a.scratchOverride(o))
		providers = append(append([]app.Provider(nil), providers...), scratchConfigLoader{})
	}

	// The With* methods mutate the engine and return it as a Bootstrapper, so
	// the returns are discarded and the AppEngine reference is kept — it is
	// the wider interface, and the test needs it for App() and Handler().
	// One of several applications in this process (see app.WithSharedProcess),
	// rooted at its project, ahead of the test's own options so an Override
	// of *app.Config still wins.
	appOpts := []app.OptFunc{app.WithSharedProcess()}
	if root != "" {
		appOpts = append(appOpts, rootOption(root))
	}
	appOpts = append(appOpts, o.appOpts...)
	if o.env != nil {
		appOpts = append(appOpts, app.WithEnv(o.env))
	}
	engine := app.Configure(appOpts...)
	if len(providers) > 0 {
		engine.WithProviders(providers)
	}
	if len(o.routes) > 0 {
		engine.WithRoutes(o.routes)
	}
	if len(o.httpMiddlewares) > 0 {
		engine.WithHTTPMiddlewares(o.httpMiddlewares)
	}
	// The acting-as middleware is prepended, so it establishes the subject
	// before auth.Protected (or anything else) asks who is making the request.
	engine.WithMiddlewares(append([]app.Handler{actingAsMiddleware()}, o.middlewares...))
	if o.errMap != nil {
		engine.WithErrMap(o.errMap)
	}

	a.engine = engine
	if err := engine.Boot(); err != nil {
		// A configuration with problems is reported as its list, which
		// already says what is wrong; "boot:" would only be noise.
		var problems config.Problems
		if errors.As(err, &problems) {
			t.Fatalf("apptest: %v", err)
		}
		t.Fatalf("apptest: boot: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := engine.Shutdown(ctx); err != nil {
			t.Errorf("apptest: shutdown: %v", err)
		}
	})
	a.handler = engine.Handler()

	return a
}

// actingAsMiddleware turns the acting-as header into a verified subject.
//
// It calls auth.SetSubject rather than inventing a user, so the application's
// own UserLoader runs and the handler under test receives the same concrete
// type it would in production. A stub user would make every typed-accessor
// test vacuous.
func actingAsMiddleware() app.Handler {
	return func(c app.Context) error {
		if id := c.Header(actingAsHeader); id != "" {
			auth.SetSubject(c, id)
		}
		return c.Next()
	}
}

// App returns the booted application, for a test that needs to reach into the
// container.
func (a *App) App() app.App { return a.engine }

// Services is the booted application's container, as a handler's
// c.Services() is: a.Services().Get[*orm.DB]() for a service the test needs,
// Lookup for one it may not have. It is not a.Get[T](), because a.Get is the
// GET request builder.
func (a *App) Services() app.ServiceView { return a.engine.Services() }

// Handler returns the HTTP handler under test, for a test that wants to drive
// it directly rather than through the request builder.
func (a *App) Handler() http.Handler { return a.handler }

// Get starts a GET request.
func (a *App) Get(path string) *Request { return a.request(http.MethodGet, path) }

// Post starts a POST request.
func (a *App) Post(path string) *Request { return a.request(http.MethodPost, path) }

// Put starts a PUT request.
func (a *App) Put(path string) *Request { return a.request(http.MethodPut, path) }

// Patch starts a PATCH request.
func (a *App) Patch(path string) *Request { return a.request(http.MethodPatch, path) }

// Delete starts a DELETE request.
func (a *App) Delete(path string) *Request { return a.request(http.MethodDelete, path) }

// Route returns the path of the route named name, with params filling its
// placeholders as c.RoutePath's do, so a test requests a route by name:
//
//	a.Get(a.Route("posts.show", post.ID)).Send().AssertStatus(200)
//
// An unknown name or parameters that do not fit fail the test.
func (a *App) Route(name string, params ...any) string {
	a.t.Helper()
	path, err := a.engine.Router().Path(name, params...)
	if err != nil {
		a.t.Fatalf("apptest: %v", err)
	}
	return path
}

// Ctx returns a context for the test's own database work — seeding a fixture,
// asserting against a row afterwards.
//
// It is the test's context, not a request's: a request gets its own from the
// handler. This one is cancelled when the test ends, so a query left running
// by a failed assertion does not outlive it.
//
// It carries the booted application, as a request's context does, so a model
// hook run by the test's own query finds this App's configuration through
// app.ConfigFrom and app.GetFrom, and app.FromContext finds the application.
func (a *App) Ctx() context.Context {
	if a.ctx == nil {
		ctx, cancel := context.WithCancel(app.ContextWithApp(context.Background(), a.engine))
		a.t.Cleanup(cancel)
		a.ctx = ctx
	}
	return a.ctx
}

// countTrue reports how many of its arguments are set, so the mutually
// exclusive scratch options can be checked in one place as more are added.
func countTrue(flags ...bool) int {
	n := 0
	for _, flag := range flags {
		if flag {
			n++
		}
	}
	return n
}
