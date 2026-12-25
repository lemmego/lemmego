package provider_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"lemmego.org/app"
	"lemmego.org/i18n"
	"lemmego.org/i18n/provider"
)

// c.T().Choice picks the plural form for the request's locale through the
// application's catalogue, with the count bound to :count — the plural
// that needed i18nprovider.From(c) before.
func TestChoiceOnTheRequestTranslatorPicksThePluralForm(t *testing.T) {
	cat, err := i18n.NewCatalog("en", "fr")
	if err != nil {
		t.Fatal(err)
	}
	if err := cat.AddMessages("en", map[string]any{
		"posts.count": map[string]string{"one": ":count post", "other": ":count posts"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := cat.AddMessages("fr", map[string]any{
		"posts.count": map[string]string{"one": ":count article", "other": ":count articles"},
	}); err != nil {
		t.Fatal(err)
	}
	p := &provider.Provider{Catalog: cat}
	a := app.Configure(app.WithSharedProcess())
	a.WithProviders([]app.Provider{p})
	a.WithRoutes([]app.RouteCallback{func(a app.App) {
		a.Router().Get("/posts", func(c app.Context) error {
			return c.Text([]byte(strings.Join([]string{
				c.T().Choice("posts.count", 0),
				c.T().Choice("posts.count", 1),
				c.T().Choice("posts.count", 3),
			}, "|")))
		})
	}})
	handler := a.Handler()
	t.Cleanup(func() { _ = a.Shutdown(context.Background()) })

	for lang, want := range map[string]string{
		"en": "0 posts|1 post|3 posts",
		"fr": "0 article|1 article|3 articles",
	} {
		r := httptest.NewRequest(http.MethodGet, "/posts", nil)
		r.Header.Set("Accept-Language", lang)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if got := w.Body.String(); got != want {
			t.Errorf("%s: %q, want %q", lang, got, want)
		}
	}
}
