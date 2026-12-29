package seo

import (
	"lemmego.org/app"
	"lemmego.org/config"
)

// Provider registers the site-wide defaults and, optionally, the sitemap
// routes.
//
//	&seo.Provider{
//	    Defaults: seo.Defaults{Locale: "en_US"},
//	    Sitemap:  &seo.Sitemap{Sources: []seo.Source{…}},
//	}
//
// The defaults start from the application's own configuration: BaseURL is
// APP_URL, SiteName is APP_NAME, and NoIndex is on everywhere but
// production. A non-empty field of Defaults replaces its default, and the
// Configure hook has the last word — the one way to turn NoIndex off outside
// production. The result is published as *seo.Defaults.
type Provider struct {
	Defaults Defaults
	Sitemap  *Sitemap

	// Configure changes the resolved defaults before they are published:
	//
	//	&seo.Provider{Configure: func(d *seo.Defaults, c *app.ConfigContext) {
	//	    d.TwitterSite = "@productshore"
	//	}}
	Configure func(d *Defaults, c *app.ConfigContext)

	// Sources builds the sitemap's sources once the container exists.
	//
	// A Source almost always needs a repository, and a repository needs a
	// connection — neither of which is available where a provider literal is
	// written, because LoadProviders runs before anything is registered. So
	// the sources are built here instead of assigned there.
	//
	// Assign Sitemap.Sources directly only for a source that needs nothing,
	// like a fixed list of static pages.
	Sources func(a app.App) []Source
}

var _ app.ConfigLoader = (*Provider)(nil)

// LoadConfig resolves the application's *seo.Defaults in the configure
// phase: the application's URL, name and environment, then the non-empty
// fields of Provider.Defaults, then the Configure hook.
func (p *Provider) LoadConfig(c *app.ConfigContext) {
	appCfg := c.App()
	app.ResolveConfig(c, "seo", func(*config.Env) Defaults {
		d := Defaults{BaseURL: appCfg.URL, SiteName: appCfg.Name, NoIndex: !appCfg.InProduction()}
		return d.merge(p.Defaults)
	}, p.Configure)
}

// merge returns d with every non-empty field of code over it.
func (d Defaults) merge(code Defaults) Defaults {
	if code.BaseURL != "" {
		d.BaseURL = code.BaseURL
	}
	if code.SiteName != "" {
		d.SiteName = code.SiteName
	}
	if code.TwitterSite != "" {
		d.TwitterSite = code.TwitterSite
	}
	if code.Locale != "" {
		d.Locale = code.Locale
	}
	if code.DefaultImage != "" {
		d.DefaultImage = code.DefaultImage
	}
	if code.NoIndex {
		d.NoIndex = true
	}
	if code.PerRequest != nil {
		d.PerRequest = code.PerRequest
	}
	return d
}

func (p *Provider) Provide(a *app.ProviderContext) error {
	if _, err := app.RequireConfig[Defaults](a, "seo"); err != nil {
		return err
	}
	if p.Sitemap != nil && p.Sources != nil {
		p.Sitemap.Sources = append(p.Sitemap.Sources, p.Sources(a)...)
	}
	return nil
}

func (p *Provider) AddRoutes() app.RouteCallback {
	return func(a app.App) {
		if p.Sitemap != nil {
			p.Sitemap.Routes(a)
		}
	}
}
