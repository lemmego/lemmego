package i18ninertia_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"lemmego.org/app"
	"lemmego.org/apptest"
	"lemmego.org/i18n/i18ninertia"
	i18nprovider "lemmego.org/i18n/provider"
	"lemmego.org/inertia"
)

// rootTemplates are the ways a root template prints the datum: the method
// this package documents, the datum on its own as an application that
// overrides it with a string writes it, and the same behind with and or.
var rootTemplates = map[string]string{
	"method":  `<html lang="{{ .htmlLang.Lang }}" dir="{{ .htmlLang.Dir }}"><body>{{ .inertia }}</body></html>`,
	"datum":   `<html lang="{{ .htmlLang }}"><body>{{ .inertia }}</body></html>`,
	"with":    `<html lang="{{ with .htmlLang }}{{ . }}{{ else }}en{{ end }}"><body>{{ .inertia }}</body></html>`,
	"or":      `<html lang="{{ or .htmlLang "en" }}"><body>{{ .inertia }}</body></html>`,
	"printf":  `<html lang="{{ printf "%v" .htmlLang }}"><body>{{ .inertia }}</body></html>`,
	"println": `<html lang="{{ print .htmlLang }}"><body>{{ .inertia }}</body></html>`,
}

var htmlLang = regexp.MustCompile(`<html lang="([^"]*)"`)

// serve boots an application rendering root, with i18n's provider and this
// package's, and answers "/page" with an Inertia page.
func serve(t *testing.T, root string) *apptest.App {
	t.Helper()
	return boot(t, root, &i18ninertia.Provider{})
}

// boot is serve with the providers after i18n's named by the caller.
func boot(t *testing.T, root string, after ...app.Provider) *apptest.App {
	t.Helper()
	return bootWith(t, root, `{}`, after...)
}

// bootWith is boot with a Vite manifest.
func bootWith(t *testing.T, root, manifest string, after ...app.Provider) *apptest.App {
	t.Helper()
	dir := t.TempDir()
	write := func(name, content string) {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", "module example.com/app\n")
	write("resources/views/root.html", root)
	write("public/build/manifest.json", manifest)

	return apptest.New(t,
		apptest.WithProjectRoot(dir),
		apptest.WithEnv(map[string]string{"INERTIA_SSR": "false"}),
		apptest.WithProviders(append([]app.Provider{
			&inertia.Provider{},
			&i18nprovider.Provider{Catalog: catalog(t)},
		}, after...)...),
		apptest.WithRoutes(func(a app.App) {
			a.Router().Get("/page", func(c app.Context) error {
				return inertia.Respond(c, "Dashboard", map[string]any{"greeting": "hello"})
			})
		}),
	)
}

// TestTheRootTemplatePrintsTheLocaleForEveryKindOfRequest: the datum this
// package sets is a *Lang, so that the locale is read when the template runs.
// Printed on its own — which is what a root template writes when the
// application sets htmlLang to a string in a middleware of its own, and that
// middleware skips a request, as one sharing props for pages and not for
// JSON does — html/template dereferenced the pointer and printed the struct
// inside it: <html lang="{0x6068c28df7b0}">, the translator's address.
//
// A JSON request with no X-Inertia header is a document request to Inertia,
// so it is answered the HTML page, and the page must carry the locale.
func TestTheRootTemplatePrintsTheLocaleForEveryKindOfRequest(t *testing.T) {
	requests := map[string]func(*apptest.App) *apptest.Request{
		"browser": func(a *apptest.App) *apptest.Request {
			return a.Get("/page").Header("Accept", "text/html")
		},
		"json": func(a *apptest.App) *apptest.Request {
			return a.Get("/page").Header("Accept", "application/json")
		},
	}
	for name, root := range rootTemplates {
		t.Run(name, func(t *testing.T) {
			a := serve(t, root)
			for kind, request := range requests {
				for locale, want := range map[string]string{"fr": "fr", "": "en"} {
					r := request(a)
					if locale != "" {
						r = r.Header("Accept-Language", locale)
					}
					response := r.Send().AssertStatus(200)
					body := response.Text()
					if !strings.Contains(response.Header.Get("Content-Type"), "text/html") {
						t.Errorf("%s request: Content-Type %q, want the HTML page", kind, response.Header.Get("Content-Type"))
					}
					match := htmlLang.FindStringSubmatch(body)
					if match == nil {
						t.Fatalf("%s request: no <html lang> in %.200s", kind, body)
					}
					if match[1] != want {
						t.Errorf("%s request, Accept-Language %q: <html lang=%q>, want %q", kind, locale, match[1], want)
					}
				}
			}
		})
	}
}

// shareOnly registers what Share does and not the middleware, which is a page
// rendered where HTMLLang did not run.
type shareOnly struct{}

func (shareOnly) Provide(a *app.ProviderContext) error { return i18ninertia.Share(a) }

// TestAPageTheMiddlewareMissedHasTheDefaultLocale: the datum is shared at
// boot as well as set per request, so a root template rendered without
// HTMLLang still finds it, and it reads the configured default locale. It
// was missing: lang came out empty, or "<nil>" through print and printf.
func TestAPageTheMiddlewareMissedHasTheDefaultLocale(t *testing.T) {
	for name, root := range rootTemplates {
		if name == "with" || name == "or" {
			continue // these spell out a default of their own
		}
		t.Run(name, func(t *testing.T) {
			a := boot(t, root, shareOnly{})
			response := a.Get("/page").Header("Accept", "application/json").Send().AssertStatus(200)
			match := htmlLang.FindStringSubmatch(response.Text())
			if match == nil || match[1] != "en" {
				t.Fatalf("<html lang> = %v, want the default locale \"en\"", match)
			}
		})
	}
}

// scaffoldRoots are the root templates `lemmego new` writes, one per Inertia
// frontend.
func scaffoldRoots(t *testing.T) map[string]string {
	t.Helper()
	paths, err := filepath.Glob("../../cli/_scaffold/overlays/*/resources/views/root.html")
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) < 4 {
		t.Fatalf("found %d scaffold root templates, want the four Inertia overlays'; "+
			"this test is not reading what it thinks it is", len(paths))
	}
	roots := map[string]string{}
	for _, path := range paths {
		source, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		roots[filepath.Base(filepath.Dir(filepath.Dir(filepath.Dir(path))))] = string(source)
	}
	return roots
}

// scaffoldManifest names every entry a scaffold root template asks Vite for.
const scaffoldManifest = `{
  "resources/js/app.tsx": {"file": "assets/app-tsx.js", "isEntry": true},
  "resources/js/app.js": {"file": "assets/app-js.js", "isEntry": true},
  "resources/css/app.css": {"file": "assets/app.css", "isEntry": true}
}`

var htmlTag = regexp.MustCompile(`<html[^>]*>`)

// TestTheScaffoldRootTemplateCarriesTheLocale: a new project with lemmego/i18n
// shares the request's locale as htmlLang, and the root template it was
// generated with printed lang="en" whatever the locale was. It prints the
// datum, with dir, and without i18n it is "en" — for a JSON request with no
// X-Inertia header as for a browser's, since both are answered the page.
func TestTheScaffoldRootTemplateCarriesTheLocale(t *testing.T) {
	for overlay, root := range scaffoldRoots(t) {
		t.Run(overlay, func(t *testing.T) {
			cases := []struct {
				name     string
				after    []app.Provider
				language string
				want     string
			}{
				{"french", []app.Provider{&i18ninertia.Provider{}}, "fr", `<html lang="fr" dir="ltr">`},
				{"arabic", []app.Provider{&i18ninertia.Provider{}}, "ar", `<html lang="ar" dir="rtl">`},
				{"default", []app.Provider{&i18ninertia.Provider{}}, "", `<html lang="en" dir="ltr">`},
				{"without i18ninertia", nil, "fr", `<html lang="en">`},
			}
			for _, tc := range cases {
				a := bootWith(t, root, scaffoldManifest, tc.after...)
				for _, accept := range []string{"text/html", "application/json"} {
					r := a.Get("/page").Header("Accept", accept)
					if tc.language != "" {
						r = r.Header("Accept-Language", tc.language)
					}
					got := htmlTag.FindString(r.Send().AssertStatus(200).Text())
					if got != tc.want {
						t.Errorf("%s, Accept %s: %s, want %s", tc.name, accept, got, tc.want)
					}
				}
			}
		})
	}
}

// Listed before the renderer it shares a prop into, this provider still
// starts after it: it declares that it needs *inertia.Inertia. Before it
// did, this boot failed with ErrNoInertia.
func TestListedBeforeTheRendererItStillStartsAfterIt(t *testing.T) {
	dir := t.TempDir()
	for name, content := range map[string]string{
		"go.mod":                     "module example.com/app\n",
		"resources/views/root.html":  `<html lang="{{ .htmlLang }}"><body>{{ .inertia }}</body></html>`,
		"public/build/manifest.json": `{}`,
	} {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	a := apptest.New(t,
		apptest.WithProjectRoot(dir),
		apptest.WithEnv(map[string]string{"INERTIA_SSR": "false"}),
		apptest.WithProviders(&i18ninertia.Provider{}, &inertia.Provider{}, &i18nprovider.Provider{Catalog: catalog(t)}),
		apptest.WithRoutes(func(a app.App) {
			a.Router().Get("/page", func(c app.Context) error {
				return inertia.Respond(c, "Dashboard", map[string]any{"greeting": "hello"})
			})
		}),
	)
	a.Get("/page").Header("Accept", "text/html").Send().AssertStatus(200).AssertSee(`<html lang="en"`)
}
