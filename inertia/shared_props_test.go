package inertia

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"lemmego.org/app"
)

// sharedEvaluations counts how many times each lazy shared prop resolved.
type sharedEvaluations struct {
	optional, deferred, ctxOptional, ctxDeferred atomic.Int32
}

// ctxShared is shared by middleware as a struct, the way a page's props can
// be passed to Respond.
type ctxShared struct {
	Always   AlwaysProp   `json:"ctxAlways"`
	Optional OptionalProp `json:"ctxOptional"`
	Deferred DeferProp    `json:"ctxDefer"`
	Once     OnceProp     `json:"ctxOnce"`
	Merge    MergeProps   `json:"ctxMerge"`
	Hidden   string       `json:"-"`
}

// bootSharedProps boots an application whose /dashboard shares a prop of
// every wrapper type through ShareProp, SetProp and SetProps (as a struct),
// beside one page prop of its own. setProps, when not nil, replaces what the
// route passes to SetProps.
func bootSharedProps(t *testing.T, n *sharedEvaluations, setProps any) (http.Handler, string) {
	t.Helper()
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.MkdirAll(filepath.Join(dir, "public", "build"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "public", "build", "manifest.json"), []byte(`{"v":2}`), 0o600); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(dir, "root.html")
	if err := os.WriteFile(root, []byte("<!doctype html><html><body>{{ .inertia }}</body></html>"), 0o600); err != nil {
		t.Fatal(err)
	}
	a := app.Configure(app.WithEnv(map[string]string{"APP_NAME": "shared", "APP_ENV": "test", EnvDevTools: "false", EnvSSR: "false", EnvSSRURL: ""}),
		app.WithProviders([]app.Provider{&Provider{Configure: func(cfg *Config, _ *app.ConfigContext) { cfg.RootTemplate = root }}}),
		app.WithRoutes([]app.RouteCallback{func(a app.App) {
			a.Router().Get("/dashboard", func(c app.Context) error {
				in := Get(c.App())
				in.ShareProp("shAlways", Always("always"))
				in.ShareProp("shOptional", Optional(func() any { n.optional.Add(1); return "optional" }))
				in.ShareProp("shDefer", Defer(func() any { n.deferred.Add(1); return "deferred" }, "late"))
				in.ShareProp("shOnce", Once("once"))
				in.ShareProp("shMerge", Merge([]int{1}))

				props := setProps
				if props == nil {
					props = ctxShared{
						Always:   Always("ctx always"),
						Optional: Optional(func() any { n.ctxOptional.Add(1); return "ctx optional" }),
						Deferred: Defer(func() any { n.ctxDeferred.Add(1); return "ctx deferred" }),
						Once:     Once("ctx once"),
						Merge:    Merge([]int{2}),
						Hidden:   "never sent",
					}
				}
				r := c.Request()
				ctx := SetProps(r.Context(), props)
				ctx = SetProp(ctx, "ctxScroll", Scroll([]string{"a"}))
				c.SetRequest(r.WithContext(ctx))
				return Respond(c, "Dashboard", map[string]any{"page": "own"})
			})
		}}))
	if err := a.Boot(); err != nil {
		t.Fatal(err)
	}
	in, _ := app.Lookup[*Inertia](a)
	return a.Handler(), in.Version()
}

func visitDashboard(t *testing.T, h http.Handler, header http.Header) Assertable {
	t.Helper()
	r := httptest.NewRequest(http.MethodGet, "/dashboard", nil)
	for k, v := range header {
		r.Header[k] = v
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d:\n%s", w.Code, w.Body)
	}
	return AssertFromString(t, w.Body.String())
}

func assertKeys(t *testing.T, props map[string]any, present, absent []string) {
	t.Helper()
	for _, k := range present {
		if _, ok := props[k]; !ok {
			t.Errorf("%s missing from %v", k, props)
		}
	}
	for _, k := range absent {
		if v, ok := props[k]; ok {
			t.Errorf("%s = %v was sent", k, v)
		}
	}
}

// A shared prop's wrapper means what it means on a page: Always survives a
// partial reload, Optional and Defer wait to be asked for, Once is sent once,
// and Merge and Scroll are listed for merging. They were passed to the
// protocol untranslated, which resolved each as a plain value.
func TestSharedPropsKeepTheirWrappers(t *testing.T) {
	n := &sharedEvaluations{}
	h, version := bootSharedProps(t, n, nil)

	t.Run("full visit", func(t *testing.T) {
		page := visitDashboard(t, h, nil)
		assertKeys(t, page.Props(),
			[]string{"page", "shAlways", "shOnce", "shMerge", "ctxAlways", "ctxOnce", "ctxMerge", "ctxScroll"},
			[]string{"shOptional", "shDefer", "ctxOptional", "ctxDefer", "Hidden"})
		if n.optional.Load()+n.deferred.Load()+n.ctxOptional.Load()+n.ctxDeferred.Load() != 0 {
			t.Errorf("a lazy shared prop was evaluated on a full visit: optional=%d defer=%d ctxOptional=%d ctxDefer=%d",
				n.optional.Load(), n.deferred.Load(), n.ctxOptional.Load(), n.ctxDeferred.Load())
		}
		if got := page.DeferredProps()["late"]; !slices.Equal(got, []string{"shDefer"}) {
			t.Errorf("deferredProps[late] = %v", got)
		}
		if got := page.DeferredProps()["default"]; !slices.Equal(got, []string{"ctxDefer"}) {
			t.Errorf("deferredProps[default] = %v", got)
		}
		merge := page.MergeProps()
		for _, k := range []string{"shMerge", "ctxMerge", "ctxScroll.data"} {
			if !slices.Contains(merge, k) {
				t.Errorf("mergeProps = %v, want %s in it", merge, k)
			}
		}
	})

	t.Run("partial reload of the page's own prop", func(t *testing.T) {
		n.optional.Store(0)
		n.ctxOptional.Store(0)
		page := visitDashboard(t, h, inertiaHeader(version,
			"X-Inertia-Partial-Component", "Dashboard",
			"X-Inertia-Partial-Data", "page"))
		assertKeys(t, page.Props(),
			[]string{"page", "shAlways", "ctxAlways"},
			[]string{"shOptional", "shDefer", "shOnce", "shMerge", "ctxOptional", "ctxDefer", "ctxOnce", "ctxMerge"})
		if n.optional.Load()+n.ctxOptional.Load() != 0 {
			t.Error("an optional shared prop was evaluated for a reload that did not ask for it")
		}
	})

	t.Run("partial reload asking for the lazy ones", func(t *testing.T) {
		n.optional.Store(0)
		n.deferred.Store(0)
		n.ctxOptional.Store(0)
		n.ctxDeferred.Store(0)
		page := visitDashboard(t, h, inertiaHeader(version,
			"X-Inertia-Partial-Component", "Dashboard",
			"X-Inertia-Partial-Data", "shOptional,shDefer,ctxOptional,ctxDefer,shOnce,ctxOnce"))
		props := page.Props()
		for k, want := range map[string]string{
			"shOptional": "optional", "shDefer": "deferred", "ctxOptional": "ctx optional",
			"ctxDefer": "ctx deferred", "shOnce": "once", "ctxOnce": "ctx once",
		} {
			if props[k] != want {
				t.Errorf("%s = %v, want %q", k, props[k], want)
			}
		}
		if n.optional.Load() != 1 || n.deferred.Load() != 1 || n.ctxOptional.Load() != 1 || n.ctxDeferred.Load() != 1 {
			t.Errorf("evaluated optional=%d defer=%d ctxOptional=%d ctxDefer=%d, want 1 each",
				n.optional.Load(), n.deferred.Load(), n.ctxOptional.Load(), n.ctxDeferred.Load())
		}
	})
}

// GetProps hands back what was set — this package's wrappers, not the
// protocol implementation's.
func TestGetPropsReturnsThePropsAsSet(t *testing.T) {
	ctx := SetProps(httptest.NewRequest(http.MethodGet, "/", nil).Context(), ctxShared{Always: Always(1)})
	ctx = SetProp(ctx, "optional", Optional(2))
	props := GetProps(ctx)
	if _, ok := props["ctxAlways"].(AlwaysProp); !ok {
		t.Errorf("ctxAlways = %T, want inertia.AlwaysProp", props["ctxAlways"])
	}
	if _, ok := props["optional"].(OptionalProp); !ok {
		t.Errorf("optional = %T, want inertia.OptionalProp", props["optional"])
	}
	if _, ok := props["Hidden"]; ok {
		t.Error("a json:\"-\" field was set as a prop")
	}
}

// SetProps cannot return an error, so props it cannot read fail the render
// that would have sent them, naming the type.
func TestSetPropsWithUnreadablePropsFailsTheRender(t *testing.T) {
	n := &sharedEvaluations{}
	h, _ := bootSharedProps(t, n, []string{"not", "props"})
	r := httptest.NewRequest(http.MethodGet, "/dashboard", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("status %d, want 500:\n%s", w.Code, w.Body)
	}
	if strings.Contains(w.Body.String(), `"component":"Dashboard"`) {
		t.Errorf("the page was rendered without the props middleware set:\n%s", w.Body)
	}
}

func TestSetPropsReadsWhatRespondReads(t *testing.T) {
	ctx := httptest.NewRequest(http.MethodGet, "/", nil).Context()
	if err, _ := SetProps(ctx, []string{"x"}).Value(setPropsErrorKey{}).(error); err == nil || !strings.Contains(err.Error(), "[]string") {
		t.Errorf("SetProps(slice) recorded %v, want an error naming the type", err)
	}
	bad := SetProps(ctx, 7)
	good := SetProps(bad, &ctxShared{Once: Once(1)})
	if err, _ := good.Value(setPropsErrorKey{}).(error); err != nil {
		t.Errorf("props that could be read did not replace ones that could not: %v", err)
	}
	if _, ok := GetProps(good)["ctxOnce"]; !ok {
		t.Errorf("GetProps = %v", GetProps(good))
	}
	if got := GetProps(SetProps(ctx, app.M{"a": 1})); got["a"] != 1 {
		t.Errorf("app.M props = %v", got)
	}
	if got := GetProps(SetProps(ctx, nil)); len(got) != 0 {
		t.Errorf("nil props = %v", got)
	}
}
