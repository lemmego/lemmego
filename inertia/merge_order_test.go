package inertia

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"lemmego.org/app"
)

// bootMergeOrder boots an application whose /feed has several props in every
// list the page names them in: merging, prepending, deep merging, matching,
// scrolling and deferring.
func bootMergeOrder(t *testing.T, opts ...Option) (http.Handler, string) {
	t.Helper()
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.MkdirAll(filepath.Join(dir, "public", "build"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "public", "build", "manifest.json"), []byte(`{"v":3}`), 0o600); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(dir, "root.html")
	if err := os.WriteFile(root, []byte("<!doctype html><html><body>{{ .inertia }}</body></html>"), 0o600); err != nil {
		t.Fatal(err)
	}
	a := app.Configure(app.WithEnv(map[string]string{"APP_NAME": "order", "APP_ENV": "test", EnvDevTools: "false", EnvSSR: "false", EnvSSRURL: ""}),
		app.WithProviders([]app.Provider{&Provider{Options: opts, Configure: func(cfg *Config, _ *app.ConfigContext) { cfg.RootTemplate = root }}}),
		app.WithRoutes([]app.RouteCallback{func(a app.App) {
			a.Router().Get("/feed", func(c app.Context) error {
				return Respond(c, "Feed", map[string]any{
					"posts":    Merge([]int{1}).MatchOn("id"),
					"comments": Merge([]int{2}).MatchOn("id", "uuid"),
					"alerts":   Merge(map[string]any{"top": []int{3}}).Prepend("top"),
					"notices":  Merge(map[string]any{"top": []int{4}}).Prepend("top"),
					"items":    Merge(map[string]any{"data": []int{5}}).Append("data").Prepend("pinned"),
					"settings": DeepMerge(map[string]int{"a": 1}),
					"filters":  DeepMerge(map[string]int{"b": 2}),
					"prefs":    DeepMerge(map[string]int{"c": 3}),
					"ideas":    Scroll([]string{"a"}),
					"votes":    Scroll([]string{"b"}),
					"stats":    Defer(func() any { return 1 }),
					"charts":   Defer(func() any { return 2 }),
					"feedback": Defer(func() any { return 3 }),
					"related":  Defer(func() any { return 4 }, "side"),
					"tags":     Defer(func() any { return 5 }, "side"),
				})
			})
		}}))
	if err := a.Boot(); err != nil {
		t.Fatal(err)
	}
	in, _ := app.Lookup[*Inertia](a)
	return a.Handler(), in.Version()
}

// The lists of merging, deferred and matched props are sets to the client,
// but they were written in map iteration order, so the same page came out in
// different bytes from one render to the next. They are sorted.
func TestThePagesPropListsComeOutInOneOrder(t *testing.T) {
	t.Run("encoding/json", func(t *testing.T) { assertOneOrder(t, nil) })
	// A marshaller of the application's own sees the lists sorted too.
	t.Run("WithJSONMarshaller", func(t *testing.T) { assertOneOrder(t, []Option{WithJSONMarshaller(ownJSON{})}) })
}

type ownJSON struct{}

func (ownJSON) Decode(r io.Reader, v any) error { return json.NewDecoder(r).Decode(v) }
func (ownJSON) Marshal(v any) ([]byte, error) {
	b, err := json.Marshal(v)
	return append(b, ' '), err
}

func assertOneOrder(t *testing.T, opts []Option) {
	h, version := bootMergeOrder(t, opts...)
	for name, header := range map[string]http.Header{
		"HTML": nil,
		"JSON": inertiaHeader(version),
	} {
		t.Run(name, func(t *testing.T) {
			var first string
			for i := range 50 {
				r := httptest.NewRequest(http.MethodGet, "/feed", nil)
				for k, v := range header {
					r.Header[k] = v
				}
				w := httptest.NewRecorder()
				h.ServeHTTP(w, r)
				if w.Code != http.StatusOK {
					t.Fatalf("status %d:\n%s", w.Code, w.Body)
				}
				if i == 0 {
					first = w.Body.String()
					continue
				}
				if got := w.Body.String(); got != first {
					t.Fatalf("render %d differs from the first:\n%s\nfirst:\n%s", i+1, got, first)
				}
			}
			page := AssertFromString(t, first)
			for list, got := range map[string][]string{
				"mergeProps":       page.MergeProps(),
				"prependProps":     page.PrependProps(),
				"deepMergeProps":   page.DeepMergeProps(),
				"matchPropsOn":     page.MatchPropsOn(),
				"deferred default": page.DeferredProps()["default"],
				"deferred side":    page.DeferredProps()["side"],
			} {
				if len(got) < 2 || !slices.IsSorted(got) {
					t.Errorf("%s = %v, want several, sorted", list, got)
				}
			}
		})
	}
}

// Prepend with no path prepends the whole prop, as Append with none appends
// it. It did nothing, so the prop was appended.
func TestPrependWithNoPathPrependsTheProp(t *testing.T) {
	for name, tc := range map[string]struct {
		prop           MergeProps
		merge, prepend []string
	}{
		"Prepend()":          {Merge([]int{1}).Prepend(), nil, []string{"feed"}},
		"Prepend().Append()": {Merge([]int{1}).Prepend().Append(), []string{"feed"}, nil},
		"Append()":           {Merge([]int{1}).Append(), []string{"feed"}, nil},
		"Prepend(path)":      {Merge(map[string]any{"top": 1}).Prepend("top"), nil, []string{"feed.top"}},
	} {
		t.Run(name, func(t *testing.T) {
			page := renderOneProp(t, tc.prop)
			if got := page.MergeProps(); !slices.Equal(got, tc.merge) {
				t.Errorf("mergeProps = %v, want %v", got, tc.merge)
			}
			if got := page.PrependProps(); !slices.Equal(got, tc.prepend) {
				t.Errorf("prependProps = %v, want %v", got, tc.prepend)
			}
		})
	}
}

func renderOneProp(t *testing.T, prop any) Assertable {
	t.Helper()
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.MkdirAll(filepath.Join(dir, "public", "build"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "public", "build", "manifest.json"), []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(dir, "root.html")
	if err := os.WriteFile(root, []byte("<!doctype html><html><body>{{ .inertia }}</body></html>"), 0o600); err != nil {
		t.Fatal(err)
	}
	a := app.Configure(app.WithEnv(map[string]string{"APP_NAME": "one", "APP_ENV": "test", EnvDevTools: "false", EnvSSR: "false", EnvSSRURL: ""}),
		app.WithProviders([]app.Provider{&Provider{Configure: func(cfg *Config, _ *app.ConfigContext) { cfg.RootTemplate = root }}}),
		app.WithRoutes([]app.RouteCallback{func(a app.App) {
			a.Router().Get("/", func(c app.Context) error {
				return Respond(c, "Feed", map[string]any{"feed": prop})
			})
		}}))
	if err := a.Boot(); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	a.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d:\n%s", w.Code, w.Body)
	}
	return AssertFromString(t, w.Body.String())
}
