package provider_test

import (
	"errors"
	"testing"

	"lemmego.org/app"
	"lemmego.org/config"
	sessionprovider "lemmego.org/providers/session"
	"lemmego.org/tenancy/provider"
)

// A session cookie on a parent domain is sent to every tenant subdomain. It
// is refused as a configuration problem — reported with the rest, before a
// connection is opened — rather than halfway through boot.
func TestASessionDomainIsAConfigurationProblem(t *testing.T) {
	a := app.Configure(
		app.WithEnv(map[string]string{"SESSION_DRIVER": "memory", "SESSION_DOMAIN": ".example.test"}),
		app.WithProviders([]app.Provider{&sessionprovider.Provider{}, &provider.Provider{}}),
	)
	err := a.Boot()
	var problems config.Problems
	if !errors.As(err, &problems) {
		t.Fatalf("Boot() = %v, want configuration problems", err)
	}
	for _, p := range problems {
		if p.Key == "SESSION_DOMAIN" && p.Value == ".example.test" && p.Scope == "tenancy" {
			return
		}
	}
	t.Fatalf("problems = %v, want SESSION_DOMAIN refused for tenancy", problems)
}

// tenantWrapper is how an application usually registers tenancy: a provider
// of its own that fills the tenancy provider's fields in Provide.
type tenantWrapper struct{ inner *provider.Provider }

func (w *tenantWrapper) Provide(a *app.ProviderContext) error { return w.inner.Provide(a) }
func (w *tenantWrapper) Unwrap() app.Provider                 { return w.inner }

// Behind a wrapper that implements Unwrap, the session domain is still
// refused in the configure phase.
func TestASessionDomainIsAProblemBehindAWrapper(t *testing.T) {
	a := app.Configure(
		app.WithEnv(map[string]string{"SESSION_DRIVER": "memory", "SESSION_DOMAIN": ".example.test"}),
		app.WithProviders([]app.Provider{&sessionprovider.Provider{}, &tenantWrapper{inner: &provider.Provider{}}}),
	)
	var problems config.Problems
	if err := a.Boot(); !errors.As(err, &problems) {
		t.Fatalf("Boot() = %v, want configuration problems", err)
	}
	for _, p := range problems {
		if p.Key == "SESSION_DOMAIN" && p.Scope == "tenancy" {
			return
		}
	}
	t.Fatalf("problems = %v, want SESSION_DOMAIN refused for tenancy", problems)
}
