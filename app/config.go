package app

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"

	"lemmego.org/config"
)

// Config is the framework's own configuration of an application: what it is
// called, where it is served, which environment it runs in, and where its
// generated code goes. It is resolved from APP_* (and the *_PATH variables)
// before any provider runs, and it is read-only after boot.
type Config struct {
	Name  string // APP_NAME, default "Lemmego"
	URL   string // APP_URL, default http://localhost:<port>
	Host  string // APP_HOST, default "" (every interface)
	Port  int    // APP_PORT, default 1490; 0 picks a free port
	Env   string // APP_ENV, default "development"
	Debug bool   // APP_DEBUG, default false
	Key   string `secret:"true"` // APP_KEY

	Paths ProjectPaths // CONFIG_PATH … AI_AGENT_PATH, where generated code goes

	// Upload holds the limits c.Store applies when a call sets none of its
	// own: UPLOAD_MAX_SIZE and UPLOAD_ALLOWED_TYPES.
	Upload UploadConfig

	// Root is the directory the application's project-relative paths are
	// resolved against: public/, resources/, storage/ and the defaults every
	// module reads from them. Empty, the default, means the working
	// directory, which is the project root when the binary is started there.
	//
	// apptest sets it to the project root, so a test in a package directory
	// finds those files without changing the process's working directory —
	// which is process-wide, and so cannot differ between parallel tests.
	// Resolve a path of the application's own with Path.
	Root string
}

// Path resolves a project-relative path against Root. An absolute path, an
// empty one, and any path while Root is empty are returned unchanged.
//
//	os.ReadFile(app.ConfigFrom(ctx).Path("resources/json/countries.json"))
func (c *Config) Path(p string) string {
	if c == nil || c.Root == "" || p == "" || filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(c.Root, p)
}

// DefaultConfig is the application configuration with nothing set.
func DefaultConfig() Config {
	return Config{
		Name:  "Lemmego",
		Port:  1490,
		Env:   "development",
		Paths: defaultPaths(),
		Upload: UploadConfig{
			MaxSize:      DefaultUploadMaxSize,
			AllowedTypes: append([]string(nil), DefaultUploadTypes...),
		},
	}
}

// UploadConfig is what c.Store refuses when a call does not say otherwise.
// app.MaxSize and app.FileTypes on a call replace these, raising or
// lowering them, and app.AnyType accepts any type.
type UploadConfig struct {
	// MaxSize is the largest file accepted, in bytes: UPLOAD_MAX_SIZE,
	// written "10MB", "512KB" or a number of bytes. Default 10 MB.
	MaxSize int64
	// AllowedTypes are the media types accepted, sniffed from the file's
	// first bytes, exact ("image/png") or a family ("image/*"):
	// UPLOAD_ALLOWED_TYPES, comma-separated. Default DefaultUploadTypes.
	AllowedTypes []string
}

// DefaultUploadMaxSize is UPLOAD_MAX_SIZE unset: 10 MB.
const DefaultUploadMaxSize int64 = 10 << 20

// DefaultUploadTypes is UPLOAD_ALLOWED_TYPES unset: the common photo formats
// and PDF.
//
// SVG is deliberately not among them. An SVG is an XML document that can
// carry <script> and event handlers, and served from the application's own
// origin — a public disk, a /storage/ URL — it runs as the application, with
// the visitor's cookies: an upload form accepting SVG is a stored
// cross-site-scripting hole. Accept it only for files served from another
// origin or sanitised first, with app.FileTypes on that call.
var DefaultUploadTypes = []string{"image/jpeg", "image/png", "image/gif", "image/webp", "application/pdf"}

func defaultPaths() ProjectPaths {
	return ProjectPaths{
		ConfigPath:     "./internal/configs",
		CommandPath:    "./internal/commands",
		HandlerPath:    "./internal/handlers",
		InputPath:      "./internal/inputs",
		ServicePath:    "./internal/services",
		DTOPath:        "./internal/dto",
		MiddlewarePath: "./internal/middleware",
		MigrationPath:  "./internal/migrations",
		ModelPath:      "./internal/models",
		RoutePath:      "./internal/routes",
		AIAgentPath:    "./internal/ai/agents",
	}
}

// ConfigFromEnv reads the application configuration from env, starting from
// DefaultConfig.
func ConfigFromEnv(env *config.Env) Config {
	cfg := DefaultConfig()
	cfg.Name = env.String("APP_NAME", cfg.Name)
	cfg.Host = env.String("APP_HOST", cfg.Host)
	cfg.Port = env.Int("APP_PORT", cfg.Port)
	cfg.URL = env.String("APP_URL", "http://localhost:"+strconv.Itoa(cfg.Port))
	cfg.Env = env.String("APP_ENV", cfg.Env)
	cfg.Debug = env.Bool("APP_DEBUG", cfg.Debug)
	cfg.Key = env.String("APP_KEY", cfg.Key)

	p := &cfg.Paths
	p.ConfigPath = env.String("CONFIG_PATH", p.ConfigPath)
	p.CommandPath = env.String("COMMAND_PATH", p.CommandPath)
	p.HandlerPath = env.String("HANDLER_PATH", p.HandlerPath)
	p.InputPath = env.String("INPUT_PATH", p.InputPath)
	p.ServicePath = env.String("SERVICE_PATH", p.ServicePath)
	p.DTOPath = env.String("DTO_PATH", p.DTOPath)
	p.MiddlewarePath = env.String("MIDDLEWARE_PATH", p.MiddlewarePath)
	p.MigrationPath = env.String("MIGRATION_PATH", p.MigrationPath)
	p.ModelPath = env.String("MODEL_PATH", p.ModelPath)
	p.RoutePath = env.String("ROUTE_PATH", p.RoutePath)
	p.AIAgentPath = env.String("AI_AGENT_PATH", p.AIAgentPath)
	cfg.Upload.MaxSize = env.Value("UPLOAD_MAX_SIZE", cfg.Upload.MaxSize, config.Bytes)
	cfg.Upload.AllowedTypes = env.List("UPLOAD_ALLOWED_TYPES", cfg.Upload.AllowedTypes)
	for i, t := range cfg.Upload.AllowedTypes {
		cfg.Upload.AllowedTypes[i] = strings.ToLower(strings.TrimSpace(t))
	}
	return cfg
}

// Validate reports a configuration the application cannot run with.
func (c *Config) Validate() error {
	var problems config.Problems
	if c.Port < 0 || c.Port > 65535 {
		problems = append(problems, config.Problem{Key: "APP_PORT", Value: strconv.Itoa(c.Port), Reason: "not a port; use 1 to 65535, or 0 for any free port"})
	}
	if c.URL != "" {
		if u, err := url.Parse(c.URL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			problems = append(problems, config.Problem{Key: "APP_URL", Value: c.URL, Reason: `not an absolute http(s) URL; use, for example, "https://example.com"`})
		}
	}
	for _, t := range c.Upload.AllowedTypes {
		if !validMediaPattern(t) {
			problems = append(problems, config.Problem{Key: "UPLOAD_ALLOWED_TYPES", Value: strings.Join(c.Upload.AllowedTypes, ","),
				Reason: fmt.Sprintf(`%q is not a media type; use types such as "image/png" or families such as "image/*", comma-separated`, t)})
			break
		}
	}
	if len(problems) == 0 {
		return nil
	}
	return problems
}

// validMediaPattern reports whether t is "type/subtype" or "type/*".
func validMediaPattern(t string) bool {
	kind, sub, ok := strings.Cut(t, "/")
	if !ok || kind == "" || sub == "" || kind == "*" || strings.ContainsAny(t, " ;,") || strings.Contains(sub, "/") {
		return false
	}
	return sub == "*" || !strings.Contains(sub, "*")
}

// InProduction reports whether Env is "production".
func (c *Config) InProduction() bool { return c != nil && c.Env == "production" }

// ConfigLoader is a provider that resolves its typed configuration in the
// configure phase, before any provider's Provide runs.
//
// LoadConfig runs once per application, in provider order, and only reads:
// nothing is opened or dialled, so a configuration that cannot be used is
// reported in full before anything starts. The usual body is one line:
//
//	func (p *Provider) LoadConfig(c *app.ConfigContext) {
//	    app.ResolveConfig(c, "cache", ConfigFromEnv, p.Configure)
//	}
//
// and Provide then reads the result from the container rather than from a
// field, because the provider value may be shared by two applications:
//
//	cfg := app.Get[*cache.Config](p)
type ConfigLoader interface {
	LoadConfig(c *ConfigContext)
}

// Wrapper is a provider that wraps another — to decide its fields in Provide,
// say — and calls the wrapped provider's Provide itself:
//
//	type tenantProvider struct{ inner *tenancyprovider.Provider }
//
//	func (p *tenantProvider) Unwrap() app.Provider { return p.inner }
//
// The configure phase runs LoadConfig on what Unwrap returns, so the wrapped
// module's configuration is resolved and checked as if it were listed
// itself. Without Unwrap, a wrapper that does not forward LoadConfig hides
// the wrapped provider from the configure phase: its configuration is never
// resolved, and its Provide fails with ErrConfigNotResolved. A wrapper that
// implements LoadConfig itself answers for what it wraps, and Unwrap is not
// followed.
type Wrapper interface {
	Unwrap() Provider
}

// ErrConfigNotResolved is what RequireConfig returns, and so what a module's
// Provide fails with, when the configure phase never resolved the module's
// configuration: its provider is not in the application's providers, or is
// wrapped by one that neither forwards LoadConfig nor implements Wrapper.
var ErrConfigNotResolved = errors.New("configuration was never resolved")

// RequireConfig returns the *T the configure phase resolved, for a module's
// Provide to read its configuration with:
//
//	cfg, err := app.RequireConfig[cache.Config](a, "cache")
//	if err != nil {
//	    return err
//	}
//
// When nothing resolved a *T, the error wraps ErrConfigNotResolved and says
// why that happens, so a provider hidden from the configure phase fails the
// boot instead of running on defaults nobody chose.
func RequireConfig[T any](a ServiceSource, module string) (*T, error) {
	if cfg, ok := Lookup[*T](a); ok && cfg != nil {
		return cfg, nil
	}
	return nil, fmt.Errorf("%s: %w: nothing registered a %v. Its provider's LoadConfig did not run: "+
		"list the provider in the application's providers, and a provider that wraps it must forward "+
		"LoadConfig to it or implement Unwrap() app.Provider returning it",
		module, ErrConfigNotResolved, reflect.TypeFor[*T]())
}

// ConfigContext is what the configure phase hands a ConfigLoader, a Configure
// hook, an app.Lazy builder and an app.When condition: the environment, the
// application's own configuration, and the configurations already resolved.
type ConfigContext struct {
	env     *config.Env
	app     *Config
	console bool
	store   *configStore
	opts    *Options
}

// Env is the environment this application reads: the process environment,
// or the overlay a test gave it.
func (c *ConfigContext) Env() *config.Env { return c.env }

// App is the application's configuration. Inside a WithAppConfig hook it is
// the configuration being built.
func (c *ConfigContext) App() *Config { return c.app }

// Console reports whether the application is running a command rather than
// serving HTTP.
func (c *ConfigContext) Console() bool { return c.console }

// Problem records err as a problem labelled scope. A config.Problem or
// config.Problems keeps its keys; any other error becomes a problem whose
// reason is its message.
func (c *ConfigContext) Problem(scope string, err error) {
	for _, p := range config.AsProblems(err, scope) {
		c.env.Record(p)
	}
}

// ConfigOf returns the configuration of type T resolved so far, such as the
// *db.Config the queue derives its DSN from. A provider listed later than
// the one that resolves T will not see it.
func ConfigOf[T any](c *ConfigContext) (*T, bool) {
	value, ok := c.store.get(reflect.TypeFor[*T]())
	if !ok {
		return nil, false
	}
	return value.(*T), true
}

// ResolveConfig builds a module's configuration and registers it as *T:
//
//	defaults < env < configure < overrides < Validate
//
// fromEnv reads the environment through a view labelled scope (and starts
// from the module's defaults); configure is the provider's Configure hook,
// which may be nil; the overrides are what the application or a test
// registered with WithOverride; and a *T with a Validate() error method is
// validated last, its error recorded as a problem rather than returned.
//
// Resolving a T that is already resolved returns the same *T, after applying
// configure (if any) to it, re-applying the overrides on top and validating
// again — so two providers reading one module's configuration share it.
func ResolveConfig[T any](c *ConfigContext, scope string, fromEnv func(*config.Env) T, configure func(*T, *ConfigContext)) *T {
	return resolveConfig(c, scope, fromEnv, nil, configure)
}

// resolveConfig is ResolveConfig with a hook run as soon as the value exists,
// before configure — which the application's own configuration uses to make
// it visible as c.App() to its hooks.
func resolveConfig[T any](c *ConfigContext, scope string, fromEnv func(*config.Env) T, built func(*T), configure func(*T, *ConfigContext)) *T {
	key := reflect.TypeFor[*T]()
	if existing, ok := c.store.get(key); ok {
		cfg := existing.(*T)
		if configure != nil {
			configure(cfg, c)
			c.applyOverrides(key, cfg)
			c.validate(scope, cfg)
		}
		return cfg
	}

	var value T
	if fromEnv != nil {
		value = fromEnv(c.env.Scope(scope))
	}
	cfg := &value
	if built != nil {
		built(cfg)
	}
	if configure != nil {
		configure(cfg, c)
	}
	c.applyOverrides(key, cfg)
	c.validate(scope, cfg)
	c.store.put(key, cfg)
	return cfg
}

func (c *ConfigContext) applyOverrides(key reflect.Type, cfg any) {
	if c.opts == nil {
		return
	}
	for _, o := range c.opts.overrides {
		if o.typ == key {
			o.apply(cfg)
			o.consumed = true
		}
	}
}

func (c *ConfigContext) validate(scope string, cfg any) {
	if v, ok := cfg.(interface{ Validate() error }); ok {
		if err := v.Validate(); err != nil {
			c.Problem(scope, err)
		}
	}
}

// override is one WithOverride registration.
type override struct {
	typ      reflect.Type // *T
	apply    func(any)
	name     string
	optional bool
	consumed bool
}

// WithEnv overlays values on the process environment for this application
// only: it reads values first and the process environment for everything
// else, and the process environment itself is never written. A key mapped to
// "" is unset, whatever the process holds.
//
// Several calls merge, a later value winning.
func WithEnv(values map[string]string) OptFunc {
	return func(opts *Options) {
		if opts.env == nil {
			opts.env = make(map[string]string, len(values))
		}
		for key, value := range values {
			opts.env[key] = value
		}
	}
}

// WithAppConfig changes the application's configuration after it is read from
// the environment, as a provider's Configure hook does for a module:
//
//	app.WithAppConfig(func(cfg *app.Config, c *app.ConfigContext) {
//	    cfg.Paths.ModelPath = "./domain/models"
//	})
//
// Hooks run in the order given, before overrides and Validate.
func WithAppConfig(fn func(cfg *Config, c *ConfigContext)) OptFunc {
	return func(opts *Options) {
		if fn != nil {
			opts.appConfigHooks = append(opts.appConfigHooks, fn)
		}
	}
}

// WithSettings registers the application's own typed settings: build reads
// them from the environment in the configure phase, and the result is
// registered as *T, read back with app.Lookup[*T](a) or app.GetFrom[*T](ctx).
//
// Problems build records — a required variable that is not set — are
// labelled [settings], and a *T with a Validate() error method is validated.
func WithSettings[T any](build func(env *config.Env) T) OptFunc {
	return func(opts *Options) {
		opts.settings = append(opts.settings, func(c *ConfigContext) {
			resolveConfig(c, "settings", build, nil, nil)
		})
	}
}

// WithOverride changes a resolved configuration of type T after the
// environment and the provider's Configure hook, and before Validate — the
// last word, which is what a test or an application-wide decision wants:
//
//	app.WithOverride(func(cfg *cache.Config) { cfg.Driver = "memory" })
//
// An override nothing resolved is a problem at boot: it is almost always a
// misspelled type, or a module that was never registered.
func WithOverride[T any](fn func(*T)) OptFunc {
	return withOverride(fn, false)
}

// WithOptionalOverride is WithOverride for a harness that adjusts a module's
// configuration when the module is present, and has nothing to say when it
// is not — apptest isolating the cache, say. An optional override nothing
// resolved is not a problem.
func WithOptionalOverride[T any](fn func(*T)) OptFunc {
	return withOverride(fn, true)
}

func withOverride[T any](fn func(*T), optional bool) OptFunc {
	return func(opts *Options) {
		if fn == nil {
			return
		}
		opts.overrides = append(opts.overrides, &override{
			typ:      reflect.TypeFor[*T](),
			apply:    func(v any) { fn(v.(*T)) },
			name:     reflect.TypeFor[*T]().String(),
			optional: optional,
		})
	}
}

// Lazy defers building a provider to the configure phase, where the
// environment and the configurations resolved by earlier providers can be
// read. A nil result drops the provider.
//
//	app.Lazy(func(c *app.ConfigContext) app.Provider {
//	    return &pay.Provider{Gateway: stripe.New(c.Env().Require("STRIPE_SECRET_KEY"))}
//	})
func Lazy(build func(c *ConfigContext) Provider) Provider {
	return &lazyProvider{build: build}
}

// When keeps p only when cond holds in the configure phase:
//
//	app.When(func(c *app.ConfigContext) bool { return !c.App().InProduction() }, &mcp.Provider{})
func When(cond func(c *ConfigContext) bool, p Provider) Provider {
	return Lazy(func(c *ConfigContext) Provider {
		if cond != nil && cond(c) {
			return p
		}
		return nil
	})
}

type lazyProvider struct {
	build func(c *ConfigContext) Provider
}

// Provide is never meant to run: the configure phase replaces the wrapper
// with what it builds. Reaching it means the provider was registered outside
// an application's provider list.
func (l *lazyProvider) Provide(*ProviderContext) error {
	return fmt.Errorf("app.Lazy and app.When providers are expanded by the application's configure phase; register this one with the application's providers")
}

// GetFrom returns the T registered with the application ctx belongs to — a
// module's configuration, the application's settings, any service — and
// panics, naming T, when there is no application on ctx or nothing is
// registered as T.
func GetFrom[T any](ctx context.Context) T {
	a, ok := FromContext(ctx)
	if !ok {
		panic(fmt.Sprintf("app.GetFrom[%v]: the context carries no application; use a context from a request (c.RequestContext()), a job, a command or apptest.App.Ctx, or app.ContextWithApp", reflect.TypeFor[T]()))
	}
	value, ok := Lookup[T](a)
	if !ok {
		panic(fmt.Sprintf("app.GetFrom[%v]: the application has nothing registered as %v; is the provider that resolves it in the provider list?", reflect.TypeFor[T](), reflect.TypeFor[T]()))
	}
	return value
}

// LookupFrom is GetFrom that reports absence instead of panicking.
func LookupFrom[T any](ctx context.Context) (T, bool) {
	a, ok := FromContext(ctx)
	if !ok {
		var zero T
		return zero, false
	}
	return Lookup[T](a)
}

// ConfigFrom returns the configuration of the application ctx belongs to. It
// panics when ctx carries no application, as GetFrom does.
func ConfigFrom(ctx context.Context) *Config {
	a, ok := FromContext(ctx)
	if !ok {
		panic("app.ConfigFrom: the context carries no application; use a context from a request (c.RequestContext()), a job, a command or apptest.App.Ctx, or app.ContextWithApp")
	}
	return a.Config()
}

// Configs returns every configuration a's configure phase resolved — the
// *app.Config first, then the settings, then each module's — in that order.
// It is what config:check and the mcp config tool report. Nothing returned
// may be modified.
func Configs(a App) []any {
	impl, ok := a.(interface{ resolvedConfigs() []any })
	if !ok {
		return nil
	}
	return impl.resolvedConfigs()
}

// configStore holds an application's resolved configurations, in the order
// they were resolved.
type configStore struct {
	mu     sync.RWMutex
	order  []reflect.Type
	values map[reflect.Type]any
	// register publishes a configuration in the application's container.
	register func(reflect.Type, any)
}

func newConfigStore() *configStore {
	return &configStore{values: make(map[reflect.Type]any)}
}

func (s *configStore) get(key reflect.Type) (any, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	value, ok := s.values[key]
	return value, ok
}

func (s *configStore) put(key reflect.Type, value any) {
	s.mu.Lock()
	if _, ok := s.values[key]; !ok {
		s.order = append(s.order, key)
	}
	s.values[key] = value
	s.mu.Unlock()
	if s.register != nil {
		s.register(key, value)
	}
}

func (s *configStore) all() []any {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]any, 0, len(s.order))
	for _, key := range s.order {
		out = append(out, s.values[key])
	}
	return out
}
