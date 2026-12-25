package cache

import (
	"context"
	"log/slog"
	"sync"

	"lemmego.org/app"
	"lemmego.org/clock"
)

// Provider wires a cache into an application.
//
// Register it in bootstrap/providers.go, and import the drivers you want:
//
//	import _ "lemmego.org/cache/drivers"
//
//	func LoadProviders() []app.Provider {
//	    return []app.Provider{ &cache.Provider{} }
//	}
type Provider struct {
	// Configure changes the cache configuration after it is read from
	// CACHE_* and before it is validated:
	//
	//	&cache.Provider{Configure: func(cfg *cache.Config, c *app.ConfigContext) {
	//	    cfg.Driver = "memory"
	//	}}
	//
	// The result is published as *cache.Config. Unlike the Config field this
	// replaces, a hook sees — and may change — every field, a false or a zero
	// included.
	Configure func(cfg *Config, c *app.ConfigContext)

	mu    sync.RWMutex
	cache *Cache
	store Store

	shutdownOnce sync.Once
	shutdownErr  error
}

var _ app.Provider = (*Provider)(nil)

// LoadConfig resolves the application's *cache.Config in the configure
// phase.
func (p *Provider) LoadConfig(c *app.ConfigContext) {
	cfg := app.ResolveConfig(c, "cache", ConfigFromEnv, p.Configure)
	cfg.File.Path = c.App().Path(cfg.File.Path)
}

// Provide builds the cache and registers it.
//
// A backend that cannot be reached fails the boot unless the configuration
// is Lenient; a configuration that cannot work at all has already been
// reported by the configure phase.
func (p *Provider) Provide(a *app.ProviderContext) error {
	resolved, err := app.RequireConfig[Config](a, "cache")
	if err != nil {
		return err
	}
	// Build fills blanks in what it is given, and the resolved configuration
	// is read-only once the configure phase is over.
	cfg := *resolved

	store, err := Build(context.Background(), &cfg)
	if err != nil {
		return err
	}
	// A store that keeps its own expiry — memory, file — judges it by the
	// application's clock, so a test that travels past a TTL finds the
	// entry gone. Redis expires keys itself.
	if clocked, ok := store.(interface{ SetClock(*clock.Clock) }); ok {
		clocked.SetClock(a.Clock())
	}

	codec, _ := codecFor(cfg.Codec)
	opts := []Option{WithCodec(codec)}
	if cfg.Events {
		// Bridge typed cache events onto the application emitter, so listeners
		// registered with a.On see them. It is opt-in because dispatch is
		// synchronous: a listener runs on the goroutine that read the cache.
		opts = append(opts, WithEventSink(func(_ context.Context, e Event) { a.Dispatch(e.EventName(), e) }))
	}

	c := New(store, opts...)

	p.mu.Lock()
	p.cache, p.store = c, store
	p.mu.Unlock()

	if err := a.Register(c); err != nil {
		return err
	}
	// The process-wide fallback for a call whose context carries no
	// application. One that shares its process (apptest) only fills an empty
	// slot; see app.WithSharedProcess.
	if !app.SharesProcess(a) {
		SetGlobal(c)
	} else {
		swapGlobal(nil, c)
	}

	slog.Debug("cache: ready", "driver", cfg.Driver, "codec", cfg.Codec, "prefix", cfg.Prefix)
	return nil
}

// AddCommands contributes the cache CLI commands.
func (p *Provider) AddCommands() []app.Command {
	return []app.Command{
		clearCommand,
		forgetCommand,
		pruneCommand,
	}
}

// Shutdown releases the store's resources. It is safe to call more than once.
func (p *Provider) Shutdown(context.Context) error {
	p.shutdownOnce.Do(func() {
		p.mu.RLock()
		store, c := p.store, p.cache
		p.mu.RUnlock()

		// Only clear the global if it is still ours: a second provider may
		// have replaced it, and stomping that would break the live cache.
		if c != nil {
			swapGlobal(c, nil)
		}
		if closer, ok := store.(interface{ Close() error }); ok {
			p.shutdownErr = closer.Close()
		}
	})
	return p.shutdownErr
}

// Cache returns the cache this provider built, or nil before Provide runs.
func (p *Provider) Cache() *Cache {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.cache
}

// FromApp resolves the cache from the service container.
//
// Other providers in this framework spell this Get, but here that name belongs
// to the generic facade function callers reach for constantly —
// cache.Get[User](ctx, key) — so the resolver takes the longer name rather
// than the API you type every day.
func FromApp(a app.App) *Cache { return app.Get[*Cache](a) }

// Provides declares the cache this provider registers.
func (p *Provider) Provides() []app.Key {
	return []app.Key{app.KeyOf[*Cache]()}
}
