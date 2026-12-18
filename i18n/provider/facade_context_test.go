package provider_test

import (
	"context"
	"testing"

	"lemmego.org/app"
	"lemmego.org/i18n"
	"lemmego.org/i18n/provider"
)

// i18n.FromContext finds the catalogue of the application a context belongs
// to, so two applications in one process — two tests in parallel — each
// translate with their own, and one sharing its process does not replace
// the process default.
func TestFromContextUsesTheCatalogueOfTheContextsApplication(t *testing.T) {
	previous := i18n.Default()
	i18n.SetDefault(nil)
	t.Cleanup(func() { i18n.SetDefault(previous) })

	boot := func(greeting string) app.AppEngine {
		cat, err := i18n.NewCatalog("en")
		if err != nil {
			t.Fatal(err)
		}
		if err := cat.AddMessages("en", map[string]any{"page.hello": greeting}); err != nil {
			t.Fatal(err)
		}
		a := app.Configure(app.WithSharedProcess())
		a.WithProviders([]app.Provider{&provider.Provider{Catalog: cat}})
		if err := a.Boot(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = a.Shutdown(context.Background()) })
		return a
	}
	one, two := boot("one"), boot("two")

	for a, want := range map[app.App]string{one: "one", two: "two"} {
		if got := i18n.FromContext(app.ContextWithApp(context.Background(), a)).Get("page.hello"); got != want {
			t.Errorf("FromContext(application %q).Get = %q", want, got)
		}
	}
	if got := i18n.FromContext(context.Background()).Get("page.hello"); got != "one" {
		t.Errorf("a context with no application translated %q, want the first application's default %q", got, "one")
	}
	if got := i18n.FromContext(app.ContextWithApp(context.Background(), app.Configure())).Get("page.hello"); got != "page.hello" {
		t.Errorf("an application with no catalogue translated %q, want the key, not another application's message", got)
	}
}
