package res

import (
	"fmt"
	"html/template"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"lemmego.org/app"
	"lemmego.org/shared"
)

var (
	templateCacheMu sync.RWMutex
	templateCache   map[string]*cachedTemplate
)

// cachedTemplate is one page's parsed template set and the clones of it that
// renders reuse. The pool lives beside the set it was cloned from, so
// LoadTemplates replacing the cache drops the old clones with the old sets.
type cachedTemplate struct {
	// tmpl is parsed and never executed: html/template refuses to clone a
	// set that has run, so every clone is taken from this one.
	tmpl   *template.Template
	clones sync.Pool // of *pooledClone
}

func newCachedTemplate(tmpl *template.Template) *cachedTemplate {
	return &cachedTemplate{tmpl: tmpl}
}

// Renderer defines the interface for types that can render content.
// csrfTokenKey is where the CSRF middleware stores its token, on both the
// request context and the template data.
const csrfTokenKey = "_token"

type Renderer interface {
	Render(w io.Writer) error
}

type Template struct {
	File             string
	stringMap        map[string]string
	intMap           map[string]int
	floatMap         map[string]float64
	boolMap          map[string]bool
	funcMap          template.FuncMap
	data             map[string]any
	validationErrors shared.ValidationErrors
	ctx              app.Context
}

func NewTemplate(ctx app.Context, fileName string) *Template {
	return &Template{File: fileName, ctx: ctx}
}

// ViewName satisfies app.ViewNamer, so a render observer reports the template
// file rather than "*res.Template" on every page.
func (t *Template) ViewName() string { return t.File }

var _ app.ViewNamer = (*Template)(nil)

func (t *Template) WithData(data map[string]any) *Template {
	t.data = data
	return t
}

func (t *Template) WithFloatMap(floatMap map[string]float64) *Template {
	t.floatMap = floatMap
	return t
}

func (t *Template) WithIntMap(intMap map[string]int) *Template {
	t.intMap = intMap
	return t
}

func (t *Template) WithBoolMap(boolMap map[string]bool) *Template {
	t.boolMap = boolMap
	return t
}

func (t *Template) WithFuncMap(funcMap template.FuncMap) *Template {
	t.funcMap = funcMap
	return t
}

func (t *Template) WithValidationErrors(validationErrors shared.ValidationErrors) *Template {
	t.validationErrors = validationErrors
	return t
}

func (t *Template) Render(w io.Writer) error {
	templateCacheMu.RLock()
	cached, ok := templateCache[t.File]
	templateCacheMu.RUnlock()
	if !ok {
		return fmt.Errorf("template %s not found in cache", t.File)
	}

	// The request's CSRF token, read once: it answers {{ csrf }} and fills
	// the _token data key.
	var token string
	if t.ctx != nil {
		token, _ = t.ctx.Get(csrfTokenKey).(string)
	}

	// A caller's FuncMap can replace any function for this render alone,
	// which a clone shared between renders cannot honour, so such a render
	// takes a clone of its own.
	if len(t.funcMap) > 0 {
		return t.renderOwnClone(w, cached.tmpl, token)
	}

	// Otherwise a clone that has rendered before is reused. html/template
	// escapes a set the first time it executes, so a fresh clone per render
	// paid for cloning the parse trees and for escaping them on every
	// request; a reused clone pays for neither. Its csrf, t and choice read
	// its scope, which this render fills and empties again however the
	// render ends.
	clone, _ := cached.clones.Get().(*pooledClone)
	if clone == nil {
		var err error
		if clone, err = newPooledClone(cached.tmpl); err != nil {
			return fmt.Errorf("clone template %s: %w", t.File, err)
		}
	}
	clone.scope.bind(t.ctx, token)
	rendered := false
	defer func() {
		clone.scope.reset()
		// Only a clone whose render completed goes back. One that failed or
		// panicked part-way is dropped rather than trusted with the next
		// request.
		if rendered {
			cached.clones.Put(clone)
		}
	}()
	if err := clone.tmpl.Execute(w, t.renderData(token)); err != nil {
		return err
	}
	rendered = true
	return nil
}

// renderOwnClone renders on a clone made for this render alone, with the
// caller's functions over the per-request ones.
func (t *Template) renderOwnClone(w io.Writer, tmpl *template.Template, token string) error {
	scope := &renderScope{}
	scope.bind(t.ctx, token)
	funcs := scope.funcs()
	for name, fn := range t.funcMap {
		funcs[name] = fn
	}
	clone, err := tmpl.Clone()
	if err != nil {
		return fmt.Errorf("clone template %s: %w", t.File, err)
	}
	return clone.Funcs(funcs).Execute(w, t.renderData(token))
}

// renderData is the caller's data plus errors, flash and _token, in a map of its
// own so the caller's is never written to.
func (t *Template) renderData(token string) map[string]any {
	vErrs := shared.ValidationErrors{}
	if t.ctx != nil {
		if val, ok := t.ctx.PopSession("errors").(shared.ValidationErrors); ok {
			vErrs = val
		}
	}

	validationErrors := t.validationErrors
	if validationErrors == nil {
		validationErrors = vErrs
	}

	data := make(map[string]any, len(t.data)+3)
	for key, value := range t.data {
		data[key] = value
	}
	data["errors"] = validationErrors

	// What the previous request flashed (c.Flash), and what this one added
	// with c.FlashNow, as .flash — {{ .flash.success }}. An explicit value
	// wins.
	if _, ok := data["flash"]; !ok && t.ctx != nil {
		flash := app.Flashes(t.ctx.Request().Context())
		if flash == nil {
			flash = map[string]any{}
		}
		data["flash"] = flash
	}

	// The CSRF middleware puts the token on the request context, and every
	// form that posts needs it in a hidden _token field. Passing it through by
	// hand in each handler is easy to forget, and forgetting it produces a 419
	// at submit time rather than anything visible while building the page.
	// An explicit value wins, so a caller can still override it.
	if _, ok := data[csrfTokenKey]; !ok && token != "" {
		data[csrfTokenKey] = token
	}
	return data
}

// renderScope is what one render's csrf, t and choice answer from. A pooled
// clone's functions are bound to its scope once, and each render fills it
// and empties it again.
//
// csrf is registered at parse time as a stub returning nothing, because a
// template calling an unregistered function will not parse. It answers here
// with the request's actual token; until it did, {{ csrf }} rendered an empty
// string — a form using it posted no _token and was rejected with 419 at
// submit time, with nothing on the page to suggest why.
//
// t and choice are bound to the request's locale, and always present,
// falling back to the key: a template function that exists in one
// configuration and not another fails at parse time, which takes the whole
// page down rather than losing one string. With no translator registered they
// answer with the framework's own English, which is what every template that
// does not mention a locale already gets.
type renderScope struct {
	csrfField  template.HTML
	translator app.Translator
	chooser    chooser
}

type chooser interface {
	Choice(key string, n int, repl ...map[string]any) string
}

func (s *renderScope) bind(ctx app.Context, token string) {
	if token != "" {
		s.csrfField = template.HTML(`<input type="hidden" name="` + csrfTokenKey +
			`" value="` + template.HTMLEscapeString(token) + `">`)
	}
	if ctx != nil {
		if translator := ctx.T(); translator != nil {
			s.translator = translator
			s.chooser, _ = translator.(chooser)
		}
	}
}

func (s *renderScope) reset() { *s = renderScope{} }

func (s *renderScope) funcs() template.FuncMap {
	return template.FuncMap{
		"csrf": func() template.HTML { return s.csrfField },
		"t": func(key string, pairs ...any) string {
			if s.translator == nil {
				return key
			}
			return s.translator.Get(key, templateReplacements(pairs))
		},
		"choice": func(key string, n int, pairs ...any) string {
			if s.chooser == nil {
				return key
			}
			return s.chooser.Choice(key, n, templateReplacements(pairs))
		},
	}
}

// pooledClone is a clone of a cached set with its per-request functions
// bound to scope. One render uses it at a time.
type pooledClone struct {
	tmpl  *template.Template
	scope *renderScope
}

func newPooledClone(pristine *template.Template) (*pooledClone, error) {
	clone, err := pristine.Clone()
	if err != nil {
		return nil, err
	}
	scope := &renderScope{}
	return &pooledClone{tmpl: clone.Funcs(scope.funcs()), scope: scope}, nil
}

// LoadTemplates parses page templates below dir and replaces the current cache.
// It is explicit so importing this package never depends on the process working
// directory or terminates the process when templates are unavailable.
func LoadTemplates(dir string) error {
	cache, err := createTemplateCache(dir)
	if err != nil {
		return err
	}

	templateCacheMu.Lock()
	templateCache = cache
	templateCacheMu.Unlock()
	return nil
}

//func RenderTemplate(w http.ResponseWriter, tmpl string, data *TemplateOpts) error {
//	t, ok := templateCache[tmpl]
//	if !ok {
//		return fmt.Errorf("template %s not found in cache", tmpl)
//	}
//	if data.funcMap != nil {
//		t = t.Funcs(data.funcMap)
//	}
//	return t.Execute(w, data)
//}

func createTemplateCache(dir string) (map[string]*cachedTemplate, error) {
	myCache := map[string]*cachedTemplate{}

	err := filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}

		if info.IsDir() {
			return nil
		}

		if !strings.HasSuffix(path, ".page.gohtml") {
			return nil
		}

		name, err := filepath.Rel(dir, path)
		if err != nil {
			return fmt.Errorf("error getting relative path: %v", err)
		}

		ts, err := template.New(filepath.Base(path)).Funcs(parseStubs()).ParseFiles(path)
		if err != nil {
			return fmt.Errorf("error parsing page template %s: %v", name, err)
		}

		// Find and parse layout templates
		layouts, err := findTemplates(filepath.Dir(path), "*.layout.gohtml", dir)
		if err != nil {
			return fmt.Errorf("error finding layout templates for %s: %v", name, err)
		}

		// Find and parse partial templates
		partials, err := findTemplates(filepath.Dir(path), "*.partial.gohtml", dir)
		if err != nil {
			return fmt.Errorf("error finding partial templates for %s: %v", name, err)
		}

		// Combine layouts and partials
		templatestoAdd := append(layouts, partials...)

		if len(templatestoAdd) > 0 {
			ts, err = ts.ParseFiles(templatestoAdd...)
			if err != nil {
				return fmt.Errorf("error parsing additional templates for %s: %v", name, err)
			}
		}

		myCache[name] = newCachedTemplate(ts)
		return nil
	})

	if err != nil {
		return nil, fmt.Errorf("error walking templates directory: %v", err)
	}

	return myCache, nil
}

func findTemplates(dir, pattern, root string) ([]string, error) {
	var templates []string
	for {
		files, err := filepath.Glob(filepath.Join(dir, pattern))
		if err != nil {
			return nil, fmt.Errorf("error searching for templates in %s: %v", dir, err)
		}
		templates = append(templates, files...)
		if filepath.Clean(dir) == filepath.Clean(root) {
			break
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return templates, nil
}

// templateReplacements turns a template's trailing key/value pairs into a
// replacement set, so a template reads:
//
//	{{ t "mail.hello" "name" .User.Name }}
//
// html/template cannot build a map inline, which is why the pairs are flat.
// An odd trailing argument is dropped rather than panicking mid-render: a
// page missing one substitution is better than a page that does not render,
// and the unreplaced :name stays visible to say so.
func templateReplacements(pairs []any) map[string]any {
	if len(pairs) < 2 {
		return nil
	}
	repl := make(map[string]any, len(pairs)/2)
	for i := 0; i+1 < len(pairs); i += 2 {
		if name, ok := pairs[i].(string); ok {
			repl[name] = pairs[i+1]
		}
	}
	return repl
}

// parseStubs are the per-request functions — csrf, t and choice — as a
// template parses against them: a page calling a function the parser has not
// been given does not parse, so every one of them is registered here and
// answered by the request's own on each render. Only csrf used to be, so a
// page using {{ t }} or {{ choice }} failed LoadTemplates.
func parseStubs() template.FuncMap { return (&renderScope{}).funcs() }
