package seo

import (
	"errors"
	"testing"

	"lemmego.org/app"
)

func resolveDefaults(t *testing.T, env map[string]string, p *Provider, opts ...app.OptFunc) *Defaults {
	t.Helper()
	a := app.Configure(append([]app.OptFunc{app.WithEnv(env)}, opts...)...)
	a.WithProviders([]app.Provider{p})
	if err := a.Boot(); err != nil {
		t.Fatal(err)
	}
	return app.Get[*Defaults](a)
}

// The defaults come from the application: its URL, its name, and noindex
// everywhere but production — a staging deploy indexed alongside production
// splits its own ranking, and nobody notices for months.
func TestDefaultsComeFromTheApplication(t *testing.T) {
	d := resolveDefaults(t, map[string]string{"APP_URL": "https://productshore.test", "APP_NAME": "Productshore", "APP_ENV": "staging"}, &Provider{})
	if d.BaseURL != "https://productshore.test" || d.SiteName != "Productshore" || !d.NoIndex {
		t.Errorf("defaults = %+v", d)
	}
	d = resolveDefaults(t, map[string]string{"APP_ENV": "production"}, &Provider{})
	if d.NoIndex {
		t.Error("production is noindex")
	}
}

// app < Provider.Defaults < Configure < overrides.
func TestCodeAndHooksWinOverTheApplication(t *testing.T) {
	var seen Defaults
	d := resolveDefaults(t, map[string]string{"APP_URL": "https://productshore.test", "APP_NAME": "Productshore", "APP_ENV": "development"},
		&Provider{
			Defaults: Defaults{SiteName: "Shore", Locale: "en_US"},
			Configure: func(d *Defaults, _ *app.ConfigContext) {
				seen = *d
				d.NoIndex = false
				d.TwitterSite = "@hook"
			},
		},
		app.WithOverride(func(d *Defaults) { d.TwitterSite = "@override" }),
	)
	if seen.SiteName != "Shore" || seen.Locale != "en_US" || seen.BaseURL != "https://productshore.test" || !seen.NoIndex {
		t.Errorf("the hook saw %+v", seen)
	}
	if d.NoIndex || d.TwitterSite != "@override" || d.SiteName != "Shore" {
		t.Errorf("resolved = %+v", d)
	}
}

type hidingWrapper struct{ inner *Provider }

func (w *hidingWrapper) Provide(a *app.ProviderContext) error { return w.inner.Provide(a) }

// A provider the configure phase never saw used to boot with no *Defaults
// registered, and every page then rendered without the application's URL or
// name. It fails the boot.
func TestAProviderHiddenFromTheConfigurePhaseFailsTheBoot(t *testing.T) {
	a := app.Configure()
	a.WithProviders([]app.Provider{&hidingWrapper{inner: &Provider{}}})
	if err := a.Boot(); !errors.Is(err, app.ErrConfigNotResolved) {
		t.Fatalf("Boot() = %v, want ErrConfigNotResolved", err)
	}
}
