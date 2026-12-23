package res

import (
	"bytes"
	"errors"
	"fmt"
	"html/template"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"lemmego.org/app"
)

// A page renders on a clone that earlier renders used, so whatever one
// request put into it must be gone before the next. These tests render the
// same page for different requests and look for anything of one request in
// another's output.

// localeTranslator answers every key with its locale, so a page shows which
// request's translator it was rendered with.
type localeTranslator struct{ locale string }

func (l localeTranslator) Get(key string, _ ...map[string]any) string { return l.locale + ":" + key }
func (l localeTranslator) Has(string) bool                            { return true }
func (l localeTranslator) Choice(key string, n int, _ ...map[string]any) string {
	return fmt.Sprintf("%s:%s#%d", l.locale, key, n)
}

// requestContext is tokenContext with a translator of its own.
type requestContext struct {
	tokenContext
	translator app.Translator
}

func (c requestContext) T() app.Translator { return c.translator }

func newRequest(token, locale string) app.Context {
	values := map[string]any{}
	if token != "" {
		values["_token"] = token
	}
	var translator app.Translator
	if locale != "" {
		translator = localeTranslator{locale: locale}
	}
	return requestContext{tokenContext: tokenContext{values: values}, translator: translator}
}

const scopedPage = `[{{ csrf }}|{{ t "hi" }}|{{ choice "n" 2 }}|{{ ._token }}|{{ .id }}]`

func setTemplates(t *testing.T, pages map[string]string) {
	t.Helper()
	cache := map[string]*cachedTemplate{}
	for name, body := range pages {
		cache[name] = newCachedTemplate(template.Must(template.New(name).
			Funcs(template.FuncMap{"csrf": func() template.HTML { return "" }}).
			Funcs(template.FuncMap{"t": func(string, ...any) string { return "" }, "choice": func(string, int, ...any) string { return "" }}).
			Parse(body)))
	}
	templateCacheMu.Lock()
	templateCache = cache
	templateCacheMu.Unlock()
}

func render(t *testing.T, ctx app.Context, page string, data map[string]any) string {
	t.Helper()
	var out bytes.Buffer
	if err := NewTemplate(ctx, page).WithData(data).Render(&out); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func want(token, locale, id string) string {
	field, hello, many := "", "hi", "n"
	if token != "" {
		field = `<input type="hidden" name="_token" value="` + token + `">`
	}
	if locale != "" {
		hello, many = locale+":hi", locale+":n#2"
	}
	return "[" + field + "|" + hello + "|" + many + "|" + token + "|" + id + "]"
}

func TestARenderSeesNothingOfThePreviousRequest(t *testing.T) {
	setTemplates(t, map[string]string{"page.page.gohtml": scopedPage})

	if got := render(t, newRequest("tok-a", "fr"), "page.page.gohtml", map[string]any{"id": "1"}); got != want("tok-a", "fr", "1") {
		t.Fatalf("first render: %s", got)
	}
	// The same clone, very likely, for a request with nothing of its own.
	for _, ctx := range []app.Context{nil, newRequest("", "")} {
		if got := render(t, ctx, "page.page.gohtml", map[string]any{"id": "2"}); got != want("", "", "2") {
			t.Fatalf("a request with no token or locale rendered %s", got)
		}
	}
}

func TestConcurrentRendersKeepTheirOwnTokenAndLocale(t *testing.T) {
	setTemplates(t, map[string]string{
		"a.page.gohtml": scopedPage,
		"b.page.gohtml": `<p>` + scopedPage + `</p>`,
	})
	locales := []string{"", "en", "fr", "de"}
	var wg sync.WaitGroup
	errs := make(chan error, 64)
	for worker := range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 200 {
				token, locale := fmt.Sprintf("tok-%d-%d", worker, i), locales[(worker+i)%len(locales)]
				if i%5 == 0 {
					token = ""
				}
				page, wrap := "a.page.gohtml", "%s"
				if i%2 == 1 {
					page, wrap = "b.page.gohtml", "<p>%s</p>"
				}
				id := fmt.Sprint(worker*1000 + i)
				var out bytes.Buffer
				var ctx app.Context = newRequest(token, locale)
				if i%7 == 0 {
					ctx = nil
					token, locale = "", ""
				}
				if err := NewTemplate(ctx, page).WithData(map[string]any{"id": id}).Render(&out); err != nil {
					errs <- err
					return
				}
				if expected := fmt.Sprintf(wrap, want(token, locale, id)); out.String() != expected {
					errs <- fmt.Errorf("worker %d render %d: got %s, want %s", worker, i, out.String(), expected)
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
}

// A render that fails part-way leaves its clone out of the pool, and the
// next render is unaffected.
func TestAFailedRenderDoesNotReturnItsClone(t *testing.T) {
	setTemplates(t, map[string]string{"page.page.gohtml": `{{ csrf }}{{ if .fail }}{{ index .list 5 }}{{ end }}ok`})

	var out bytes.Buffer
	err := NewTemplate(newRequest("tok-fail", ""), "page.page.gohtml").
		WithData(map[string]any{"fail": true, "list": []int{1}}).Render(&out)
	if err == nil || !strings.Contains(err.Error(), "index out of range") {
		t.Fatalf("the failing render returned %v", err)
	}
	if clone := templateCache["page.page.gohtml"].clones.Get(); clone != nil {
		t.Fatal("a clone whose render failed went back to the pool")
	}
	if got := render(t, nil, "page.page.gohtml", nil); got != "ok" {
		t.Fatalf("the next render: %q", got)
	}
}

// panicWriter fails the way a broken connection can: by panicking.
type panicWriter struct{}

func (panicWriter) Write([]byte) (int, error) { panic("connection gone") }

func TestAPanickingRenderEmptiesItsScopeAndDropsItsClone(t *testing.T) {
	setTemplates(t, map[string]string{"page.page.gohtml": scopedPage})
	cached := templateCache["page.page.gohtml"]

	// Prime the pool with one clone and keep hold of it, to look at its
	// scope after the panic.
	clone, err := newPooledClone(cached.tmpl)
	if err != nil {
		t.Fatal(err)
	}
	cached.clones.Put(clone)

	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("the writer's panic did not reach the caller")
			}
		}()
		_ = NewTemplate(newRequest("tok-panic", "fr"), "page.page.gohtml").Render(panicWriter{})
	}()
	if *clone.scope != (renderScope{}) {
		t.Fatalf("the scope kept the panicked request's values: %+v", *clone.scope)
	}
	if again := cached.clones.Get(); again != nil {
		t.Fatal("the panicked render's clone went back to the pool")
	}
}

// Templates loaded again render what is on disk now, never a clone of what
// was there before.
func TestLoadingTemplatesAgainRendersTheNewOnes(t *testing.T) {
	dir := t.TempDir()
	write := func(body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "index.page.gohtml"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := LoadTemplates(dir); err != nil {
			t.Fatal(err)
		}
	}
	write("first {{ csrf }}")
	for range 3 {
		if got := render(t, newRequest("tok", ""), "index.page.gohtml", nil); !strings.HasPrefix(got, "first ") {
			t.Fatalf("got %q", got)
		}
	}
	write("second")
	for range 3 {
		if got := render(t, newRequest("tok", ""), "index.page.gohtml", nil); got != "second" {
			t.Fatalf("after reloading: %q", got)
		}
	}
}

// A page with a layout, a partial, a block it overrides and one it does not,
// rendered over and over on reused clones, is the same page every time.
func TestLayoutsPartialsAndBlocksRenderTheSameOnReuse(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"base.layout.gohtml":   `{{ define "base" }}<html>{{ block "title" . }}default{{ end }}|{{ block "content" . }}{{ end }}|{{ block "js" . }}no-js{{ end }}</html>{{ end }}`,
		"nav.partial.gohtml":   `{{ define "nav" }}<nav>{{ .title }}</nav>{{ end }}`,
		"index.page.gohtml":    `{{ template "base" . }}{{ define "title" }}{{ .title }}{{ end }}{{ define "content" }}{{ template "nav" . }}{{ csrf }}<a href="{{ .href }}">{{ .label }}</a>{{ end }}`,
		"sub/deep.page.gohtml": `{{ template "base" . }}{{ define "content" }}deep{{ end }}`,
	}
	for name, body := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := LoadTemplates(dir); err != nil {
		t.Fatal(err)
	}
	data := map[string]any{"title": "T&C", "href": "javascript:alert(1)", "label": "<b>x</b>"}
	// The layout is parsed after the page, so its non-empty "title" block
	// replaces the page's; its empty "content" block does not. That is
	// html/template's rule, and v0.4.1's output too.
	expected := `<html>default|<nav>T&amp;C</nav><input type="hidden" name="_token" value="tok"><a href="#ZgotmplZ">&lt;b&gt;x&lt;/b&gt;</a>|no-js</html>`
	for i := range 5 {
		if got := render(t, newRequest("tok", "fr"), "index.page.gohtml", data); got != expected {
			t.Fatalf("render %d:\n got %s\nwant %s", i, got, expected)
		}
		if got := render(t, nil, "sub/deep.page.gohtml", nil); got != "<html>default|deep|no-js</html>" {
			t.Fatalf("render %d of the nested page: %s", i, got)
		}
	}
}

// A caller's FuncMap applies to its own render only: the shared clones keep
// the real functions.
func TestACallersFuncMapStaysWithItsRender(t *testing.T) {
	setTemplates(t, map[string]string{"page.page.gohtml": scopedPage})
	for range 3 {
		var out bytes.Buffer
		err := NewTemplate(newRequest("tok", "fr"), "page.page.gohtml").
			WithFuncMap(template.FuncMap{"csrf": func() template.HTML { return "CALLER" }}).
			Render(&out)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(out.String(), "[CALLER|fr:hi|") {
			t.Fatalf("with a FuncMap: %s", out.String())
		}
		if got := render(t, newRequest("tok", "fr"), "page.page.gohtml", map[string]any{"id": "1"}); got != want("tok", "fr", "1") {
			t.Fatalf("after a FuncMap render: %s", got)
		}
	}
}

// A template html/template cannot escape fails every render with the same
// error, as it did when every render cloned.
func TestAnUnescapableTemplateFailsEveryRender(t *testing.T) {
	setTemplates(t, map[string]string{"page.page.gohtml": `<a href="{{ .x }}`})
	for range 3 {
		err := NewTemplate(nil, "page.page.gohtml").Render(&bytes.Buffer{})
		var escape *template.Error
		if !errors.As(err, &escape) {
			t.Fatalf("got %v, want an html/template error", err)
		}
	}
}
