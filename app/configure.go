package app

import (
	"fmt"
	"reflect"

	"lemmego.org/config"
)

// configure runs the configure phase once and returns its problems.
//
// It runs from Boot, before any provider's Provide, and from Run before a
// pre-boot command; anything that reads the application's configuration
// before then (Config, InProduction) runs it too. The phase only reads:
//
//  1. the environment — the WithEnv overlay, or the process environment —
//     where an unparsable .env is the first problem;
//  2. the application's own configuration from APP_*, then the
//     WithAppConfig hooks, overrides and Validate, registered as *Config;
//  3. the WithSettings builders, each registered as *T;
//  4. app.Lazy and app.When providers expanded, in list order, nil dropped;
//  5. each provider implementing ConfigLoader, in list order, or the
//     provider it wraps when it implements Wrapper instead;
//  6. every override nothing consumed, as a problem;
//  7. the environment sealed.
//
// Problems from every step are returned together, as config.Problems.
func (a *application) configure() error {
	a.configureOnce.Do(func() { a.configureErr = a.runConfigure() })
	return a.configureErr
}

func (a *application) runConfigure() error {
	opts := a.options
	if opts == nil {
		opts = &Options{}
	}

	env := config.ProcessEnv()
	if opts.env != nil {
		env = env.With(opts.env)
	}

	a.configs.register = a.registerConfig
	c := &ConfigContext{env: env, console: a.runningInConsole, store: a.configs, opts: opts}

	// 2. The application's own configuration, visible as c.App() to its
	// hooks while they build it.
	a.safely(c, "app", func() {
		cfg := resolveConfig(c, "app", ConfigFromEnv, func(cfg *Config) { c.app = cfg }, func(cfg *Config, c *ConfigContext) {
			for _, hook := range opts.appConfigHooks {
				hook(cfg, c)
			}
		})
		c.app = cfg
		a.appConfig.Store(cfg)
	})
	if a.appConfig.Load() == nil {
		// A hook panicked before the value was published: carry on with what
		// was built, or the defaults, so the rest of the report is complete
		// and Config is never nil.
		if c.app == nil {
			cfg := DefaultConfig()
			c.app = &cfg
		}
		a.appConfig.Store(c.app)
	}

	// 3. The application's settings.
	for _, build := range opts.settings {
		a.safely(c, "settings", func() { build(c) })
	}

	// 4. Lazy and When, expanded where the environment can be read.
	a.providers = a.expandProviders(c, a.providers)

	// 5. Each provider resolves its configuration, in order — through the
	// provider it wraps, when it implements Wrapper rather than LoadConfig.
	for i, provider := range a.providers {
		if loader := configLoaderOf(provider); loader != nil {
			label := fmt.Sprintf("provider %d (%T)", i+1, provider)
			a.safely(c, label, func() { loader.LoadConfig(c) })
		}
	}

	// 6. An override nobody consumed.
	for _, o := range opts.overrides {
		if !o.consumed && !o.optional {
			env.Record(config.Problem{
				Scope:  "overrides",
				Reason: fmt.Sprintf("an override for %s was never applied: nothing resolves a %s; check the type, and that its provider is registered", o.name, o.name),
			})
		}
	}

	// 7. Sealed: a problem met later is logged, not collected.
	a.env = env
	env.Seal()
	return env.Err()
}

// safely runs a step of the configure phase, turning a panic into a problem
// so one broken hook does not hide every other problem.
func (a *application) safely(c *ConfigContext, scope string, step func()) {
	defer func() {
		if recovered := recover(); recovered != nil {
			c.Problem(scope, fmt.Errorf("panicked while resolving configuration: %v", recovered))
		}
	}()
	step()
}

// expandProviders replaces each app.Lazy or app.When wrapper with what it
// builds, in place and in order, dropping a nil.
func (a *application) expandProviders(c *ConfigContext, providers []Provider) []Provider {
	expanded := make([]Provider, 0, len(providers))
	for i, provider := range providers {
		for depth := 0; ; depth++ {
			lazy, ok := provider.(*lazyProvider)
			if !ok {
				break
			}
			if depth > 16 {
				c.Problem("providers", fmt.Errorf("provider %d: app.Lazy builds app.Lazy more than 16 deep", i+1))
				provider = nil
				break
			}
			var built Provider
			if lazy.build != nil {
				a.safely(c, fmt.Sprintf("provider %d (app.Lazy)", i+1), func() { built = lazy.build(c) })
			}
			provider = built
		}
		if provider != nil && !isNilService(provider) {
			expanded = append(expanded, provider)
		}
	}
	return expanded
}

// registerConfig publishes a resolved configuration in the container, so
// app.Lookup[*cache.Config](a) and app.GetFrom[*cache.Config](ctx) find it.
func (a *application) registerConfig(key reflect.Type, value any) {
	a.serviceRegistry.mu.Lock()
	defer a.serviceRegistry.mu.Unlock()
	a.serviceRegistry.services[key] = registeredService{value: value, provider: "configure phase"}
}

// resolvedConfigs is what Configs returns.
func (a *application) resolvedConfigs() []any {
	_ = a.configure()
	return a.configs.all()
}

// Config returns the application's typed configuration, resolving it on
// first use. It is never nil: an application whose configuration has problems
// still has one, holding what could be read.
func (a *application) Config() *Config {
	if cfg := a.appConfig.Load(); cfg != nil {
		return cfg
	}
	_ = a.configure()
	return a.appConfig.Load()
}

// configLoaderOf is the ConfigLoader the configure phase runs for p: p
// itself when it implements LoadConfig — which then answers for whatever it
// wraps — or else the first ConfigLoader down its Unwrap chain.
func configLoaderOf(p Provider) ConfigLoader {
	for depth := 0; p != nil && depth <= 16; depth++ {
		if loader, ok := p.(ConfigLoader); ok {
			return loader
		}
		wrapper, ok := p.(Wrapper)
		if !ok {
			return nil
		}
		p = wrapper.Unwrap()
		if isNilService(p) {
			return nil
		}
	}
	return nil
}
