package inertia

import (
	"net/url"
	"strconv"

	"lemmego.org/config"
)

// Config is how the application renders Inertia pages. The provider resolves
// it in the configure phase from INERTIA_* and publishes it as
// *inertia.Config.
type Config struct {
	// SSR renders pages on the server: INERTIA_SSR, default on. Off for the
	// afternoon you want to work on a page without a renderer in the way.
	SSR bool

	// SSRURL pins renders to a particular renderer, overriding what Options
	// said and what the Vite hot file advertises: INERTIA_SSR_URL. It does
	// not turn rendering on; SSR decides that. See EnvSSRURL.
	SSRURL string

	// SSRPort is the port of the standalone renderer on this machine, where
	// renders go when SSRURL is empty and no Vite dev server has published
	// itself: INERTIA_SSR_PORT, default 13714. SSRURL, when set, wins. See
	// EnvSSRPort.
	SSRPort int

	// DevTools records requests for the Inertia DevTools extension:
	// INERTIA_DEVTOOLS_ENABLED, default on unless APP_ENV is production or
	// test.
	DevTools bool

	// StrictSSR makes a failed server-side render a 500 rather than a
	// client-rendered fallback: on outside production, where a fallback is a
	// bug to see, and off in production, where it is a degraded page and a
	// loud log. apptest turns it off for a test unless the test asks for it.
	StrictSSR bool

	// RootTemplate is the root HTML template, default
	// resources/views/root.html.
	RootTemplate string

	// AllowHotFile lets a production application boot while a Vite hot file
	// (public/hot) exists. Off, which is what a deployed application wants:
	// a stale hot file points every asset and the renderer at a dev server
	// that is not running, so it is refused at boot with
	// ErrHotFileInProduction. Not read from the environment.
	//
	// apptest turns it on for every App, because a test's APP_ENV=production
	// describes the behaviour under test rather than a deploy, and the
	// developer's own `npm run dev` writes public/hot while it runs.
	AllowHotFile bool
}

// DefaultConfig is the configuration of an application in development.
func DefaultConfig() Config { return defaultsFor("development") }

func defaultsFor(appEnv string) Config {
	return Config{
		SSR:          true,
		SSRPort:      DefaultSSRPort,
		DevTools:     isDevelopmentEnv(appEnv),
		StrictSSR:    ssrStrictFromEnv(appEnv),
		RootTemplate: InertiaRootTemplatePath,
	}
}

// ConfigFromEnv reads INERTIA_SSR, INERTIA_SSR_URL, INERTIA_SSR_PORT and
// INERTIA_DEVTOOLS_ENABLED over the defaults for APP_ENV. The provider reads
// the same variables over the defaults for the application's own APP_ENV.
func ConfigFromEnv(env *config.Env) Config {
	return configFromEnv(env, env.String("APP_ENV", "development"))
}

func configFromEnv(env *config.Env, appEnv string) Config {
	cfg := defaultsFor(appEnv)
	cfg.SSR = env.Bool(EnvSSR, cfg.SSR)
	cfg.SSRURL = env.String(EnvSSRURL, cfg.SSRURL)
	cfg.SSRPort = env.Int(EnvSSRPort, cfg.SSRPort)
	cfg.DevTools = env.Bool(EnvDevTools, cfg.DevTools)
	return cfg
}

// Validate reports a configuration the provider cannot build pages from.
func (c *Config) Validate() error {
	var problems config.Problems
	if c.RootTemplate == "" {
		problems = append(problems, config.Problem{Reason: "inertia needs a root template; Config.RootTemplate is empty"})
	}
	if c.SSRURL != "" {
		if u, err := url.Parse(c.SSRURL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			problems = append(problems, config.Problem{Key: EnvSSRURL, Value: c.SSRURL,
				Reason: `not an absolute http(s) URL; use, for example, "http://127.0.0.1:13714"`})
		}
	}
	if c.SSRPort < 1 || c.SSRPort > 65535 {
		problems = append(problems, config.Problem{Key: EnvSSRPort, Value: strconv.Itoa(c.SSRPort),
			Reason: "not a port from 1 to 65535"})
	}
	if len(problems) == 0 {
		return nil
	}
	return problems
}
