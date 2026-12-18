package authz

import (
	"lemmego.org/app"
	i18nprovider "lemmego.org/i18n/provider"
)

// Provider registers the application's rules.
//
//	&authz.Provider{Policies: policies.Register}
//
// Policies is called once, at boot, with the registry — so every rule in the
// application is reachable from one function and the set of them is
// reviewable in one place.
var (
	_ app.Provider            = (*Provider)(nil)
	_ app.PublishableProvider = (*Provider)(nil)
)

type Provider struct {
	Policies func(r *Registry)

	// langPath is the application's catalogue directory, for
	// AddPublishables, which runs after Provide and is handed nothing.
	langPath string
}

func (p *Provider) Provide(a *app.ProviderContext) error {
	// The catalogue the i18n provider reads, I18N_PATH: an override
	// published anywhere else is a file nothing reads.
	if cfg, ok := app.Lookup[*i18nprovider.Config](a); ok && cfg.Path != "" {
		p.langPath = cfg.Path
	}
	registry := NewRegistry()
	if p.Policies != nil {
		p.Policies(registry)
	}
	if err := a.Register(registry); err != nil {
		return err
	}
	return nil
}
