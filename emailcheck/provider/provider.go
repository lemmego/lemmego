// Package provider wires an [emailcheck.Checker] into a lemmego application,
// configured from EMAILCHECK_*.
//
// It lives in a subpackage so that the root package stays free of the
// framework: emailcheck imports the standard library, golang.org/x/net/idna
// and lemmego.org/ctxkey, and a test asserts it.
//
// List it with the application's providers:
//
//	&emailcheckprovider.Provider{}
//
// and the rules find its Checker on every context the application hands out
// — a request's, a job's, a command's — with no argument naming it:
//
//	v.Field("email", i.Email).Required().Email().
//	    Check(emailcheck.NotDisposable(c)).
//	    Check(emailcheck.ReceivesMail(c))
package provider

import (
	"lemmego.org/app"
	"lemmego.org/emailcheck"
)

// Provider builds the application's Checker from *provider.Config, registers
// it in the container and makes it the Checker of every context the
// application hands out. Without it the rules use emailcheck.Default, which
// reads no configuration.
type Provider struct {
	// Configure changes the configuration after it is read from
	// EMAILCHECK_* and before it is validated. What it sets beats the
	// environment:
	//
	//	&emailcheckprovider.Provider{Configure: func(cfg *emailcheckprovider.Config, _ *app.ConfigContext) {
	//	    cfg.Allow = append(cfg.Allow, "partner.example")
	//	}}
	Configure func(cfg *Config, c *app.ConfigContext)

	// Resolver answers the DNS lookups. Nil means the system resolver. A
	// test that boots the application sets a fake one here, or turns the
	// lookups off with EMAILCHECK_DNS=false.
	Resolver emailcheck.Resolver
}

var _ app.Provider = (*Provider)(nil)

// LoadConfig resolves the application's *provider.Config in the configure
// phase.
func (p *Provider) LoadConfig(c *app.ConfigContext) {
	app.ResolveConfig(c, "emailcheck", ConfigFromEnv, p.Configure)
}

// Provide builds the Checker. Nothing is loaded or looked up here: the
// disposable list is built on the first lookup that needs it.
func (p *Provider) Provide(a *app.ProviderContext) error {
	cfg, err := app.RequireConfig[Config](a, "emailcheck")
	if err != nil {
		return err
	}
	checker := emailcheck.New(cfg.Options(p.Resolver))
	if err := a.Register(checker); err != nil {
		return err
	}
	return a.SetContextValue(emailcheck.ContextEntry(checker))
}

// Provides declares what the provider registers, so a provider of yours that
// resolves the Checker in its own Provide starts after it.
func (p *Provider) Provides() []app.Key {
	return []app.Key{app.KeyOf[*emailcheck.Checker]()}
}

// Get returns the application's Checker, and whether the provider registered
// one.
func Get(a app.App) (*emailcheck.Checker, bool) { return app.Lookup[*emailcheck.Checker](a) }
