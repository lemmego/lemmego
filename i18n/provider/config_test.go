package provider_test

import (
	"errors"
	"net/http"
	"reflect"
	"testing"

	"lemmego.org/app"
	"lemmego.org/config"
	"lemmego.org/i18n/provider"
)

func TestConfigFromEnvDefaults(t *testing.T) {
	env := config.MapEnv(nil)
	cfg := provider.ConfigFromEnv(env)
	if err := env.Err(); err != nil {
		t.Fatal(err)
	}
	want := provider.Config{Supported: []string{"en"}, Path: "resources/lang", CookieName: "locale", CountryHeader: "CF-IPCountry"}
	if !reflect.DeepEqual(cfg, want) || !reflect.DeepEqual(cfg, provider.DefaultConfig()) {
		t.Errorf("config = %+v, want %+v", cfg, want)
	}
	if err := cfg.Validate(); err != nil {
		t.Errorf("Validate: %v", err)
	}
}

func TestConfigFromEnvReadsEveryVariable(t *testing.T) {
	env := config.MapEnv(map[string]string{
		"I18N_LOCALES": " fr, en ,", "I18N_PATH": "lang/", "I18N_COOKIE": "-", "I18N_QUERY_KEY": "lang", "I18N_COUNTRY_HEADER": "X-Country",
	})
	cfg := provider.ConfigFromEnv(env)
	if err := env.Err(); err != nil {
		t.Fatal(err)
	}
	want := provider.Config{Supported: []string{"fr", "en"}, Path: "lang", CookieName: "-", QueryKey: "lang", CountryHeader: "X-Country"}
	if !reflect.DeepEqual(cfg, want) {
		t.Errorf("config = %+v, want %+v", cfg, want)
	}
}

// A locale that is not one is a boot problem against I18N_LOCALES, before a
// catalogue is read.
func TestAnUnreadableLocaleIsABootProblem(t *testing.T) {
	a := app.Configure(app.WithEnv(map[string]string{"I18N_LOCALES": "en,not a locale!"}))
	a.WithProviders([]app.Provider{&provider.Provider{}})
	err := a.Boot()
	var problems config.Problems
	if !errors.As(err, &problems) || problems[0].Key != "I18N_LOCALES" {
		t.Fatalf("Boot() = %v, want an I18N_LOCALES problem", err)
	}
}

// defaults < env < Configure < overrides.
func TestConfigureHookPrecedence(t *testing.T) {
	var seen []string
	p := &provider.Provider{Catalog: testCatalog(t), Configure: func(cfg *provider.Config, _ *app.ConfigContext) {
		seen = cfg.Supported
		cfg.QueryKey = "lang"
		cfg.CookieName = "from-hook"
	}}
	a := app.Configure(
		app.WithEnv(map[string]string{"I18N_LOCALES": "fr,en", "I18N_QUERY_KEY": "", "I18N_COOKIE": "from-env"}),
		app.WithOverride(func(cfg *provider.Config) { cfg.CookieName = "from-override" }),
	)
	a.WithProviders([]app.Provider{p})
	if err := a.Boot(); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(seen, []string{"fr", "en"}) {
		t.Errorf("the hook saw %v, want I18N_LOCALES", seen)
	}
	cfg := app.Get[*provider.Config](a)
	if cfg.QueryKey != "lang" || cfg.CookieName != "from-override" {
		t.Errorf("resolved = %+v", cfg)
	}

	// And the middleware the application installed acts on it.
	_, response := drive(t, p, func(r *http.Request) { r.URL.RawQuery = "lang=fr" })
	if cookies := response.Cookies(); len(cookies) != 1 || cookies[0].Name != "from-override" {
		t.Errorf("cookies = %v, want the overridden name for the query's locale", cookies)
	}
}

// hidingWrapper calls the i18n provider's Provide and never forwards
// LoadConfig, so the configure phase never sees the provider.
type hidingWrapper struct{ inner *provider.Provider }

func (w *hidingWrapper) Provide(a *app.ProviderContext) error { return w.inner.Provide(a) }

// A provider the configure phase never saw used to run on the defaults —
// I18N_SUPPORTED and I18N_PATH ignored without a word. It fails the boot.
func TestAProviderHiddenFromTheConfigurePhaseFailsTheBoot(t *testing.T) {
	a := app.Configure(app.WithEnv(map[string]string{"I18N_SUPPORTED": "en,fr"}))
	a.WithProviders([]app.Provider{&hidingWrapper{inner: &provider.Provider{}}})
	if err := a.Boot(); !errors.Is(err, app.ErrConfigNotResolved) {
		t.Fatalf("Boot() = %v, want ErrConfigNotResolved", err)
	}
}
