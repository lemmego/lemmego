package res

import (
	"bytes"
	"context"
	"html/template"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"lemmego.org/app"
	"lemmego.org/shared"
)

func TestLoadTemplatesReturnsErrors(t *testing.T) {
	if err := LoadTemplates(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Fatal("expected loading a missing template directory to fail")
	}
}

func TestTemplateOptionsAndViewName(t *testing.T) {
	data := map[string]any{"name": "Ada"}
	floats := map[string]float64{"ratio": 1.5}
	ints := map[string]int{"count": 2}
	bools := map[string]bool{"enabled": true}
	functions := template.FuncMap{"upper": strings.ToUpper}
	validationErrors := shared.ValidationErrors{}

	tmpl := NewTemplate(nil, "users/show.page.gohtml").
		WithData(data).
		WithFloatMap(floats).
		WithIntMap(ints).
		WithBoolMap(bools).
		WithFuncMap(functions).
		WithValidationErrors(validationErrors)
	if tmpl.ViewName() != "users/show.page.gohtml" || tmpl.data["name"] != "Ada" ||
		tmpl.floatMap["ratio"] != 1.5 || tmpl.intMap["count"] != 2 ||
		!tmpl.boolMap["enabled"] || tmpl.funcMap["upper"] == nil ||
		len(tmpl.validationErrors) != 0 {
		t.Fatalf("template options were not retained: %#v", tmpl)
	}
}

func TestRenderDoesNotMutateData(t *testing.T) {
	setTemplateCache(t, template.Must(template.New("page.page.gohtml").Parse("{{.name}}|{{.errors}}")))

	data := map[string]any{"name": "Ada"}
	var rendered bytes.Buffer
	if err := NewTemplate(nil, "page.page.gohtml").WithData(data).Render(&rendered); err != nil {
		t.Fatal(err)
	}

	if rendered.String() != "Ada|{}" {
		t.Fatalf("unexpected output: %q", rendered.String())
	}
	if _, ok := data["errors"]; ok {
		t.Fatal("render added errors to caller data")
	}
}

func TestRenderFuncMapIsSafeForConcurrentRenders(t *testing.T) {
	setTemplateCache(t, template.Must(template.New("page.page.gohtml").Funcs(template.FuncMap{
		"shout": strings.ToUpper,
	}).Parse("{{shout .name}}")))

	render := func() error {
		var rendered bytes.Buffer
		err := NewTemplate(nil, "page.page.gohtml").
			WithData(map[string]any{"name": "Ada"}).
			WithFuncMap(template.FuncMap{"shout": strings.ToUpper}).
			Render(&rendered)
		if rendered.String() != "ADA" {
			return &unexpectedOutput{value: rendered.String()}
		}
		return err
	}

	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := render(); err != nil {
				t.Errorf("render failed: %v", err)
			}
		}()
	}
	wg.Wait()
}

func TestLoadTemplatesFromDirectory(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.page.gohtml"), []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := LoadTemplates(dir); err != nil {
		t.Fatal(err)
	}

	var rendered bytes.Buffer
	if err := NewTemplate(nil, "index.page.gohtml").Render(&rendered); err != nil {
		t.Fatal(err)
	}
	if rendered.String() != "hello" {
		t.Fatalf("unexpected output: %q", rendered.String())
	}
}

type unexpectedOutput struct{ value string }

func (e *unexpectedOutput) Error() string { return "unexpected output: " + e.value }

func setTemplateCache(t *testing.T, tmpl *template.Template) {
	t.Helper()
	templateCacheMu.Lock()
	templateCache = map[string]*cachedTemplate{"page.page.gohtml": newCachedTemplate(tmpl)}
	templateCacheMu.Unlock()
}

// requestWith is a real request context carrying values where middleware
// leaves them, and a translator when one is given, built without an
// application — so there is no session, and Render's PopSession finds
// nothing.
func requestWith(values map[string]any, translator app.Translator) app.Context {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	ctx := r.Context()
	for key, value := range values {
		ctx = context.WithValue(ctx, key, value) //nolint:staticcheck // app keys its values by string
	}
	if translator != nil {
		ctx = app.ContextWithTranslator(ctx, translator)
	}
	return app.NewContext(nil, httptest.NewRecorder(), r.WithContext(ctx))
}

// Every form that posts needs the CSRF token in a hidden _token field.
// Requiring each handler to pass it through by hand means forgetting it shows
// up as a 419 at submit time rather than as anything visible while building
// the page, so Render supplies it the same way it supplies errors.
func TestRenderSuppliesTheCSRFToken(t *testing.T) {
	setTemplateCache(t, template.Must(template.New("page.page.gohtml").Parse("{{._token}}")))

	ctx := requestWith(map[string]any{"_token": "tok-abc"}, nil)
	var rendered bytes.Buffer
	if err := NewTemplate(ctx, "page.page.gohtml").Render(&rendered); err != nil {
		t.Fatal(err)
	}

	if rendered.String() != "tok-abc" {
		t.Fatalf("expected the token from the request context, got %q", rendered.String())
	}
}

// An explicit value wins, so a caller can still override it.
func TestRenderKeepsAnExplicitCSRFToken(t *testing.T) {
	setTemplateCache(t, template.Must(template.New("page.page.gohtml").Parse("{{._token}}")))

	ctx := requestWith(map[string]any{"_token": "from-context"}, nil)
	var rendered bytes.Buffer
	err := NewTemplate(ctx, "page.page.gohtml").
		WithData(map[string]any{"_token": "explicit"}).
		Render(&rendered)
	if err != nil {
		t.Fatal(err)
	}

	if rendered.String() != "explicit" {
		t.Fatalf("explicit data was overwritten: %q", rendered.String())
	}
}

// Rendering without a context, or before the CSRF middleware has run, must
// still work rather than panic or inject an empty token.
func TestRenderWithoutACSRFToken(t *testing.T) {
	setTemplateCache(t, template.Must(template.New("page.page.gohtml").Parse("[{{._token}}]")))

	cases := map[string]app.Context{
		"nil context":        nil,
		"no token set":       requestWith(map[string]any{}, nil),
		"token not a string": requestWith(map[string]any{"_token": 42}, nil),
		"empty token":        requestWith(map[string]any{"_token": ""}, nil),
	}
	for name, ctx := range cases {
		t.Run(name, func(t *testing.T) {
			var rendered bytes.Buffer
			if err := NewTemplate(ctx, "page.page.gohtml").Render(&rendered); err != nil {
				t.Fatal(err)
			}
			if rendered.String() != "[]" {
				t.Fatalf("unexpected output: %q", rendered.String())
			}
		})
	}
}

// Render must not write the injected token back into the caller's map.
func TestRenderDoesNotMutateDataWithTheCSRFToken(t *testing.T) {
	setTemplateCache(t, template.Must(template.New("page.page.gohtml").Parse("{{._token}}")))

	data := map[string]any{"name": "Ada"}
	ctx := requestWith(map[string]any{"_token": "tok-abc"}, nil)
	if err := NewTemplate(ctx, "page.page.gohtml").WithData(data).Render(&bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}

	if _, ok := data["_token"]; ok {
		t.Fatal("render added _token to caller data")
	}
}

// csrf is registered at parse time as a stub so a template calling it will
// parse, and has to be rebound per render with the request's real token.
// Until it was, {{ csrf }} rendered an empty string: a form using it posted
// no _token and was rejected with 419 at submit, with nothing on the page to
// suggest why.
func TestCSRFHelperRendersTheHiddenField(t *testing.T) {
	setTemplateCache(t, template.Must(template.New("page.page.gohtml").
		Funcs(template.FuncMap{"csrf": func() template.HTML { return "" }}).
		Parse(`<form method="post">{{ csrf }}</form>`)))

	ctx := requestWith(map[string]any{"_token": "tok3n-value"}, nil)

	var out strings.Builder
	if err := NewTemplate(ctx, "page.page.gohtml").Render(&out); err != nil {
		t.Fatal(err)
	}

	page := out.String()
	if !strings.Contains(page, `name="_token"`) {
		t.Fatalf("csrf rendered no hidden field: %s", page)
	}
	if !strings.Contains(page, `value="tok3n-value"`) {
		t.Errorf("csrf rendered the wrong token: %s", page)
	}
}

// With no token on the context there is nothing to emit, and the template
// must still render rather than failing.
func TestCSRFHelperIsEmptyWithoutAToken(t *testing.T) {
	setTemplateCache(t, template.Must(template.New("page.page.gohtml").
		Funcs(template.FuncMap{"csrf": func() template.HTML { return "" }}).
		Parse(`<form method="post">{{ csrf }}</form>`)))

	var out strings.Builder
	if err := NewTemplate(nil, "page.page.gohtml").Render(&out); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "_token") {
		t.Errorf("a field was rendered with no token available: %s", out.String())
	}
}
