// Package provider wires observe into a Lemmego application.
//
// Everything needing the framework lives here rather than in the root, which
// is what keeps observe.Wrap and observe.RecordQuery usable from a program
// that is not a Lemmego application — and keeps a consumer of the root from
// inheriting app's dependency tree. observe/deps_test.go measures that
// rather than trusting it.
package provider

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"lemmego.org/app"
	"lemmego.org/db"
	"lemmego.org/observe"
	"lemmego.org/observe/export"
	"lemmego.org/observe/store/memory"
	"lemmego.org/observe/store/sqlstore"
)

// Provider installs the recorder, the request middleware and the dashboard.
//
// It is off unless OBSERVE_ENABLED turns it on: entries hold request headers,
// bound query parameters and SQL. What it records is *provider.Config, read
// from OBSERVE_*; the fields here are what only code can say.
type Provider struct {
	// Configure changes the configuration after it is read from OBSERVE_*
	// and before it is validated:
	//
	//	&observeprovider.Provider{Configure: func(cfg *observeprovider.Config, c *app.ConfigContext) {
	//	    cfg.IgnorePaths = append(cfg.IgnorePaths, "/healthz")
	//	}}
	Configure func(cfg *Config, c *app.ConfigContext)

	// Store overrides where entries go. Nil resolves the application's
	// database, falling back to an in-memory store when there is none.
	Store observe.Store

	// DashboardAuth decides who may read the dashboard.
	//
	// Leaving it nil is not "no authentication", it is "no access". That is
	// deliberate, and it matters more here than it does for a queue
	// dashboard: these entries hold request headers, bound parameters and
	// every statement the application ran.
	DashboardAuth func(c app.Context) bool

	// Sampler decides which requests are kept, from the correlation id
	// alone, in place of Config.Sample.
	//
	// An id rather than an Entry, because the decision is made before an
	// Entry exists — that is what makes sampling cheap rather than merely
	// correct. For a finer filter over built entries, pass
	// observe.WithSampler through Options.
	Sampler func(requestID string) bool

	// Sinks send every flushed batch somewhere beyond the store — a
	// collector, a file, anything satisfying observe.Sink — in place of
	// Config.Export.
	//
	// A sink implementing observe.SinkCloser is closed with the recorder, so
	// an exporter flushes what it is holding on a graceful shutdown.
	Sinks []observe.Sink

	// Options are passed to the recorder, after the profile's, so they win.
	Options []observe.Option

	mu       sync.RWMutex
	recorder *observe.Recorder
	shutdown sync.Once

	// cfg is the configuration of the application this provider was
	// registered with, for the dashboard and the prune command, which run
	// after Provide; migrationPath is where AddPublishables writes.
	cfg           *Config
	migrationPath string
}

const (
	// DefaultRoutePrefix is where the dashboard mounts.
	DefaultRoutePrefix = "/observe"

	// DefaultRetention is how long entries are kept.
	DefaultRetention = 7 * 24 * time.Hour
)

var (
	_ app.Provider            = (*Provider)(nil)
	_ app.RouteProvider       = (*Provider)(nil)
	_ app.CommandProvider     = (*Provider)(nil)
	_ app.PublishableProvider = (*Provider)(nil)
	_ app.ShutdownProvider    = (*Provider)(nil)
)

// LoadConfig resolves the application's *provider.Config in the configure
// phase.
func (p *Provider) LoadConfig(c *app.ConfigContext) {
	app.ResolveConfig(c, "observe", ConfigFromEnv, p.Configure)
}

// Provide builds the recorder and installs the request middleware.
//
// It starts after the database connector, whose connection it borrows,
// wherever it is listed (see Needs). It does not create its tables; see
// AddPublishables.
func (p *Provider) Provide(a *app.ProviderContext) error {
	cfg, err := app.RequireConfig[Config](a, "observe")
	if err != nil {
		return err
	}
	p.mu.Lock()
	p.cfg = cfg
	p.migrationPath = a.Config().Paths.MigrationPath
	p.mu.Unlock()
	if !cfg.Enabled {
		slog.Debug("observe: recording is off; set OBSERVE_ENABLED=true to turn it on")
		return nil
	}
	if a.InProduction() && p.DashboardAuth == nil {
		slog.Warn("observe: recording is on in production with no DashboardAuth, " +
			"so the dashboard will refuse every request")
	}

	store, err := p.resolveStore(a)
	if err != nil {
		return err
	}

	profile := cfg.Profile

	// The profile first, so an explicit Option or Sampler overrides it —
	// New applies options in order, and a field set in code is a decision
	// somebody wrote down.
	options := append([]observe.Option{observe.WithProfile(profile)}, p.Options...)
	if sampler := p.sampler(cfg); sampler != nil {
		options = append(options, observe.WithRequestSampler(sampler))
	}

	// Said out loud, once, because a profile that quietly stopped recording
	// bound parameters and nine requests in ten would look like a broken
	// installation to the next person who opened the dashboard.
	if profile == observe.ProfileProduction {
		slog.Info("observe: the production profile is on",
			"bound_parameters", "not recorded",
			"statements", "normalised",
			"log_floor", profile.MinLogLevel(),
			"sample_rate", cfg.Sample)
	}

	source := observe.Source{Service: a.Config().Name, Environment: string(profile), Release: cfg.Release}
	options = append(options, observe.WithSource(source))

	sinks, err := p.sinks(cfg, source)
	if err != nil {
		return err
	}
	if len(sinks) > 0 {
		options = append(options, observe.WithSinks(sinks...))
	}

	recorder := observe.New(store, options...)
	recorder.Watching(WatcherHTTP)

	p.mu.Lock()
	p.recorder = recorder
	p.mu.Unlock()

	if err := a.Register(recorder); err != nil {
		return err
	}

	// The default is what observe.Wrap and observe.RecordQuery find. They run
	// from inside a database driver and from application code that has no
	// route to the container, so there is nothing to hand a recorder to.
	//
	// An application that shares its process (apptest) only fills an empty
	// slot: its own work finds its recorder through the context, by the
	// resolver this package's init installs. See app.WithSharedProcess.
	if !app.SharesProcess(a) {
		observe.SetDefault(recorder)
	} else {
		observe.SwapDefault(nil, recorder)
	}

	// Installed on the router rather than returned from AddMiddlewares,
	// because the router's own middleware runs after pattern matching — so a
	// request that matched no route would go unrecorded, and that is a
	// request somebody is often trying to explain.
	a.Router().Use(MiddlewareWith(recorder, cfg.middlewareOptions()))

	if p.DashboardAuth == nil {
		slog.Warn("observe: the dashboard is mounted but closed; set " +
			"observe/provider.Provider.DashboardAuth to open it. Entries hold " +
			"request headers, bound parameters and SQL, so leaving it nil " +
			"means no access rather than no authentication.")
	}
	return nil
}

// sampler resolves which requests are kept: the Sampler field when it is
// set, a decision somebody wrote down in code, and otherwise Config.Sample.
func (p *Provider) sampler(cfg *Config) func(requestID string) bool {
	if p.Sampler != nil {
		return p.Sampler
	}
	if cfg.Sample >= 1 {
		return nil
	}
	return observe.SampleRequests(cfg.Sample)
}

// sinks resolves where entries are shipped, beyond the store: the Sinks
// field when it is set, and otherwise Config.Export.
//
// A configured endpoint that will not build is a boot error rather than a
// warning. An exporter is not an optional nicety once somebody has gone to
// the trouble of configuring one, and the alternative is an application that
// starts, looks healthy and ships nothing.
func (p *Provider) sinks(cfg *Config, source observe.Source) ([]observe.Sink, error) {
	if len(p.Sinks) > 0 {
		return p.Sinks, nil
	}
	if cfg.Export.URL == "" {
		return nil, nil
	}

	transport, err := export.HTTP(export.HTTPOptions{
		Endpoint: cfg.Export.URL,
		Token:    cfg.Export.Token,
		Source:   source,
	})
	if err != nil {
		return nil, fmt.Errorf("observe: OBSERVE_EXPORT_URL: %w", err)
	}

	slog.Info("observe: shipping entries to a collector",
		"endpoint", cfg.Export.URL, "authenticated", cfg.Export.Token != "")

	return []observe.Sink{export.New(transport)}, nil
}

// Recorder returns the installed recorder, or nil when recording is off.
func (p *Provider) Recorder() *observe.Recorder {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.recorder
}

// resolveStore picks where entries go.
func (p *Provider) resolveStore(a app.App) (observe.Store, error) {
	if p.Store != nil {
		return p.Store, nil
	}

	conn, ok := db.Resolve(a)
	if !ok {
		// A memory store rather than a refusal, because an application
		// without a database is a legitimate shape — but it is only right in
		// one process, so say so rather than letting somebody discover it by
		// asking an agent and getting nothing.
		slog.Warn("observe: no database connection, so entries are kept in " +
			"memory and only this process can read them. `lemmego run " +
			"mcp:serve` is a different process and will see none of them.")
		return memory.New(), nil
	}

	dialect := sqlstore.Dialect(conn.Dialect())
	store, err := sqlstore.New(conn.SQLDB(), dialect)
	if err != nil {
		return nil, fmt.Errorf("observe: %w", err)
	}
	return store, nil
}

// Shutdown drains what is queued.
//
// Idempotent, because a ShutdownProvider may be called more than once and
// closing a closed recorder twice must not panic.
func (p *Provider) Shutdown(ctx context.Context) error {
	var err error
	p.shutdown.Do(func() {
		recorder := p.Recorder()
		if recorder == nil {
			return
		}
		err = recorder.Close(ctx)

		// Only clear the default if it is still ours: a second provider may
		// have replaced it.
		observe.SwapDefault(recorder, nil)
	})
	return err
}

// config is the configuration Provide was given, or the defaults before
// it runs.
func (p *Provider) config() *Config {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if p.cfg != nil {
		return p.cfg
	}
	defaults := DefaultConfig()
	return &defaults
}

func (p *Provider) prefix() string { return p.config().prefix() }

func (p *Provider) retention() time.Duration {
	if retention := p.config().Retention; retention > 0 {
		return retention
	}
	return DefaultRetention
}

var errRecordingOff = errors.New("observe: recording is off")

// init teaches the observe package how to find a context's application's
// recorder, which it cannot import app to do itself.
func init() {
	observe.SetContextResolver(func(ctx context.Context) (*observe.Recorder, bool) {
		a, ok := app.FromContext(ctx)
		if !ok {
			return nil, false
		}
		r, _ := app.Lookup[*observe.Recorder](a)
		return r, true
	})
}

// Needs orders observe after the database connector whose connection keeps
// its entries. Optional: with no connection the entries are kept in memory.
func (p *Provider) Needs() []app.Key {
	return []app.Key{app.KeyOf[db.Connection]().Optional()}
}
