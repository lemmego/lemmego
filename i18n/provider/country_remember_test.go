package provider_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"lemmego.org/app"
	"lemmego.org/config"
	"lemmego.org/i18n"
	"lemmego.org/i18n/provider"
)

var countries = map[string]string{"DE": "de", "FR": "fr", "JP": "ja"}

// A visitor who never chose a language gets their country's, from the
// geolocating proxy's header, before their browser's.
func TestTheCountryHeaderBeatsAcceptLanguage(t *testing.T) {
	p := &provider.Provider{Catalog: testCatalog(t), CountryLocales: countries}
	got, _ := drive(t, p, func(r *http.Request) {
		r.Header.Set("Accept-Language", "fr")
		r.Header.Set("CF-IPCountry", "de")
	})
	if got != "Hallo" {
		t.Errorf("got %q, want the country's German", got)
	}
}

// A chosen language is a stronger statement than where somebody is.
func TestTheCookieBeatsTheCountry(t *testing.T) {
	p := &provider.Provider{Catalog: testCatalog(t), CountryLocales: countries}
	got, _ := drive(t, p, func(r *http.Request) {
		r.Header.Set("CF-IPCountry", "DE")
		r.AddCookie(&http.Cookie{Name: "locale", Value: "fr"})
	})
	if got != "Bonjour" {
		t.Errorf("got %q, want the cookie's French", got)
	}
}

// A country mapped to an unsupported locale, or not mapped at all, falls
// through to the browser's language.
func TestAnUnusableCountryFallsThroughToAcceptLanguage(t *testing.T) {
	p := &provider.Provider{Catalog: testCatalog(t), CountryLocales: countries}
	for _, country := range []string{"JP", "BR"} {
		got, _ := drive(t, p, func(r *http.Request) {
			r.Header.Set("Accept-Language", "fr")
			r.Header.Set("CF-IPCountry", country)
		})
		if got != "Bonjour" {
			t.Errorf("country %s: got %q, want Accept-Language's French", country, got)
		}
	}
}

func TestTheCountryHeaderCanBeRenamed(t *testing.T) {
	p := configured(t, &provider.Provider{Catalog: testCatalog(t), CountryLocales: countries}, map[string]string{"I18N_COUNTRY_HEADER": "X-Country"})
	got, _ := drive(t, p, func(r *http.Request) {
		r.Header.Set("CF-IPCountry", "FR")
		r.Header.Set("X-Country", "DE")
	})
	if got != "Hallo" {
		t.Errorf("got %q, want the renamed header's German", got)
	}
}

func TestWithoutCountryLocalesTheHeaderIsIgnored(t *testing.T) {
	p := &provider.Provider{Catalog: testCatalog(t)}
	got, _ := drive(t, p, func(r *http.Request) {
		r.Header.Set("CF-IPCountry", "DE")
	})
	if got != "Hello" {
		t.Errorf("got %q, want the default English", got)
	}
}

// remember serves one request whose handler translates something — as a
// shared prop does — and then calls the package-level Remember.
func remember(t *testing.T, providers []app.Provider, locale string) (error, *http.Response) {
	t.Helper()
	var rememberErr error
	a := app.Configure().WithConfig(config.M{"app": config.M{"name": "i18n-test", "env": "test"}}).
		WithProviders(providers).
		WithRoutes([]app.RouteCallback{func(a app.App) {
			a.Router().Post("/locale", func(c app.Context) error {
				if len(providers) > 0 {
					_ = c.T().Get("page.hello")
				}
				rememberErr = provider.Remember(c, locale)
				return nil
			})
		}})
	w := httptest.NewRecorder()
	a.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/locale", nil))
	return rememberErr, w.Result()
}

func localeCookie(response *http.Response) string {
	for _, cookie := range response.Cookies() {
		if cookie.Name == "locale" {
			return cookie.Value
		}
	}
	return ""
}

// A language picker's handler reaches the registered provider, and the choice
// is remembered even though this request has already been translated: it is
// for the requests after this one.
func TestRememberWritesTheCookieAfterTheRequestWasTranslated(t *testing.T) {
	err, response := remember(t, []app.Provider{&provider.Provider{Catalog: testCatalog(t)}}, "FR")
	if err != nil {
		t.Fatalf("Remember: %v", err)
	}
	if got := localeCookie(response); got != "fr" {
		t.Fatalf("locale cookie = %q, want the canonical fr", got)
	}
}

func TestRememberRefusesAnUnsupportedLocale(t *testing.T) {
	err, response := remember(t, []app.Provider{&provider.Provider{Catalog: testCatalog(t)}}, "ja")
	var unsupported *i18n.UnsupportedLocaleError
	if !errors.As(err, &unsupported) {
		t.Fatalf("err = %v, want *i18n.UnsupportedLocaleError", err)
	}
	if got := localeCookie(response); got != "" {
		t.Fatalf("locale cookie = %q for a refused locale", got)
	}
}

func TestRememberWithoutAProviderIsAnError(t *testing.T) {
	if err, _ := remember(t, nil, "fr"); err == nil {
		t.Fatal("Remember with no i18n provider returned nil")
	}
}
