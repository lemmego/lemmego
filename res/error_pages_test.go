package res_test

import (
	"os"
	"path/filepath"
	"testing"

	"lemmego.org/app"
	"lemmego.org/apptest"
	"lemmego.org/res"
)

// errorPagesApp serves /missing (app.ErrNotFound), /forbidden
// (app.ErrForbidden) and /broken (a plain error), with a 404 page and a 500
// page loaded and no error map.
func errorPagesApp(t *testing.T, opts ...apptest.Option) *apptest.App {
	t.Helper()
	dir := t.TempDir()
	for name, body := range map[string]string{
		"404.page.gohtml": `<h1>{{ .title }}</h1><p>{{ .message }}</p><p>page {{ .status }}</p>`,
		"500.page.gohtml": `<h1>{{ .title }}</h1><p>{{ .message }}</p>`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := res.LoadTemplates(dir); err != nil {
		t.Fatal(err)
	}
	return apptest.New(t, append([]apptest.Option{
		apptest.WithEnv(map[string]string{"APP_ENV": "production"}),
		apptest.WithRoutes(func(a app.App) {
			a.Router().Get("/missing", func(app.Context) error { return app.ErrNotFound })
			a.Router().Get("/forbidden", func(app.Context) error { return app.ErrForbidden })
			a.Router().Get("/broken", func(app.Context) error { return os.ErrClosed })
		}),
	}, opts...)...)
}

// With no error map, a browser gets the status's page from templates/.
func TestABrowserGetsTheStatusPageWithNoErrorMap(t *testing.T) {
	a := errorPagesApp(t)
	a.Get("/missing").Header("Accept", "text/html,*/*;q=0.8").Send().
		AssertStatus(404).AssertSee("<h1>404</h1>").AssertSee("<p>Not Found</p>").AssertSee("page 404")
	// In production a plain error is the 500 page, and says nothing more.
	a.Get("/broken").Header("Accept", "text/html").Send().
		AssertStatus(500).AssertSee("<h1>500</h1>").AssertSee("Internal Server Error").AssertDontSee("file already closed")
}

// A status with no page is answered in plain text, as before.
func TestAStatusWithNoPageIsPlainText(t *testing.T) {
	errorPagesApp(t).Get("/forbidden").Header("Accept", "text/html").Send().
		AssertStatus(403).AssertSee("Forbidden").AssertDontSee("<h1>")
}

// A JSON client gets the message as JSON.
func TestAJSONClientGetsTheMessage(t *testing.T) {
	errorPagesApp(t).Get("/missing").Header("Accept", "application/json").Send().
		AssertStatus(404).AssertJSONPath("message", "Not Found")
}

// An Inertia request is redirected back, because its client accepts only a
// page or a redirect.
func TestAnInertiaRequestIsRedirectedBack(t *testing.T) {
	errorPagesApp(t).Get("/missing").Header("X-Inertia", "true").Header("Referer", "/notes").Send().
		AssertStatus(303).AssertRedirect("/notes")
}

// An entry in the error map still answers its error.
func TestTheErrorMapOverridesTheBuiltInAnswer(t *testing.T) {
	a := errorPagesApp(t, apptest.WithErrMap(app.ErrMap{
		app.ErrNotFound: func(c app.Context) error { return c.SetStatus(410).JSON(app.M{"gone": true}) },
	}))
	a.Get("/missing").Header("Accept", "text/html").Send().AssertStatus(410).AssertSee(`"gone":true`)
}

// A path no route matches gets the 404 page too, as before when the
// project's own error map answered it.
func TestAnUnmatchedPathGetsThe404Page(t *testing.T) {
	a := errorPagesApp(t)
	a.Get("/no/such/page").Header("Accept", "text/html").Send().AssertStatus(404).AssertSee("<h1>404</h1>")
	a.Get("/no/such/page").Header("Accept", "application/json").Send().AssertStatus(404).AssertJSONPath("message", "Not Found")
}
