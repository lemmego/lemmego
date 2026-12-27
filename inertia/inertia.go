package inertia

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/romsar/gonertia/v3"
	"lemmego.org/app"
	"lemmego.org/config"
)

const ViteHotPath = "./public/hot"
const InertiaRootTemplatePath = "resources/views/root.html"
const InertiaManifestPath = "./public/build/manifest.json"

// InertiaBuildPath is the URL a build's files are served at. It must be the
// base the build was made with (@lemmego/vite builds for /build/): Vite's
// runtime fetches a lazy chunk's dependencies from that base, so a page whose
// tags named another URL for the same files downloaded each chunk twice, once
// under each, and cached both.
const InertiaBuildPath = "/build/"

// ---------------------------------------------------------------------------
// Lemmego-owned types (no gonertia leak)
// ---------------------------------------------------------------------------

// ValidationErrors holds validation error messages keyed by field name.
type ValidationErrors map[string]any

// Flash contains arbitrary one-time data exposed as page.flash.
type Flash map[string]any

// FlashProvider defines the contract for persisting validation errors and flash
// data across redirects. Implementations store values keyed by session ID.
type FlashProvider interface {
	FlashErrors(ctx context.Context, errors ValidationErrors) error
	GetErrors(ctx context.Context) (ValidationErrors, error)
	Flash(ctx context.Context, flash Flash) error
	GetFlash(ctx context.Context) (Flash, error)
	ShouldClearHistory(ctx context.Context) (bool, error)
	FlashClearHistory(ctx context.Context) error
}

// ---------------------------------------------------------------------------
// Setup — the options an Inertia instance is built from
// ---------------------------------------------------------------------------

// Setup collects the Options an Inertia instance is built with before they
// are translated into gonertia options. It is not the application's
// configuration: that is Config, which the provider reads from INERTIA_*.
type Setup struct {
	Version         string
	VersionFromFile string
	VersionFS       any // io/fs.FS
	VersionFSPath   string
	SSREnabled      bool
	SSRURL          string
	// SSRPort is the standalone renderer's port on 127.0.0.1, where renders
	// go when SSRURL is empty and no Vite dev server has published itself.
	// Zero means DefaultSSRPort. See WithSSRPort.
	SSRPort       int
	SSRHTTPClient any // *http.Client
	// SSRTimeout bounds one server-side render. Zero means the per-renderer
	// defaults, which is almost always what you want: see defaultSSRTimeout
	// and viteSSRTimeout.
	SSRTimeout     time.Duration
	FlashProvider  FlashProvider
	ContainerID    string
	EncryptHistory bool
	JSONMarshaller JSONMarshaller
	Logger         Logger
	ViteEnabled    bool
	ViteCfg        *ViteConfig
	// StrictSSR overrides what a failed render does. Nil means "strict
	// outside production", which is the default and almost always right.
	StrictSSR *bool
	// SSRProbeComponent is a component CheckSSR renders to prove the
	// renderer produces documents. Empty means a shallow probe. See
	// CheckSSR.
	SSRProbeComponent string
	// Root is the directory the Vite hot file, the build manifest and the
	// version file are resolved against when their paths are relative. Empty
	// means the working directory. The provider sets it to the application's
	// app.Config.Root.
	Root string
}

// path resolves a project-relative path against Root.
func (s *Setup) path(p string) string {
	if s == nil || s.Root == "" || p == "" || filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(s.Root, p)
}

type withRoot string

func (r withRoot) Apply(c *Setup) { c.Root = string(r) }

// WithRoot resolves the hot file, the build manifest and the version file
// against dir rather than the working directory. The provider passes the
// application's app.Config.Root.
func WithRoot(dir string) Option { return withRoot(dir) }

// ---------------------------------------------------------------------------
// Option interface + concrete option types
// ---------------------------------------------------------------------------

// Option configures the Inertia instance. Users pass these to NewInertia
// (or Provider). The implementation never exposes gonertia to the caller.
type Option interface {
	Apply(*Setup)
}

type withVersion string

func (v withVersion) Apply(c *Setup) { c.Version = string(v) }

// WithVersion sets the asset version by an arbitrary string.
func WithVersion(v string) Option { return withVersion(v) }

type withVersionFromFile string

func (v withVersionFromFile) Apply(c *Setup) { c.VersionFromFile = string(v) }

// WithVersionFromFile sets the asset version from a file's checksum.
func WithVersionFromFile(path string) Option { return withVersionFromFile(path) }

type withSSREnabled struct{}

func (s withSSREnabled) Apply(c *Setup) { c.SSREnabled = true }

// WithSSR enables server-side rendering with auto-detection.
// In development mode, the Vite dev server URL is auto-detected from the
// hot file. In production, defaults to http://127.0.0.1:13714, or the port
// WithSSRPort names.
//
// INERTIA_SSR in the environment overrides this either way, so a developer
// can turn rendering off for an afternoon without editing LoadProviders. See
// Provider.Provide.
func WithSSR() Option { return withSSREnabled{} }

type withSSRDisabled struct{}

func (withSSRDisabled) Apply(c *Setup) { c.SSREnabled = false }

// WithoutSSR turns server-side rendering off.
//
// Mostly for the INERTIA_SSR override to apply, but also useful directly: it
// says "off" at the call site, where leaving WithSSR out says nothing and
// reads like an omission.
//
// Order matters — the last option wins — so this placed after WithSSR beats
// it.
func WithoutSSR() Option { return withSSRDisabled{} }

type withStrictSSR struct{ strict bool }

func (s withStrictSSR) Apply(c *Setup) { c.StrictSSR = &s.strict }

// WithStrictSSR decides what a failed server-side render does.
//
// Strict, a failed render is a 500. Not strict, it is the client-rendered
// fallback plus an error log and a counter. Left unset it is strict outside
// production — see ssr_guard.go for why that asymmetry is deliberate.
func WithStrictSSR(strict bool) Option { return withStrictSSR{strict: strict} }

type withSSRProbeComponent string

func (p withSSRProbeComponent) Apply(c *Setup) { c.SSRProbeComponent = string(p) }

// WithSSRProbeComponent names a page CheckSSR renders to probe the renderer.
//
// It turns a shallow probe — "the renderer is alive" — into a deep one: "the
// renderer produces server-rendered documents". The component must render
// with no props at all, so it is a page written for the purpose rather than a
// real one, because a real page given empty props throws and a probe that
// fails against a healthy renderer is worse than no probe.
func WithSSRProbeComponent(component string) Option {
	return withSSRProbeComponent(component)
}

type withSSR struct{ url string }

func (s withSSR) Apply(c *Setup) { c.SSREnabled = true; c.SSRURL = s.url }

// WithSSRAt enables server-side rendering at a custom URL.
func WithSSRAt(url string) Option { return withSSR{url: url} }

type withSSRURL struct{ url string }

func (s withSSRURL) Apply(c *Setup) { c.SSRURL = s.url }

// WithSSRURL says *where* the renderer is without saying whether rendering is
// on, which WithSSRAt conflates.
//
// The distinction earns its keep for the INERTIA_SSR_URL override: an address
// in the environment must not be able to switch rendering back on for
// somebody who turned it off with INERTIA_SSR=false.
//
// An address set this way is also *pinned*: it beats the Vite hot file rather
// than losing to it, which is the whole point of being able to name the
// standalone renderer while a Vite dev server is running. See EnvSSRURL.
func WithSSRURL(url string) Option { return withSSRURL{url: url} }

type withSSRPort int

func (p withSSRPort) Apply(c *Setup) { c.SSRPort = int(p) }

// WithSSRPort moves the standalone renderer from 127.0.0.1:13714 to another
// port on the same machine. It is the address renders go to when no renderer
// is named and no Vite dev server has published itself in the hot file, so
// unlike WithSSRURL it does not pin: a running dev server still wins. The
// provider passes INERTIA_SSR_PORT here. See EnvSSRPort.
func WithSSRPort(port int) Option { return withSSRPort(port) }

type withFlashProvider struct{ p FlashProvider }

func (f withFlashProvider) Apply(c *Setup) { c.FlashProvider = f.p }

// WithFlashProvider sets a custom flash data provider.
func WithFlashProvider(p FlashProvider) Option { return withFlashProvider{p: p} }

type withContainerID string

func (id withContainerID) Apply(c *Setup) { c.ContainerID = string(id) }

// WithContainerID sets the root container element id (default "app").
func WithContainerID(id string) Option { return withContainerID(id) }

type withEncryptHistory bool

func (e withEncryptHistory) Apply(c *Setup) { c.EncryptHistory = bool(e) }

// WithEncryptHistory enables global history encryption.
func WithEncryptHistory() Option { return withEncryptHistory(true) }

type withVersionFromFileFS struct {
	fs   any
	path string
}

func (v withVersionFromFileFS) Apply(c *Setup) {
	c.VersionFS = v.fs
	c.VersionFSPath = v.path
}

// WithVersionFromFileFS sets the asset version from a file checksum using an
// embedded filesystem (e.g. embed.FS).
func WithVersionFromFileFS(fs any, path string) Option {
	return withVersionFromFileFS{fs: fs, path: path}
}

type withJSONMarshaller struct{ m JSONMarshaller }

func (j withJSONMarshaller) Apply(c *Setup) { c.JSONMarshaller = j.m }

// WithJSONMarshaller sets a custom JSON marshaller for Inertia page data.
func WithJSONMarshaller(m JSONMarshaller) Option { return withJSONMarshaller{m: m} }

type withLogger struct{ l Logger }

func (lg withLogger) Apply(c *Setup) { c.Logger = lg.l }

// WithLogger sets a custom logger for the Inertia instance.
func WithLogger(l Logger) Option { return withLogger{l: l} }

type withSSRHTTPClient struct{ client *http.Client }

func (s withSSRHTTPClient) Apply(c *Setup) { c.SSRHTTPClient = s.client }

// WithSSRHTTPClient sets a custom HTTP client for SSR requests.
//
// The client's transport is wrapped, not replaced: a render still resolves the
// renderer's address per request and still waits out a Vite warm-up. A client
// carrying its own Timeout keeps it, and that Timeout then caps the
// per-renderer budget — so leave it zero unless you mean to bound every
// renderer the same way, in which case WithSSRTimeout says so more clearly.
func WithSSRHTTPClient(client *http.Client) Option { return withSSRHTTPClient{client: client} }

type withSSRTimeout struct{ d time.Duration }

func (s withSSRTimeout) Apply(c *Setup) { c.SSRTimeout = s.d }

// WithSSRTimeout bounds one server-side render, whichever renderer answers it.
//
// The default is per renderer and is the better choice: three seconds for the
// standalone server, which serves a prebuilt bundle, and a minute for the Vite
// dev endpoint, which may still be transforming one. Naming a single number
// overrides that distinction, so name one only when you have measured your
// own.
func WithSSRTimeout(d time.Duration) Option { return withSSRTimeout{d: d} }

type withVite struct{ opts []ViteOption }

func (v withVite) Apply(c *Setup) {
	c.ViteEnabled = true
	cfg := defaultViteConfig()
	for _, opt := range v.opts {
		opt(&cfg)
	}
	c.ViteCfg = &cfg
}

// WithVite enables the full Vite integration with asset preloading, template
// helpers (viteAssets, viteRefresh, viteReactRefresh), and optional CSP support.
// When not used, a basic Vite setup (hot file + manifest resolution) is applied.
func WithVite(opts ...ViteOption) Option { return withVite{opts: opts} }

// ---------------------------------------------------------------------------
// Provider — registers inertia into the app service container
// ---------------------------------------------------------------------------

// Provider implements app.Provider and bootstraps the Inertia instance.
type Provider struct {
	// Configure changes the configuration after it is read from INERTIA_*
	// and before it is validated:
	//
	//	&inertia.Provider{Configure: func(cfg *inertia.Config, c *app.ConfigContext) {
	//	    cfg.RootTemplate = "web/root.html"
	//	}}
	//
	// The result is published as *inertia.Config. Server-side rendering, the
	// renderer's address and port, strictness and DevTools are decided
	// there, after Options: a WithSSR, WithoutSSR, WithSSRURL, WithSSRPort or
	// WithStrictSSR in Options is overridden by it.
	Configure func(cfg *Config, c *app.ConfigContext)

	// DevTools configures the Inertia DevTools recorder, which Config.DevTools
	// turns on. See DevToolsOptions.
	DevTools DevToolsOptions
	// Options applied during initialization, for what only code can say.
	Options []Option
}

// LoadConfig resolves the application's *inertia.Config in the configure
// phase, with the defaults for its APP_ENV.
func (p *Provider) LoadConfig(c *app.ConfigContext) {
	appEnv := c.App().Env
	cfg := app.ResolveConfig(c, "inertia", func(env *config.Env) Config { return configFromEnv(env, appEnv) }, p.Configure)
	cfg.RootTemplate = c.App().Path(cfg.RootTemplate)
}

func (p *Provider) Provide(a *app.ProviderContext) error {
	cfg, err := app.RequireConfig[Config](a, "inertia")
	if err != nil {
		return err
	}

	// Before anything reads the hot file. A production process that finds one
	// points both its assets and its renderer at a dev server that is not
	// running, and says nothing about it. AllowHotFile is a test App's: see
	// Config.AllowHotFile.
	appCfg := a.Config()
	if err := guardHotFile(a.InProduction() && !cfg.AllowHotFile, appCfg.Path(ViteHotPath)); err != nil {
		return err
	}

	opts := make([]Option, 0, len(p.Options)+5)
	opts = append(opts,
		WithRoot(appCfg.Root),
		WithVersionFromFile(InertiaManifestPath),
		WithFlashProvider(defaultFlashProvider(a)),
	)
	opts = append(opts, p.Options...)

	// After Options, so the configuration — INERTIA_SSR_URL,
	// INERTIA_SSR_PORT, INERTIA_SSR, a Configure hook — beats whatever
	// Options said. Turning rendering off for
	// an afternoon should not mean editing Go and remembering to put it back.
	// The address first, so turning rendering off still wins over it: naming
	// a renderer is not the same as asking for one.
	if cfg.SSRURL != "" {
		opts = append(opts, WithSSRURL(cfg.SSRURL))
		slog.Info("inertia: renders are pinned to the configured renderer", "INERTIA_SSR_URL", cfg.SSRURL)
	}
	// The port is where renders go when nothing above names a renderer and
	// no Vite dev server has published itself: a named address wins, so with
	// INERTIA_SSR_URL set it is never consulted.
	opts = append(opts, WithSSRPort(cfg.SSRPort))
	if cfg.SSR {
		opts = append(opts, WithSSR())
	} else {
		opts = append(opts, WithoutSSR())
	}

	inertia, err := NewInertiaWithError(a, cfg.RootTemplate, opts...)
	if err != nil {
		return err
	}

	inertia.SetStrictSSR(cfg.StrictSSR)
	if cfg.SSR && !cfg.StrictSSR {
		slog.Info("inertia: a failed server-side render will serve a client-rendered page rather than an error",
			"strict", false)
	}

	if err := a.Register(inertia); err != nil {
		return err
	}
	// Before the Inertia middleware, so the recorder sees the response it
	// produces and times the whole request.
	if cfg.DevTools {
		newDevTools(p.DevTools, a.Config().Env).install(a)
	}
	a.Router().Use(inertia.Middleware)
	return nil
}

// ---------------------------------------------------------------------------
// Flash — in-memory flash provider
// ---------------------------------------------------------------------------

// Flash implements FlashProvider using in-memory maps keyed by session ID.
// flashStore is the default in-memory FlashProvider, installed by
// Provider.Provide for every Inertia application.
//
// The mutex is not optional. One store is shared by every request in the
// process, and three bare maps written from concurrent handlers is a
// concurrent map write — a fatal runtime error that no recoverer can catch,
// so it takes the process down rather than the request.
//
// Being in-memory, it is also per-process: flash data set by one instance is
// invisible to another, so a multi-instance deployment behind a load balancer
// wants a session-backed provider via WithFlashProvider instead.
type flashStore struct {
	mu           sync.Mutex
	errors       map[string]ValidationErrors
	flash        map[string]Flash
	clearHistory map[string]bool
}

// NewFlash creates a new in-memory flash provider.
func NewFlash() FlashProvider {
	return &flashStore{
		errors:       make(map[string]ValidationErrors),
		flash:        make(map[string]Flash),
		clearHistory: make(map[string]bool),
	}
}

func (p *flashStore) FlashErrors(ctx context.Context, errors ValidationErrors) error {
	if sessionID, ok := ctx.Value("sessionID").(string); ok {
		p.mu.Lock()
		defer p.mu.Unlock()
		p.errors[sessionID] = errors
	}
	return nil
}

func (p *flashStore) GetErrors(ctx context.Context) (ValidationErrors, error) {
	var result ValidationErrors
	if sessionID, ok := ctx.Value("sessionID").(string); ok {
		p.mu.Lock()
		defer p.mu.Unlock()
		result = p.errors[sessionID]
		p.errors[sessionID] = nil
	}
	return result, nil
}

func (p *flashStore) ShouldClearHistory(ctx context.Context) (bool, error) {
	if sessionID, ok := ctx.Value("sessionID").(string); ok {
		p.mu.Lock()
		defer p.mu.Unlock()
		clearHistory := p.clearHistory[sessionID]
		delete(p.clearHistory, sessionID)
		return clearHistory, nil
	}
	return false, nil
}

func (p *flashStore) FlashClearHistory(ctx context.Context) error {
	if sessionID, ok := ctx.Value("sessionID").(string); ok {
		p.mu.Lock()
		defer p.mu.Unlock()
		p.clearHistory[sessionID] = true
	}
	return nil
}

func (p *flashStore) Flash(ctx context.Context, flash Flash) error {
	if sessionID, ok := ctx.Value("sessionID").(string); ok {
		p.mu.Lock()
		defer p.mu.Unlock()
		p.flash[sessionID] = flash
	}
	return nil
}

func (p *flashStore) GetFlash(ctx context.Context) (Flash, error) {
	if sessionID, ok := ctx.Value("sessionID").(string); ok {
		p.mu.Lock()
		defer p.mu.Unlock()
		flash := p.flash[sessionID]
		delete(p.flash, sessionID)
		return flash, nil
	}
	// No session means no flash data, which is the ordinary case for an
	// anonymous visitor — a fact, not a failure. This was the only one of the
	// six FlashProvider methods to report it as an error, and gonertia logs
	// whatever it gets back, so it produced a warning on every anonymous
	// request as soon as a real logger was attached.
	return Flash{}, nil
}

// ---------------------------------------------------------------------------
// gonertia bridge — adapts our FlashProvider to gonertia.FlashProvider
// ---------------------------------------------------------------------------

type gonertiaFlashBridge struct {
	provider FlashProvider
}

func (b *gonertiaFlashBridge) FlashErrors(ctx context.Context, errs gonertia.ValidationErrors) error {
	return b.provider.FlashErrors(ctx, ValidationErrors(errs))
}

func (b *gonertiaFlashBridge) GetErrors(ctx context.Context) (gonertia.ValidationErrors, error) {
	errs, err := b.provider.GetErrors(ctx)
	return gonertia.ValidationErrors(errs), err
}

func (b *gonertiaFlashBridge) Flash(ctx context.Context, f gonertia.Flash) error {
	return b.provider.Flash(ctx, Flash(f))
}

func (b *gonertiaFlashBridge) GetFlash(ctx context.Context) (gonertia.Flash, error) {
	f, err := b.provider.GetFlash(ctx)
	return gonertia.Flash(f), err
}

func (b *gonertiaFlashBridge) ShouldClearHistory(ctx context.Context) (bool, error) {
	return b.provider.ShouldClearHistory(ctx)
}

func (b *gonertiaFlashBridge) FlashClearHistory(ctx context.Context) error {
	return b.provider.FlashClearHistory(ctx)
}

// ---------------------------------------------------------------------------
// gonertia bridge — JSON marshaller
// ---------------------------------------------------------------------------

// JSONMarshaller defines the interface for custom JSON serialization used
// internally by the Inertia page rendering pipeline.
type JSONMarshaller interface {
	Decode(r io.Reader, v any) error
	Marshal(v any) ([]byte, error)
}

type gonertiaJSONMarshallerBridge struct {
	m JSONMarshaller
}

func (b *gonertiaJSONMarshallerBridge) Decode(r io.Reader, v any) error {
	return b.m.Decode(r, v)
}

// Marshal writes v, and when v is the page puts its prop lists in order first.
// See sortPageLists.
func (b *gonertiaJSONMarshallerBridge) Marshal(v any) ([]byte, error) {
	sortPageLists(v)
	return b.m.Marshal(v)
}

// stdJSON is encoding/json, the marshaller when none is configured.
type stdJSON struct{}

func (stdJSON) Decode(r io.Reader, v any) error { return json.NewDecoder(r).Decode(v) }
func (stdJSON) Marshal(v any) ([]byte, error)   { return json.Marshal(v) }

// ---------------------------------------------------------------------------
// gonertia bridge — Logger
// ---------------------------------------------------------------------------

// Logger defines the interface for logging within the Inertia package.
type Logger interface {
	Printf(format string, v ...any)
	Println(v ...any)
}

type gonertiaLoggerBridge struct {
	l Logger
}

func (b *gonertiaLoggerBridge) Printf(format string, v ...any) {
	b.l.Printf(format, v...)
}

func (b *gonertiaLoggerBridge) Println(v ...any) {
	b.l.Println(v...)
}

// ---------------------------------------------------------------------------
// HTTP helpers
// ---------------------------------------------------------------------------

// IsInertiaRequest returns true if the request was made by the Inertia client.
func IsInertiaRequest(r *http.Request) bool {
	return gonertia.IsInertiaRequest(r)
}

// ---------------------------------------------------------------------------
// Inertia — the framework-facing wrapper
// ---------------------------------------------------------------------------

// Inertia wraps gonertia.Inertia so that the rest of the framework never
// imports gonertia directly.
type Inertia struct {
	inner *gonertia.Inertia
	// cfg is kept so CheckSSR can reach the render URL and HTTP client. The
	// alternative is re-resolving them, which would report on a different
	// endpoint from the one actually in use.
	cfg *Setup

	// lenient is whether a failed server-side render serves the fallback
	// rather than failing. Per instance, because it is decided from the
	// application's environment, and two applications in one process — two
	// tests — may be in different ones. See StrictSSR.
	lenient atomic.Bool
}

// InertiaResponse implements the Renderer interface so it can be passed to
// app.Context.Render().
type InertiaResponse struct {
	*Inertia
	filePath string
	gProps   gonertia.Props
	ctx      app.Context
}

// ---------------------------------------------------------------------------
// Constructor — the translation layer
// ---------------------------------------------------------------------------

// NewInertia creates a new Inertia instance. It is retained for compatibility
// with the original API. New code should use NewInertiaWithError so setup
// failures can be handled explicitly. It returns nil when initialization
// fails; it never terminates the process.
func NewInertia(a app.App, rootTemplatePath string, opts ...Option) *Inertia {
	inertia, _ := NewInertiaWithError(a, rootTemplatePath, opts...)
	return inertia
}

// NewInertiaWithError creates a new Inertia instance and returns any setup
// error. User-supplied Options are collected into a Setup, then translated
// into gonertia options. It is not the application configuration: that is Config, read
// from INERTIA_* by the provider.
func NewInertiaWithError(a app.App, rootTemplatePath string, opts ...Option) (*Inertia, error) {
	cfg := &Setup{
		ContainerID: "app",
	}
	for _, opt := range opts {
		opt.Apply(cfg)
	}

	// Translate Setup → gonertia.Option
	var gOpts []gonertia.Option

	// Whether the address was *chosen* rather than discovered, captured
	// before the fallback below fills it in. A chosen address is pinned: the
	// transport stops consulting the hot file, so naming the standalone
	// renderer works while a Vite dev server is running and advertising
	// itself. Without this the hot file won every render and the choice was
	// silently ignored.
	pinnedSSRURL := cfg.SSRURL != ""

	hotFile := cfg.path(ViteHotPath)
	standalone := standaloneURL(cfg.SSRPort)
	if cfg.SSREnabled && cfg.SSRURL == "" {
		cfg.SSRURL = detectSSRURL(hotFile, standalone)
	}

	if cfg.Version != "" {
		gOpts = append(gOpts, gonertia.WithVersion(cfg.Version))
	}
	if cfg.VersionFromFile != "" {
		gOpts = append(gOpts, gonertia.WithVersionFromFile(cfg.path(cfg.VersionFromFile)))
	}
	if cfg.VersionFS != nil && cfg.VersionFSPath != "" {
		rootFS := cfg.VersionFS.(fs.FS)
		gOpts = append(gOpts, gonertia.WithVersionFromFileFS(rootFS, cfg.VersionFSPath))
	}
	if cfg.SSRURL != "" {
		gOpts = append(gOpts, gonertia.WithSSR(cfg.SSRURL))
	}
	if cfg.SSRHTTPClient != nil {
		// A caller-supplied client is wrapped rather than used as given,
		// because the transport is where two things the renderer cannot work
		// without live: per-render address resolution and waiting out a Vite
		// warm-up. Taking the client verbatim silently dropped both, which
		// made "raise the SSR timeout" — the obvious thing to reach for —
		// reintroduce the boot-time address bug described in ssr_resolve.go.
		//
		// The copy is so the caller's own client is not mutated; it may be
		// shared with something else.
		gOpts = append(gOpts, gonertia.WithSSRHTTPClient(
			ssrClient(cfg.SSRHTTPClient.(*http.Client), cfg.SSRTimeout, pinnedSSRURL, hotFile, standalone),
		))
	} else if cfg.SSRURL != "" {
		// gonertia defaults to a bare &http.Client{}, which has no timeout.
		// A dead SSR process fails fast and falls back; a *hung* one — a
		// render stuck in a loop, a Node process paused by the OS — would
		// hold the request, its goroutine and its connection indefinitely,
		// and enough of those is the whole site. A render slower than the
		// budget should degrade to client rendering, not queue.
		//
		// The bound is the transport's rather than this client's, because the
		// two renderers want budgets an order of magnitude apart and only the
		// transport knows which one a given render is about to reach. A
		// Timeout here would have to be the larger of the two and so could
		// not bound the smaller.
		//
		// The transport also re-resolves the renderer address per render
		// rather than trusting the one detected at boot. See ssr_resolve.go:
		// with a single boot-time lookup, a fresh project answered 500 on
		// every page under `lemmego dev`, because air starts before vite has
		// published ./public/hot and the address was then fixed for the
		// process.
		gOpts = append(gOpts, gonertia.WithSSRHTTPClient(ssrClient(nil, cfg.SSRTimeout, pinnedSSRURL, hotFile, standalone)))
	}
	if cfg.ContainerID != "" && cfg.ContainerID != "app" {
		gOpts = append(gOpts, gonertia.WithContainerID(cfg.ContainerID))
	}
	if cfg.EncryptHistory {
		gOpts = append(gOpts, gonertia.WithEncryptHistory(true))
	}
	// Always through the bridge, which puts the page's prop lists in order
	// before any marshaller sees them.
	marshaller := cfg.JSONMarshaller
	if marshaller == nil {
		marshaller = stdJSON{}
	}
	gOpts = append(gOpts, gonertia.WithJSONMarshaller(&gonertiaJSONMarshallerBridge{m: marshaller}))
	// A logger, always. gonertia defaults to log.New(io.Discard, …), and the
	// only diagnostic it emits for a failed server-side render is a single
	// Printf. With that discarded, an SSR process that is down or broken is
	// undetectable at the HTTP layer: gonertia falls back to the
	// client-rendered container, so the page still answers 200 and still
	// looks right to a person, while a crawler receives an empty
	// <div id="app"> and nothing anywhere says so.
	if cfg.Logger != nil {
		gOpts = append(gOpts, gonertia.WithLogger(
			&gonertiaLoggerBridge{l: cfg.Logger},
		))
	} else {
		gOpts = append(gOpts, gonertia.WithLogger(&slogLogger{}))
	}
	if cfg.FlashProvider != nil {
		gOpts = append(gOpts, gonertia.WithFlashProvider(
			&gonertiaFlashBridge{provider: cfg.FlashProvider},
		))
	}

	gi, err := gonertia.NewFromFile(rootTemplatePath, gOpts...)
	if err != nil {
		return nil, fmt.Errorf("initialize inertia root template: %w", err)
	}

	// Vite integration
	if cfg.ViteEnabled {
		if err := setupVite(gi, cfg.ViteCfg, cfg.path); err != nil {
			return nil, err
		}
	} else {
		setupLegacyVite(gi, cfg.path)
	}

	var env string
	if a != nil {
		if appCfg := a.Config(); appCfg != nil {
			env = appCfg.Env
		}
	}
	gi.ShareTemplateData("env", env)

	return &Inertia{inner: gi, cfg: cfg}, nil
}

// ---------------------------------------------------------------------------
// Vite setup
// ---------------------------------------------------------------------------

func setupVite(gi *gonertia.Inertia, vc *ViteConfig, at func(string) string) error {
	if vc == nil {
		return errors.New("vite setup: nil configuration")
	}
	// The files are the project's, so a relative path is the application
	// root's rather than the working directory's.
	resolved := *vc
	resolved.HotFile = at(vc.HotFile)
	resolved.BuildManifest = at(vc.BuildManifest)
	resolved.FallbackManifest = at(vc.FallbackManifest)
	cfg := &resolved

	// Available on the configured path too, so a template written against it
	// works however Vite was set up.
	hot, manifest, build := cfg.HotFile, cfg.BuildManifest, cfg.BuildDir
	if hot == "" {
		hot = at(ViteHotPath)
	}
	if manifest == "" {
		manifest = at(InertiaManifestPath)
	}
	if build == "" {
		build = InertiaBuildPath
	}
	gi.ShareTemplateFunc("viteTags", viteTags(hot, manifest, build))
	gi.ShareTemplateFunc("vitePreload", vitePreload(hot, manifest, build))

	viteOpts := viteConfigToGonertiaOpts(cfg)
	if cfg.EmbedFS != nil {
		embedFS, ok := cfg.EmbedFS.(fs.FS)
		if !ok {
			return errors.New("vite setup from embed.FS: configured value does not implement fs.FS")
		}
		_, err := gonertia.NewViteFromFS(gi, embedFS, viteOpts...)
		if err != nil {
			return fmt.Errorf("vite setup from embed.FS: %w", err)
		}
	} else {
		_, err := gonertia.NewVite(gi, viteOpts...)
		if err != nil {
			return fmt.Errorf("vite setup: %w", err)
		}
	}
	// After gonertia's own viteReactRefresh, to replace it: gonertia decides
	// once, at boot, whether a dev server is running, so a process started
	// before Vite wrote its hot file served no preamble until restarted.
	// This one reads the hot file on every render.
	gi.ShareTemplateFunc("viteReactRefresh", viteReactRefresh(hot))
	return nil
}

func setupLegacyVite(gi *gonertia.Inertia, at func(string) string) {
	hot, manifest := at(ViteHotPath), at(InertiaManifestPath)
	// viteTags emits the whole tag for an entry rather than just its URL, so a
	// template does not have to know that a stylesheet is loaded differently
	// in development than from a build.
	gi.ShareTemplateFunc("viteTags", viteTags(hot, manifest, InertiaBuildPath))
	gi.ShareTemplateFunc("vitePreload", vitePreload(hot, manifest, InertiaBuildPath))
	gi.ShareTemplateFunc("viteReactRefresh", viteReactRefresh(hot))

	_, err := os.Stat(hot)
	if err == nil {
		gi.ShareTemplateFunc("vite", func(entry string) (string, error) {
			url := readViteHotURL(hot)
			if url == "" {
				url = probeVitePort(5173)
			}
			if entry != "" && !strings.HasPrefix(entry, "/") {
				entry = "/" + entry
			}
			return url + entry, nil
		})
	} else {
		gi.ShareTemplateFunc("vite", Vite(manifest, InertiaBuildPath))
	}
}

func viteConfigToGonertiaOpts(vc *ViteConfig) []gonertia.ViteOption {
	var opts []gonertia.ViteOption
	if vc.HotFile != "" {
		opts = append(opts, gonertia.WithHotFile(vc.HotFile))
	}
	if vc.BuildManifest != "" {
		opts = append(opts, gonertia.WithBuildManifest(vc.BuildManifest))
	}
	if vc.FallbackManifest != "" {
		opts = append(opts, gonertia.WithFallbackManifest(vc.FallbackManifest))
	}
	if vc.BuildDir != "" {
		opts = append(opts, gonertia.WithBuildDir(vc.BuildDir))
	}
	if vc.HotReloadPort != "" {
		opts = append(opts, gonertia.WithHotReloadPort(vc.HotReloadPort))
	}
	if len(vc.EntryPoints) > 0 {
		opts = append(opts, gonertia.WithEntryPoints(vc.EntryPoints...))
	}
	if vc.IntegrityEnabled {
		opts = append(opts, gonertia.WithIntegrity())
	}
	switch vc.PreloadStrategy {
	case PreloadNone:
		opts = append(opts, gonertia.WithoutPreloading())
	case PreloadAggressive:
		opts = append(opts, gonertia.WithAggressivePreload())
	case PreloadWaterfall:
		opts = append(opts, gonertia.WithWaterfallPreload(vc.PreloadConcurrent))
	}
	return opts
}

// ---------------------------------------------------------------------------
// Legacy Vite helpers (used when WithVite is not provided)
// ---------------------------------------------------------------------------

// readViteHotURL reads the Vite dev server URL from the hot file.
// Returns empty string if the file doesn't exist or can't be read.
func readViteHotURL(hotPath string) string {
	content, err := os.ReadFile(hotPath)
	if err != nil {
		return ""
	}
	url := strings.TrimSpace(string(content))
	if strings.HasPrefix(url, "http://") || strings.HasPrefix(url, "https://") {
		// Strip protocol prefix to get "//host:port"
		url = url[strings.Index(url, ":")+1:]
		return url
	}
	return ""
}

// detectSSRURL auto-detects the appropriate SSR URL for the current environment.
// In development (when Vite hot file exists), it returns the Vite dev server URL
// with the Inertia SSR path. Otherwise it returns standalone, the standalone
// renderer's address, or the default one when that is empty.
func detectSSRURL(hotFile, standalone string) string {
	hotContent, err := os.ReadFile(hotFile)
	if err == nil {
		viteURL := strings.TrimSpace(string(hotContent))
		if strings.HasPrefix(viteURL, "http://") || strings.HasPrefix(viteURL, "https://") {
			return viteURL + "/__inertia_ssr"
		}
	}
	if standalone != "" {
		return standalone
	}
	return standaloneSSRURL
}

// probeVitePort probes TCP ports starting from startPort to find a listening
// Vite dev server. Tries up to 100 ports. Returns the first port that responds,
// or falls back to the startPort if none found.
func probeVitePort(startPort int) string {
	for port := startPort; port < startPort+100; port++ {
		addr := fmt.Sprintf("localhost:%d", port)
		conn, err := net.DialTimeout("tcp", addr, 100*time.Millisecond)
		if err == nil {
			conn.Close()
			return fmt.Sprintf("//localhost:%d", port)
		}
	}
	return fmt.Sprintf("//localhost:%d", startPort)
}

// ---------------------------------------------------------------------------
// Handler-level API
// ---------------------------------------------------------------------------

// Respond renders an Inertia page response. Validation errors from the
// session are automatically merged into props.
//
// props is a map with string keys, or a struct — or a pointer to one — whose
// json tags name the page's top-level props, the same keys json.Marshal
// would write for it. A struct field holding Optional, Defer, Always, Once,
// Merge or Scroll, or a func, behaves exactly as the same value under that
// key in a map. nil is a page with no props of its own.
//
// The page's JSON answers an Inertia visit, a request sending X-Inertia, as
// the protocol says, and any other request is answered the HTML page — one
// whose Accept prefers JSON included, rendered with the same root template
// data. app.Context.WantsJSON decides the framework's own answers, an error
// or a failed validation, and not this one.
func Respond(c app.Context, filePath string, props any) error {
	return Get(c.App()).Respond(c, filePath, props)
}

// Respond renders an Inertia page response for the given context. props is
// what the package-level Respond takes.
func (i *Inertia) Respond(c app.Context, filePath string, props any) error {
	gProps, err := pageProps(props)
	if err != nil {
		return err
	}
	if err, _ := c.Request().Context().Value(setPropsErrorKey{}).(error); err != nil {
		return err
	}
	if errs := c.PopSession("errors"); errs != nil {
		gProps["errors"] = errs
	}
	// The application's flash — what the previous request flashed, and what
	// this one added with c.FlashNow — is the page's flash.
	if flash := app.Flashes(c.Request().Context()); len(flash) > 0 {
		c.SetRequest(c.Request().WithContext(AddFlash(c.Request().Context(), flash)))
	}
	ir := &InertiaResponse{Inertia: i, ctx: c, filePath: filePath, gProps: gProps}
	return c.Render(ir)
}

// Redirect answers with a redirect to url: 303 See Other after a PUT, PATCH
// or DELETE, which an Inertia client must follow with a GET, and 302
// otherwise. Flash data set on the request context (SetFlashValue) is kept
// for the request the redirect lands on, as c.Flash's is.
func (i *Inertia) Redirect(c app.Context, url string) error {
	if url == "" {
		return errEmptyRedirect
	}
	if c.Request().Method == "PUT" || c.Request().Method == "PATCH" || c.Request().Method == "DELETE" {
		i.inner.Redirect(c.ResponseWriter(), c.Request(), url, http.StatusSeeOther)
	} else {
		i.inner.Redirect(c.ResponseWriter(), c.Request(), url)
	}
	return nil
}

// Back redirects to the page the request came from, its Referer, or to the
// home page when it has none.
func (i *Inertia) Back(c app.Context) error {
	status := http.StatusFound
	if c.Request().Method == "PUT" || c.Request().Method == "PATCH" || c.Request().Method == "DELETE" {
		status = http.StatusSeeOther
	}
	// gonertia goes back to the Referer alone, and with none it redirects to
	// "", which net/http resolves against the current path: /a/b/edit is sent
	// to /a/b/, an address nothing serves. A request carries no Referer when
	// it was typed, bookmarked or opened in a new tab, or when the browser's
	// policy withholds it, so the home page is where it goes back to, the
	// usual back() behaviour.
	if c.Request().Referer() == "" {
		i.inner.Redirect(c.ResponseWriter(), c.Request(), "/", status)
		return nil
	}
	i.inner.Back(c.ResponseWriter(), c.Request(), status)
	return nil
}

// Location sends the browser to url with a full page load — another site, or
// a page outside the Inertia app. An Inertia request gets 409 with an
// X-Inertia-Location header, which its client follows; any other request a
// plain redirect.
func (i *Inertia) Location(c app.Context, url string, status ...int) error {
	if url == "" {
		return errEmptyRedirect
	}
	i.inner.Location(c.ResponseWriter(), c.Request(), url, status...)
	return nil
}

var (
	errEmptyRedirect = errors.New("inertia: redirect to an empty URL")

	// ErrNotRegistered is returned by the package-level redirects when the
	// application has no Inertia provider.
	ErrNotRegistered = errors.New("inertia: the Inertia provider is not registered; add &inertia.Provider{} to the providers")
)

// Package-level convenience functions. Each returns an error, so a handler
// ends with it:
//
//	c.Flash("success", "Post saved")
//	return inertia.Redirect(c, "/posts")

func lookup(c app.Context) (*Inertia, error) {
	i, ok := app.Lookup[*Inertia](c.App())
	if !ok || i == nil {
		return nil, ErrNotRegistered
	}
	return i, nil
}

// Redirect redirects to url through the registered Inertia instance.
func Redirect(c app.Context, url string) error {
	i, err := lookup(c)
	if err != nil {
		return err
	}
	return i.Redirect(c, url)
}

// RedirectRoute redirects to the named route, built with params as c.URL
// builds it:
//
//	return inertia.RedirectRoute(c, "posts.show", post.ID)
func RedirectRoute(c app.Context, name string, params ...any) error {
	target, err := c.RoutePath(name, params...)
	if err != nil {
		return err
	}
	return Redirect(c, target)
}

// Back redirects to the previous page through the registered Inertia
// instance.
func Back(c app.Context) error {
	i, err := lookup(c)
	if err != nil {
		return err
	}
	return i.Back(c)
}

// Location sends the browser to url with a full page load through the
// registered Inertia instance.
func Location(c app.Context, url string, status ...int) error {
	i, err := lookup(c)
	if err != nil {
		return err
	}
	return i.Location(c, url, status...)
}

// ---------------------------------------------------------------------------
// Context helpers — set/get Inertia data on request contexts
// ---------------------------------------------------------------------------

// --- Validation errors -----------------------------------------------------

// SetValidationErrors stores validation errors on the context for the next
// Inertia request. Typically called before a Redirect.
func SetValidationErrors(ctx context.Context, errors ValidationErrors) context.Context {
	return gonertia.SetValidationErrors(ctx, gonertia.ValidationErrors(errors))
}

// GetValidationErrors retrieves validation errors from the context.
func GetValidationErrors(ctx context.Context) ValidationErrors {
	return ValidationErrors(gonertia.ValidationErrorsFromContext(ctx))
}

// AddValidationErrors appends validation errors to the context.
func AddValidationErrors(ctx context.Context, errors ValidationErrors) context.Context {
	return gonertia.AddValidationErrors(ctx, gonertia.ValidationErrors(errors))
}

// SetValidationError stores a single validation error message on the context.
func SetValidationError(ctx context.Context, key string, msg string) context.Context {
	return gonertia.SetValidationError(ctx, key, msg)
}

// --- Flash data ------------------------------------------------------------

// SetFlash stores flash data on the context for the next Inertia request.
func SetFlash(ctx context.Context, flash Flash) context.Context {
	return gonertia.SetFlash(ctx, gonertia.Flash(flash))
}

// GetFlash retrieves flash data from the context.
func GetFlash(ctx context.Context) Flash {
	return Flash(gonertia.FlashFromContext(ctx))
}

// AddFlash appends flash data to the context.
func AddFlash(ctx context.Context, flash Flash) context.Context {
	return gonertia.AddFlash(ctx, gonertia.Flash(flash))
}

// SetFlashValue stores a single flash value on the context.
func SetFlashValue(ctx context.Context, key string, val any) context.Context {
	return gonertia.SetFlashValue(ctx, key, val)
}

// --- History encryption / clear --------------------------------------------

// SetEncryptHistory enables or disables history encryption for the next request.
func SetEncryptHistory(ctx context.Context, encrypt ...bool) context.Context {
	return gonertia.SetEncryptHistory(ctx, encrypt...)
}

// ClearHistory marks that history should be cleared on the next request.
func ClearHistory(ctx context.Context) context.Context {
	return gonertia.ClearHistory(ctx)
}

// --- Props (via context, for middleware) ------------------------------------

// SetProps stores props on the context. Props set this way are merged into
// every page rendered during the request, under the page's own, and a value
// wrapped in Optional, Defer, Always, Once, Merge or Scroll behaves as it does
// among them.
//
// props takes what Respond takes: a map with string keys, or a struct — or a
// pointer to one — whose json tags name the props. SetProps cannot return an
// error, so props it cannot read make the page rendered with this context
// fail with the error Respond would have returned.
func SetProps(ctx context.Context, props any) context.Context {
	var m map[string]any
	switch p := props.(type) {
	case map[string]any:
		m = p
	case app.M:
		m = p
	default:
		var err error
		if m, err = propsMap(props, keepProp); err != nil {
			return context.WithValue(ctx, setPropsErrorKey{}, fmt.Errorf("%w (passed to SetProps)", err))
		}
	}
	if ctx.Value(setPropsErrorKey{}) != nil {
		// Props that could be read replace the ones that could not.
		ctx = context.WithValue(ctx, setPropsErrorKey{}, nil)
	}
	return gonertia.SetProps(ctx, gonertia.Props(m))
}

// setPropsErrorKey holds the error from props SetProps could not read, for the
// render to return.
type setPropsErrorKey struct{}

// SetProp stores a single prop value on the context.
func SetProp(ctx context.Context, key string, val any) context.Context {
	return gonertia.SetProp(ctx, key, val)
}

// GetProps retrieves props from the context.
func GetProps(ctx context.Context) map[string]any {
	return map[string]any(gonertia.PropsFromContext(ctx))
}

// --- Template data (via context, for middleware) ----------------------------

// SetTemplateData stores template data on the context. Values set this way
// are available in the root template.
func SetTemplateData(ctx context.Context, data map[string]any) context.Context {
	return gonertia.SetTemplateData(ctx, gonertia.TemplateData(data))
}

// SetTemplateDatum stores a single template datum on the context.
func SetTemplateDatum(ctx context.Context, key string, val any) context.Context {
	return gonertia.SetTemplateDatum(ctx, key, val)
}

// GetTemplateData retrieves template data from the context.
func GetTemplateData(ctx context.Context) map[string]any {
	return map[string]any(gonertia.TemplateDataFromContext(ctx))
}

// ---------------------------------------------------------------------------
// Renderer implementation
// ---------------------------------------------------------------------------

// ViewName satisfies app.ViewNamer, so a render observer reports the
// component that was rendered rather than "*inertia.InertiaResponse" on
// every page — which is a count, not a view panel.
//
// It deliberately does not say whether the render came back server-rendered.
// The SSR guard already owns that question, counts its failures and logs
// them (see ssr_guard.go), and a second source of truth for it is exactly
// the drift this repository keeps paying for.
func (ir *InertiaResponse) ViewName() string { return ir.filePath }

var _ app.ViewNamer = (*InertiaResponse)(nil)

// Render satisfies the Renderer interface expected by app.Context.Render().
func (ir *InertiaResponse) Render(w io.Writer) error {
	if ir.ctx.Status() == 0 {
		ir.ctx.SetStatus(http.StatusOK)
	}
	// Through the guard, so a document that came back without
	// server-rendered markup is a reported failure rather than a silent
	// blank page. See ssr_guard.go.
	// Which props were shared, for an Inertia DevTools entry: only the render
	// sees the shared props, the per-request ones and the page's own apart.
	noteRendered(ir.ctx.Request().Context(), ir.inner.SharedProps(), GetProps(ir.ctx.Request().Context()))
	// The page's component, for the root template: with it, vitePreload can
	// start the page's own code downloading alongside the application bundle.
	r := ir.ctx.Request()
	ctx := gonertia.SetTemplateDatum(r.Context(), "inertiaComponent", ir.filePath)
	// The props middleware set, translated as a page's are, so a wrapper among
	// them means what it means on the page. Translated here rather than when
	// they are set, so GetProps hands back what was set.
	if props := gonertia.PropsFromContext(ctx); len(props) > 0 {
		ctx = gonertia.SetProps(ctx, toGonertiaProps(props))
	}
	r = r.WithContext(ctx)
	// Inside a transaction the props take turns; see props_serial.go.
	r, props := propsOneAtATime(r, ir.gProps, ir.inner.SharedProps())
	return ir.guardedRender(w.(http.ResponseWriter), r, ir.filePath,
		func(target http.ResponseWriter) error {
			return ir.inner.Render(target, r, ir.filePath, props)
		})
}

// ---------------------------------------------------------------------------
// Wrapping helpers — expose gonertia features without leaking the type
// ---------------------------------------------------------------------------

// ShareTemplateFunc makes a function available in the root template.
func (i *Inertia) ShareTemplateFunc(key string, val any) error {
	return i.inner.ShareTemplateFunc(key, val)
}

// ShareTemplateData makes a value available in the root template.
func (i *Inertia) ShareTemplateData(key string, val any) {
	i.inner.ShareTemplateData(key, val)
}

// ShareProp shares a prop globally across all pages. A value wrapped in
// Optional, Defer, Always, Once, Merge or Scroll behaves as it does among a
// page's own props.
func (i *Inertia) ShareProp(key string, val any) {
	i.inner.ShareProp(key, toGonertiaProp(val))
}

// Middleware returns an HTTP middleware that handles Inertia request detection,
// version checks, flash data resolution, and response wrapping.
//
// A request a browser made for a sub-resource skips all of it. That is not an
// optimisation: flash data is one-shot, the middleware below reads and clears
// it on every request it wraps, and Provider.Provide installs this on the
// whole router rather than per route. So a favicon or a stylesheet fetched
// between a redirect and the page it redirected to consumes the message that
// page was going to show — and the symptom is a flash that vanishes now and
// then, with nothing in any log, which is close to undiagnosable.
func (i *Inertia) Middleware(next http.Handler) http.Handler {
	inner := i.inner.Middleware(next)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isSubresourceRequest(r) {
			next.ServeHTTP(w, r)
			return
		}
		inner.ServeHTTP(w, r)
	})
}

// isSubresourceRequest reports whether a browser asked for something that
// cannot be answered with an Inertia page.
//
// Sec-Fetch-Dest is the signal, and it is a good one: every current browser
// labels its own fetches, sends the header on plain HTTP as well as HTTPS, and
// cannot be talked out of it by the page. "document" is a navigation and
// "empty" is the fetch() an Inertia visit makes; "image", "style", "script",
// "font" and the rest are sub-resources.
//
// A client that sends no such header — curl, a Go test, a crawler, an old
// browser — is treated as a page request. That is the safe way round: it
// keeps every non-browser client working exactly as before, and the worst it
// can do is read a flash early.
func isSubresourceRequest(r *http.Request) bool {
	if IsInertiaRequest(r) {
		return false
	}
	switch r.Header.Get("Sec-Fetch-Dest") {
	case "", "document", "empty", "iframe", "frame", "object", "embed":
		return false
	default:
		return true
	}
}

// ---------------------------------------------------------------------------
// Retrieval
// ---------------------------------------------------------------------------

// Get retrieves the registered Inertia instance from the app container.
func Get(a app.App) *Inertia {
	return app.Get[*Inertia](a)
}

// ---------------------------------------------------------------------------
// Vite helper (standalone)
// ---------------------------------------------------------------------------

// Vite returns a template function that resolves Vite asset paths from a
// manifest file. Used when not leveraging gonertia's built-in Vite support.
func Vite(manifestPath, buildDir string) func(p string) (string, error) {
	f, err := os.Open(manifestPath)
	if err != nil {
		return func(string) (string, error) {
			return "", fmt.Errorf("cannot open provided vite manifest file: %w", err)
		}
	}
	defer f.Close()

	viteAssets := make(map[string]*struct {
		File   string `json:"file"`
		Source string `json:"src"`
	})
	err = json.NewDecoder(f).Decode(&viteAssets)
	if err != nil {
		return func(string) (string, error) {
			return "", fmt.Errorf("cannot unmarshal vite manifest file to json: %w", err)
		}
	}

	return func(p string) (string, error) {
		if val, ok := viteAssets[p]; ok {
			return path.Join("/", buildDir, val.File), nil
		}
		return "", fmt.Errorf("asset %q not found", p)
	}
}

// defaultSSRTimeout bounds a render against the standalone renderer, which
// serves a bundle that was built before it started: it either renders
// promptly or it is wedged, so a tight bound is the right one.
//
// Use WithSSRTimeout to change both budgets, or WithSSRHTTPClient to replace
// the client outright.
const defaultSSRTimeout = 3 * time.Second

// viteSSRTimeout bounds a render against the Vite dev endpoint, which is a
// different machine entirely: it transforms the SSR module graph on demand,
// and on an application with a few dozen pages the first render after the dev
// server starts can take the better part of a minute.
//
// Three seconds there is not a safety bound, it is a guarantee of failure —
// and because strict SSR is on outside production, the failure is a 500 on
// whichever page somebody happened to open first. Inertia's reference
// adapter gives its renderer an HTTP client's default of thirty seconds and
// falls back rather than erroring; this is the same posture, with the longer
// budget spent only where a cold transform can actually be waiting at the
// other end.
//
// It costs nothing in production: there is no hot file there, so no render
// ever resolves to this endpoint.
const viteSSRTimeout = 60 * time.Second

// ssrClient builds the HTTP client gonertia renders through.
//
// Always over the resolving transport, whether or not the caller brought a
// client of its own, because that transport is where two things a render
// cannot work without live: the renderer's address is re-read per request,
// and a Vite warm-up is waited out rather than reported as a failed render.
//
// A supplied client is copied rather than mutated — it may be shared with
// something else — and its own Timeout is kept, where it then caps the
// per-renderer budget.
func ssrClient(supplied *http.Client, budget time.Duration, pinned bool, hotFile, standalone string) *http.Client {
	client := &http.Client{}
	var base http.RoundTripper
	if supplied != nil {
		copied := *supplied
		client = &copied
		base = supplied.Transport
	}
	transport := newSSRTransport(base).withBudget(budget)
	transport.hotFile = hotFile
	transport.fallback = standalone
	if pinned {
		transport = transport.pin()
	}
	client.Transport = transport
	return client
}

// slogLogger is the default gonertia logger: it routes gonertia's messages
// into the application's structured log at WARN, because the only thing
// gonertia logs is a failure.
type slogLogger struct{}

func (slogLogger) Printf(format string, v ...any) {
	message := fmt.Sprintf(format, v...)
	// gonertia reports a failed server-side render through this one call, and
	// the failure is otherwise invisible: it falls back to the
	// client-rendered container, so the response is still 200. Counting here
	// is what makes the degradation detectable. See SSRFailures.
	if strings.Contains(message, "ssr rendering error") {
		noteSSRFailure()
	}
	slog.Warn("inertia: " + message)
}

func (slogLogger) Println(v ...any) {
	slog.Warn("inertia: " + strings.TrimSuffix(fmt.Sprintln(v...), "\n"))
}

// Provides declares the renderer this provider registers.
func (p *Provider) Provides() []app.Key {
	return []app.Key{app.KeyOf[*Inertia]()}
}

func init() {
	app.ProvidedBy[*Inertia]("&inertia.Provider{} (lemmego.org/inertia)")
}
