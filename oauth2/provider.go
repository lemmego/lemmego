package oauth2

import (
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"

	"lemmego.org/app"
	"lemmego.org/config"
	"lemmego.org/db"
)

// Provider wires the OAuth2 authorization server into the application
// lifecycle.
type Provider struct {
	// Configure changes the configuration after it is read from OAUTH_*
	// (with the issuer falling back to APP_URL) and before it is validated.
	// It sees every field, so setting one leaves the rest — PKCE and refresh
	// rotation included — as the environment and the defaults had them:
	//
	//	&oauth2.Provider{Configure: func(cfg *oauth2.Config, c *app.ConfigContext) {
	//	    cfg.Scopes = map[string]string{"read": "Read your notes"}
	//	}}
	Configure func(cfg *Config, c *app.ConfigContext)

	// Store overrides where protocol state is kept. Left nil, the provider
	// builds a SQL store over the application's database connection.
	Store Store

	// ConsentView replaces the built-in consent screen. The default is one
	// self-contained HTML document with no external assets, which is what
	// lets it work whether the project renders with Go templates, Templ or
	// Inertia. Replace it to match the application's own design — an Inertia
	// project must, since its pages are components in a JavaScript bundle
	// this package knows nothing about.
	ConsentView ConsentView

	// DeviceView replaces the device verification screens.
	DeviceView DeviceView

	// ClientsView replaces the client management page.
	ClientsView ClientsView

	// ResourceOwner identifies who is granting consent, overriding the
	// default that reads the auth package's user. Return false to send the
	// visitor to the login route.
	ResourceOwner func(c app.Context) (string, bool)

	// Owner identifies who is granting consent, and takes precedence over
	// ResourceOwner. Return ErrLoginRequired to send the visitor to the
	// login route. Any other error refuses with 403 rather than a login
	// redirect: the visitor is signed in but may not authorize here — a
	// member of another tenant, say — and sending them to sign in again
	// would loop.
	Owner func(c app.Context) (string, error)

	// ConsentPage renders the consent screen through the application, in
	// place of ConsentView — with Inertia, say, which writes its own
	// response. The page posts the decision to data.FormAction with
	// _oauth_nonce set to data.Nonce, decision set to approve or deny, and
	// the framework's CSRF token.
	ConsentPage func(c app.Context, data ConsentData) error

	// Issuer makes the issuer a property of each request rather than of the
	// configuration — one authorization server per tenant host, say. Left
	// nil, every request is served as the configured issuer. A request it
	// returns false for gets 404 from every endpoint this package mounts.
	Issuer IssuerResolver

	// Resource turns the RFC 8707 resource a client names into the audience
	// of the token it receives, or refuses it. Left nil, a client may name
	// any URL on the issuer's own origin, and naming none gets the
	// configured audience as before. See ResourceResolver.
	Resource ResourceResolver

	// ClientIP identifies the caller for the registration endpoint's per-IP
	// rate limit. Left nil, it is ratelimit.ClientIPFromRequest: the
	// connection's address, or the forwarded one once the application has
	// trusted its proxies with ratelimit.TrustProxies — so an application
	// that has done that needs no hook here.
	ClientIP func(r *http.Request) string

	mu       sync.RWMutex
	resolved *Config
	store    Store
	server   *Server

	// migrationPath is the application's MIGRATION_PATH, kept for
	// AddPublishables, which runs after Provide and is handed nothing.
	migrationPath string
}

var (
	_ app.Provider            = (*Provider)(nil)
	_ app.PublishableProvider = (*Provider)(nil)
	_ app.ConfigLoader        = (*Provider)(nil)
)

// LoadConfig resolves the application's *oauth2.Config in the configure
// phase: OAUTH_* over the defaults, the issuer falling back to the
// application's URL, then the Configure hook.
func (p *Provider) LoadConfig(c *app.ConfigContext) {
	appURL := c.App().URL
	resolved := app.ResolveConfig(c, "oauth2", func(env *config.Env) Config {
		cfg := ConfigFromEnv(env)
		if cfg.Issuer == "" {
			// The iss claim of every token. A wrong issuer breaks every
			// consumer and is invisible until somebody integrates, so it
			// comes from the one setting that already has to be right.
			cfg.Issuer = appURL
		}
		return cfg
	}, p.Configure)
	resolved.KeysPath = c.App().Path(resolved.KeysPath)
}

// Provide resolves configuration, opens the store and builds the server.
func (p *Provider) Provide(a *app.ProviderContext) error {
	p.mu.Lock()
	p.migrationPath = a.Config().Paths.MigrationPath
	p.mu.Unlock()

	cfg, err := app.RequireConfig[Config](a, "oauth2")
	if err != nil {
		return err
	}

	// A wrong issuer breaks every consumer of a token and is invisible until
	// somebody integrates against it, so say so at boot rather than leaving
	// it to be discovered later.
	//
	// With an IssuerResolver the configured issuer is only a fallback, so an
	// empty one is not a mistake.
	if a.InProduction() && p.Issuer == nil {
		if cfg.Issuer == "" {
			slog.Error("oauth: no issuer is configured; every token will carry an empty iss claim. " +
				"Set OAUTH_ISSUER or APP_URL to this application's public URL")
		} else if isLocalIssuer(cfg.Issuer) {
			slog.Error("oauth: the issuer points at localhost in production, so tokens will not "+
				"validate anywhere else", "issuer", cfg.Issuer)
		}
	}

	store, err := p.resolveStore(a, cfg)
	if err != nil {
		return err
	}

	server, err := NewServer(cfg, store, a, p.serverOptions()...)
	if err != nil {
		return err
	}

	p.mu.Lock()
	p.resolved, p.store, p.server = cfg, store, server
	p.mu.Unlock()

	if err := a.Register(store); err != nil {
		return err
	}
	if err := a.Register(server); err != nil {
		return err
	}
	// The provider itself too, so a route definition reaches ProtectWith and
	// ProtectedResourceHandler through Get without the application keeping
	// its own reference to the value it listed in LoadProviders.
	if err := a.Register(p); err != nil {
		return err
	}
	return nil
}

// Get returns the application's OAuth2 provider, once it has booted, so route
// definitions can protect themselves with it:
//
//	if oauth, ok := oauth2.Get(a); ok {
//	    r.Post("/api/things", oauth.Protect("things:write"), handlers.CreateThing)
//	}
//
// The built *Server, *Config and Store are registered too, and resolve with
// app.Lookup.
func Get(a app.App) (*Provider, bool) { return app.Lookup[*Provider](a) }

// serverOptions carries the provider's hooks into the server, which is where
// the protocol code that consults them lives.
func (p *Provider) serverOptions() []ServerOption {
	var opts []ServerOption
	if p.Issuer != nil {
		opts = append(opts, WithIssuerResolver(p.Issuer))
	}
	if p.Resource != nil {
		opts = append(opts, WithResourceResolver(p.Resource))
	}
	if p.ClientIP != nil {
		opts = append(opts, WithClientIP(p.ClientIP))
	}
	return opts
}

func (p *Provider) resolveStore(a app.App, cfg *Config) (Store, error) {
	if p.Store != nil {
		return p.Store, nil
	}
	if store, ok := app.Lookup[Store](a); ok && store != nil {
		return store, nil
	}

	conn, ok := db.Resolve(a)
	if !ok {
		return nil, errNoDatabase
	}
	return NewSQLStore(conn, WithTablePrefix(cfg.TablePrefix))
}

// errNoDatabase has to be self-sufficient: registerProviders turns a Provide
// error into a panic, which prints a goroutine dump, so the actionable part
// goes first and the reader should not need to look anything up.
var errNoDatabase = fmt.Errorf(`oauth2: this application has no database, and an OAuth2 server cannot run without one.

Clients, authorization codes, refresh tokens and the revocation list are all
persisted, so there is nothing sensible to fall back to.

To use OAuth2:
  1. set DB_CONNECTION and DB_DRIVER (and DB_HOST, DB_DATABASE…) in .env
  2. add a connector to bootstrap/providers.go, above &oauth2.Provider{}:
     &ormconnector.Provider{} | &gormconnector.Provider{} | &bunconnector.Provider{}
  3. lemmego publish --tags=oauth2-migrations && go build ./... && lemmego run migrate up

Or supply storage yourself: &oauth2.Provider{Store: myStore}`)

func isLocalIssuer(issuer string) bool {
	lowered := strings.ToLower(issuer)
	for _, marker := range []string{"localhost", "127.0.0.1", "[::1]", "0.0.0.0"} {
		if strings.Contains(lowered, marker) {
			return true
		}
	}
	return false
}

// Server returns the built server, once Provide has run.
func (p *Provider) Server() *Server {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.server
}

// Needs orders the OAuth2 server after the database connector, whose
// connection its default store keeps clients and tokens on. Optional,
// because a Store of the application's own needs none; without either the
// boot fails, saying so.
func (p *Provider) Needs() []app.Key {
	return []app.Key{app.KeyOf[db.Connection]().Optional()}
}
