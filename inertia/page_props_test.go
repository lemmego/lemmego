package inertia

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"lemmego.org/app"
)

// ---------------------------------------------------------------------------
// Keys and values: a struct's props are what json.Marshal writes for it
// ---------------------------------------------------------------------------

type propsBase struct {
	Title  string `json:"title"`
	Locale string `json:"-"`
}

type propsMeta struct {
	Canonical string `json:"canonical"`
}

type propsShadow struct {
	Title string `json:"title"` // deeper than propsBase's, so it loses
	Depth int    `json:"depth"`
}

type propsNested struct {
	propsShadow
}

// propsLeft and propsRight both promote Twin to the same depth, which makes
// the name ambiguous: encoding/json sends neither.
type propsLeft struct {
	Twin string
}

type propsRight struct {
	Twin string
}

type propsBoard struct {
	ID   int      `json:"id"`
	Name string   `json:"name"`
	Tags []string `json:"tags,omitempty"`
}

// propsStamp has a pointer-receiver MarshalJSON, which encoding/json uses only
// where it can take the field's address.
type propsStamp struct{ At string }

func (s *propsStamp) MarshalJSON() ([]byte, error) { return json.Marshal("at " + s.At) }

type propsZeroer struct{ N int }

func (z propsZeroer) IsZero() bool { return z.N < 0 }

type propsUnexported struct {
	Hidden string `json:"hidden"`
}

type propsShape struct {
	propsBase
	*propsMeta
	propsNested
	propsLeft
	propsRight
	propsUnexported

	Board    propsBoard        `json:"board"`
	Count    int               `json:"count,string"`
	Label    string            `json:"label,string"`
	Ratio    *float64          `json:"ratio,string"`
	Note     string            `json:"note,omitempty"`
	Empty    []string          `json:"empty,omitempty"`
	Gone     *propsBoard       `json:"gone,omitempty"`
	When     time.Time         `json:"when,omitzero"`
	Custom   propsZeroer       `json:"custom,omitzero"`
	Stamp    propsStamp        `json:"stamp"`
	Untagged string            // keeps its Go name
	Bad      string            `json:"a\"b"` // not a name encoding/json takes
	Dash     string            `json:"-,"`   // the key "-"
	Any      any               `json:"any"`
	Settings map[string]string `json:"settings"`
	secret   string
}

type PropsTags []string

type propsTaggedMirror struct {
	Reflection string `json:"Mirror"`
}

type propsUntaggedMirror struct {
	Mirror string
}

type propsCounted struct {
	N int `json:"n"`
}

// propsOddities holds what the two implementations of encoding/json might
// read differently: tag names with reserved characters, a single-quoted
// name, embedded non-structs, and embedded structs with a name or options.
type propsOddities struct {
	PropsTags
	propsTaggedMirror
	propsUntaggedMirror
	propsCounted  `json:"counted"`
	*propsBoard   `json:",omitempty"`
	Spaced        int    `json:"a b"`
	Slashed       int    `json:"x\\y"`
	Quoted        int    `json:"'q,uoted'"`
	Unicode       int    `json:"héllo"`
	Options       int    `json:",omitempty"`
	BadCase       int    `json:"bad,omitEmpty"`
	Pointer       *int   `json:"pointer,string,omitempty"`
	NilPointer    *int   `json:"nil_pointer,string"`
	QuotedText    string `json:"quoted_text,string"`
	unexportedTag int
}

func TestAStructsPropsAreTheKeysAndValuesJSONMarshalWrites(t *testing.T) {
	ratio := 0.5
	seven := 7
	cases := map[string]any{
		"oddities, zero":   propsOddities{},
		"oddities, filled": &propsOddities{PropsTags: PropsTags{"t"}, propsTaggedMirror: propsTaggedMirror{"tagged"}, propsUntaggedMirror: propsUntaggedMirror{"untagged"}, propsCounted: propsCounted{3}, propsBoard: &propsBoard{ID: 4, Name: "b"}, Spaced: 1, Slashed: 2, Quoted: 3, Unicode: 4, Options: 5, BadCase: 6, Pointer: &seven, QuotedText: "<q>", unexportedTag: 8},
		"zero":             propsShape{},
		"pointer, filled":  &propsShape{propsBase: propsBase{Title: "Roadmap", Locale: "en"}, propsMeta: &propsMeta{Canonical: "/b/1"}, propsNested: propsNested{propsShadow{Title: "shadowed", Depth: 2}}, propsLeft: propsLeft{"l"}, propsRight: propsRight{"r"}, propsUnexported: propsUnexported{"h"}, Board: propsBoard{ID: 1, Name: "<Ideas>", Tags: []string{"a"}}, Count: 7, Label: `say "hi"`, Ratio: &ratio, Note: "n", Empty: []string{"e"}, Gone: &propsBoard{ID: 2}, When: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), Custom: propsZeroer{-1}, Stamp: propsStamp{"noon"}, Untagged: "u", Bad: "b", Dash: "d", Any: []int{1}, Settings: map[string]string{"k": "v"}, secret: "s"},
		"value, filled":    propsShape{propsBase: propsBase{Title: "Roadmap"}, Custom: propsZeroer{3}, Stamp: propsStamp{"noon"}},
	}
	for name, props := range cases {
		t.Run(name, func(t *testing.T) {
			want, err := json.Marshal(props)
			if err != nil {
				t.Fatal(err)
			}
			got, err := pageProps(props)
			if err != nil {
				t.Fatal(err)
			}
			gotJSON, err := json.Marshal(got)
			if err != nil {
				t.Fatal(err)
			}
			assertSameObject(t, gotJSON, want)
		})
	}
}

// assertSameObject compares two JSON objects key by key, each value byte for
// byte. A map's keys come out sorted and a struct's in field order, which is
// the only difference allowed.
func assertSameObject(t *testing.T, got, want []byte) {
	t.Helper()
	var g, w map[string]json.RawMessage
	if err := json.Unmarshal(got, &g); err != nil {
		t.Fatalf("got is not an object: %v\n%s", err, got)
	}
	if err := json.Unmarshal(want, &w); err != nil {
		t.Fatalf("want is not an object: %v\n%s", err, want)
	}
	for k, wv := range w {
		gv, ok := g[k]
		if !ok {
			t.Errorf("key %q missing (want %s)", k, wv)
			continue
		}
		if !bytes.Equal(gv, wv) {
			t.Errorf("key %q = %s, want %s", k, gv, wv)
		}
	}
	for k, gv := range g {
		if _, ok := w[k]; !ok {
			t.Errorf("key %q = %s is not one json.Marshal writes", k, gv)
		}
	}
}

type propsSelfMarshaling struct{ Name string }

func (p propsSelfMarshaling) MarshalJSON() ([]byte, error) {
	return []byte(`{"display": "` + p.Name + `", "n": [1, 2]}`), nil
}

type propsText struct{}

func (propsText) MarshalText() ([]byte, error) { return []byte("x"), nil }

func TestPagePropsAcceptsMapsStructsAndNothingElse(t *testing.T) {
	for name, props := range map[string]any{
		"nil":                nil,
		"nil map":            map[string]any(nil),
		"nil pointer":        (*propsShape)(nil),
		"app.M":              app.M{"a": 1},
		"map[string]string":  map[string]string{"a": "1"},
		"named string keys":  map[propsKey]int{"a": 1},
		"self-marshaling":    propsSelfMarshaling{Name: "Ada"},
		"anonymous struct":   struct{ A int }{1},
		"pointer to struct":  &struct{ A int }{1},
		"struct with no key": struct{ a int }{1},
	} {
		got, err := pageProps(props)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		gotJSON, _ := json.Marshal(got)
		want, _ := json.Marshal(props)
		if string(want) == "null" {
			want = []byte("{}")
		}
		var g, w any
		_ = json.Unmarshal(gotJSON, &g)
		_ = json.Unmarshal(want, &w)
		if !reflect.DeepEqual(g, w) {
			t.Errorf("%s: props %s, want %s", name, gotJSON, want)
		}
	}

	for name, props := range map[string]any{
		"int keys":       map[int]any{1: 1},
		"slice":          []any{1},
		"string":         "props",
		"pointer to map": &map[string]any{},
		"text marshaler": propsText{},
	} {
		if _, err := pageProps(props); err == nil {
			t.Errorf("%s: no error for props of type %T", name, props)
		} else if !strings.Contains(err.Error(), "page props of type") {
			t.Errorf("%s: error %q does not name the type", name, err)
		}
	}
}

type propsKey string

// The plan is built once per type and shared, which is the point of it.
func TestAPropsPlanIsBuiltOncePerType(t *testing.T) {
	type once struct {
		A int `json:"a"`
	}
	t1 := reflect.TypeFor[once]()
	propsPlans.Delete(t1)
	if _, err := pageProps(once{1}); err != nil {
		t.Fatal(err)
	}
	first, ok := propsPlans.Load(t1)
	if !ok {
		t.Fatal("no plan was cached for the type")
	}
	if _, err := pageProps(&once{2}); err != nil {
		t.Fatal(err)
	}
	if second, _ := propsPlans.Load(t1); second != first {
		t.Fatal("the plan was rebuilt for a second page of the same type")
	}
}

func TestRespondLeavesTheCallersMapAlone(t *testing.T) {
	props := map[string]any{"a": 1}
	gProps, err := pageProps(props)
	if err != nil {
		t.Fatal(err)
	}
	gProps["errors"] = "x"
	if _, ok := props["errors"]; ok {
		t.Fatal("the caller's map was written to")
	}
}

// ---------------------------------------------------------------------------
// Responses: a struct page and the equivalent map page are byte-identical
// ---------------------------------------------------------------------------

// boardShared is embedded, so its fields are top-level props.
type boardShared struct {
	Title string `json:"title"` // clashes with a shared prop: the page wins
}

type boardPage struct {
	boardShared
	Board    propsBoard   `json:"board"`
	Note     string       `json:"note,omitempty"`
	Stats    OptionalProp `json:"stats"`
	Feed     func() any   `json:"feed"`
	Comments DeferProp    `json:"comments"`
	Activity MergeProps   `json:"activity"`
	Viewer   AlwaysProp   `json:"viewer"`
	Intro    OnceProp     `json:"intro"`
	Ideas    ScrollProp   `json:"ideas"`
	// Several props in each of the page's lists, which are sorted by key.
	Pinned    MergeProps `json:"pinned"`
	Reactions MergeProps `json:"reactions"`
	Notes     DeferProp  `json:"notes"`
	Votes     ScrollProp `json:"votes"`
}

// lazyCounts counts how many times each lazy prop was evaluated.
type lazyCounts struct{ stats, feed, comments atomic.Int32 }

func (n *lazyCounts) reset() { n.stats.Store(0); n.feed.Store(0); n.comments.Store(0) }

func (n *lazyCounts) String() string {
	return fmt.Sprintf("stats=%d feed=%d comments=%d", n.stats.Load(), n.feed.Load(), n.comments.Load())
}

func boardAsStruct(n *lazyCounts) boardPage {
	return boardPage{
		boardShared: boardShared{Title: "Roadmap"},
		Board:       propsBoard{ID: 1, Name: "Ideas & <things>"},
		Stats:       Optional(func() any { n.stats.Add(1); return map[string]int{"votes": 3} }),
		Feed:        func() any { n.feed.Add(1); return []string{"posted"} },
		Comments:    Defer(func() any { n.comments.Add(1); return []string{"first"} }, "side"),
		Activity:    DeepMerge(map[string]int{"a": 1}),
		Viewer:      Always(map[string]any{"id": 9}),
		Intro:       Once("hello"),
		Ideas:       Scroll([]string{"a", "b"}, WithMetadata(ScrollMetadata{PageName: "page", CurrentPage: 1, NextPage: 2})),
		Pinned:      Merge(map[string]any{"top": []int{1}}).Prepend("top").MatchOn("id"),
		Reactions:   DeepMerge(map[string]int{"b": 2}),
		Notes:       Defer(func() any { return []string{"note"} }, "side"),
		Votes:       Scroll([]int{1}),
	}
}

func boardAsMap(n *lazyCounts) map[string]any {
	s := boardAsStruct(n)
	return map[string]any{
		"title":     s.Title,
		"board":     s.Board,
		"stats":     s.Stats,
		"feed":      s.Feed,
		"comments":  s.Comments,
		"activity":  s.Activity,
		"viewer":    s.Viewer,
		"intro":     s.Intro,
		"ideas":     s.Ideas,
		"pinned":    s.Pinned,
		"reactions": s.Reactions,
		"notes":     s.Notes,
		"votes":     s.Votes,
	}
}

// stubFlash is a FlashProvider whose session always holds the same
// validation errors and flash data, as the request after a failed form post
// would.
type stubFlash struct {
	errors ValidationErrors
	flash  Flash
}

func (s stubFlash) FlashErrors(context.Context, ValidationErrors) error { return nil }
func (s stubFlash) GetErrors(context.Context) (ValidationErrors, error) { return s.errors, nil }
func (s stubFlash) Flash(context.Context, Flash) error                  { return nil }
func (s stubFlash) GetFlash(context.Context) (Flash, error)             { return s.flash, nil }
func (s stubFlash) ShouldClearHistory(context.Context) (bool, error)    { return false, nil }
func (s stubFlash) FlashClearHistory(context.Context) error             { return nil }

type typedPropsApp struct {
	handler http.Handler
	counts  *lazyCounts
	version string
}

// bootTypedProps boots an application whose /boards/1 renders Board/Show
// either from boardPage or from the equivalent map, chosen by the X-Props
// request header, so both answer at the same URL.
func bootTypedProps(t *testing.T, ssrURL string, flash FlashProvider) *typedPropsApp {
	t.Helper()
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.MkdirAll(filepath.Join(dir, "public", "build"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "public", "build", "manifest.json"), []byte(`{"v":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(dir, "root.html")
	if err := os.WriteFile(root, []byte("<!doctype html><html><head>{{ .inertiaHead }}</head><body>{{ .inertia }}</body></html>"), 0o600); err != nil {
		t.Fatal(err)
	}
	vars := map[string]string{"APP_NAME": "typed", "APP_ENV": "test", EnvDevTools: "false", EnvSSR: "false", EnvSSRURL: ""}
	if ssrURL != "" {
		vars[EnvSSR], vars[EnvSSRURL] = "true", ssrURL
	}
	provider := &Provider{Configure: func(cfg *Config, _ *app.ConfigContext) { cfg.RootTemplate = root }}
	if flash != nil {
		provider.Options = []Option{WithFlashProvider(flash)}
	}

	counts := &lazyCounts{}
	a := app.Configure(app.WithEnv(vars),
		app.WithProviders([]app.Provider{provider}),
		app.WithRoutes([]app.RouteCallback{func(a app.App) {
			a.Router().Get("/boards/1", func(c app.Context) error {
				in := Get(c.App())
				in.ShareProp("title", "shared title")
				in.ShareProp("locale", "en")
				r := c.Request()
				c.SetRequest(r.WithContext(SetProps(r.Context(), map[string]any{"auth": map[string]any{"user": "ada"}, "board": "context board"})))
				switch r.Header.Get("X-Props") {
				case "struct":
					return Respond(c, "Board/Show", boardAsStruct(counts))
				case "pointer":
					page := boardAsStruct(counts)
					return Respond(c, "Board/Show", &page)
				default:
					return Respond(c, "Board/Show", boardAsMap(counts))
				}
			})
		}}))
	if err := a.Boot(); err != nil {
		t.Fatal(err)
	}
	in, ok := app.Lookup[*Inertia](a)
	if !ok {
		t.Fatal("no Inertia instance was registered")
	}
	ta := &typedPropsApp{handler: a.Handler(), counts: counts, version: in.Version()}
	if ta.version == "" {
		t.Fatal("the build has no asset version")
	}
	return ta
}

func (ta *typedPropsApp) serve(t *testing.T, mode string, header http.Header) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(http.MethodGet, "/boards/1", nil)
	for k, v := range header {
		r.Header[k] = v
	}
	r.Header.Set("X-Props", mode)
	w := httptest.NewRecorder()
	ta.handler.ServeHTTP(w, r)
	return w
}

// compare serves one request as the map page and as the struct page, by
// value and by pointer, and requires the same status, headers and body from
// each, and the same lazy props evaluated. It returns the map page's body and
// what was evaluated for it.
func (ta *typedPropsApp) compare(t *testing.T, header http.Header) (string, string) {
	t.Helper()
	ta.counts.reset()
	want := ta.serve(t, "map", header)
	evaluated := ta.counts.String()
	if want.Code >= 500 {
		t.Fatalf("map page: status %d\n%s", want.Code, want.Body)
	}
	for _, mode := range []string{"struct", "pointer"} {
		ta.counts.reset()
		got := ta.serve(t, mode, header)
		if got.Code != want.Code {
			t.Errorf("%s page: status %d, map page %d", mode, got.Code, want.Code)
		}
		if !reflect.DeepEqual(got.Header(), want.Header()) {
			t.Errorf("%s page: headers %v\nmap page: %v", mode, got.Header(), want.Header())
		}
		if !bytes.Equal(got.Body.Bytes(), want.Body.Bytes()) {
			t.Errorf("%s page body:\n%s\nmap page body:\n%s", mode, got.Body, want.Body)
		}
		if got := ta.counts.String(); got != evaluated {
			t.Errorf("%s page evaluated %s, map page %s", mode, got, evaluated)
		}
	}
	return want.Body.String(), evaluated
}

func inertiaHeader(version string, kv ...string) http.Header {
	h := http.Header{}
	h.Set("X-Inertia", "true")
	h.Set("X-Inertia-Version", version)
	for i := 0; i+1 < len(kv); i += 2 {
		h.Set(kv[i], kv[i+1])
	}
	return h
}

func TestAStructPageAndAMapPageAreTheSameResponse(t *testing.T) {
	ta := bootTypedProps(t, "", nil)

	t.Run("full HTML visit", func(t *testing.T) {
		body, evaluated := ta.compare(t, nil)
		page := AssertFromString(t, body)
		props := page.Props()
		// The page's own title beats the shared one, and the page's board
		// beats the one middleware put on the context.
		if props["title"] != "Roadmap" || props["locale"] != "en" {
			t.Errorf("shared props: title=%v locale=%v", props["title"], props["locale"])
		}
		if b, _ := props["board"].(map[string]any); b == nil || b["name"] != "Ideas & <things>" {
			t.Errorf("board = %v, want the page's", props["board"])
		}
		if _, ok := props["stats"]; ok {
			t.Error("an optional prop was sent on the first visit")
		}
		if _, ok := props["comments"]; ok {
			t.Error("a deferred prop was sent on the first visit")
		}
		if got := page.DeferredProps()["side"]; !slices.Equal(got, []string{"comments", "notes"}) {
			t.Errorf("deferredProps = %v", page.DeferredProps())
		}
		if evaluated != "stats=0 feed=1 comments=0" {
			t.Errorf("evaluated %s on a first visit", evaluated)
		}
	})

	t.Run("Inertia JSON visit", func(t *testing.T) {
		body, _ := ta.compare(t, inertiaHeader(ta.version))
		page := AssertFromString(t, body)
		if page.Component() != "Board/Show" {
			t.Fatalf("not a JSON page: %s", body)
		}
		if got := page.DeepMergeProps(); !slices.Equal(got, []string{"activity", "reactions"}) {
			t.Errorf("deepMergeProps = %v", got)
		}
		if got := page.MergeProps(); !slices.Equal(got, []string{"ideas.data", "votes.data"}) {
			t.Errorf("mergeProps = %v", got)
		}
		if page.ScrollProps()["ideas"]["pageName"] != "page" {
			t.Errorf("scrollProps = %v", page.ScrollProps())
		}
	})

	t.Run("stale asset version", func(t *testing.T) {
		body, _ := ta.compare(t, inertiaHeader("stale"))
		_ = body
	})

	t.Run("partial reload with only", func(t *testing.T) {
		body, evaluated := ta.compare(t, inertiaHeader(ta.version,
			"X-Inertia-Partial-Component", "Board/Show",
			"X-Inertia-Partial-Data", "stats,comments"))
		props := AssertFromString(t, body).Props()
		for _, key := range []string{"stats", "comments", "viewer", "errors"} {
			if _, ok := props[key]; !ok {
				t.Errorf("%s missing from a reload of only stats,comments: %v", key, props)
			}
		}
		for _, key := range []string{"feed", "board", "title", "intro"} {
			if _, ok := props[key]; ok {
				t.Errorf("%s sent in a reload of only stats,comments", key)
			}
		}
		if evaluated != "stats=1 feed=0 comments=1" {
			t.Errorf("evaluated %s", evaluated)
		}
	})

	t.Run("partial reload with except", func(t *testing.T) {
		body, evaluated := ta.compare(t, inertiaHeader(ta.version,
			"X-Inertia-Partial-Component", "Board/Show",
			"X-Inertia-Partial-Except", "feed,viewer"))
		props := AssertFromString(t, body).Props()
		if _, ok := props["feed"]; ok {
			t.Error("an excluded func prop was sent")
		}
		if _, ok := props["viewer"]; !ok {
			t.Error("an always prop was dropped by except")
		}
		if evaluated != "stats=1 feed=0 comments=1" {
			t.Errorf("evaluated %s", evaluated)
		}
	})

	t.Run("partial reload of another component", func(t *testing.T) {
		ta.compare(t, inertiaHeader(ta.version,
			"X-Inertia-Partial-Component", "Other/Page",
			"X-Inertia-Partial-Data", "stats"))
	})
}

func TestAStructPageAndAMapPageCarryTheSameValidationErrorsAndFlash(t *testing.T) {
	ta := bootTypedProps(t, "", stubFlash{
		errors: ValidationErrors{"title": "The title is required."},
		flash:  Flash{"notice": "Saved"},
	})
	for name, header := range map[string]http.Header{
		"HTML":           nil,
		"JSON":           inertiaHeader(ta.version),
		"partial reload": inertiaHeader(ta.version, "X-Inertia-Partial-Component", "Board/Show", "X-Inertia-Partial-Data", "stats"),
	} {
		t.Run(name, func(t *testing.T) {
			body, _ := ta.compare(t, header)
			if !strings.Contains(body, "The title is required.") || !strings.Contains(body, "Saved") {
				t.Errorf("the errors or the flash were not sent:\n%s", body)
			}
		})
	}
}

func TestAStructPageAndAMapPageSendTheRendererTheSamePage(t *testing.T) {
	var mu sync.Mutex
	var bodies []string
	renderer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(b))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"head":["<title>Board</title>"],"body":"<div id=\"app\" data-server-rendered=\"true\">Board</div>"}`))
	}))
	defer renderer.Close()

	ta := bootTypedProps(t, renderer.URL, nil)
	body, _ := ta.compare(t, nil)
	if !strings.Contains(body, `data-server-rendered="true"`) {
		t.Fatalf("the page was not server-rendered:\n%s", body)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(bodies) != 3 {
		t.Fatalf("the renderer was asked %d times, want 3", len(bodies))
	}
	for i, b := range bodies[1:] {
		if b != bodies[0] {
			t.Errorf("render request %d:\n%s\nmap page's:\n%s", i+1, b, bodies[0])
		}
	}
	if !strings.Contains(bodies[0], `"component":"Board/Show"`) || !strings.Contains(bodies[0], `"title":"Roadmap"`) {
		t.Errorf("the renderer was not sent the page: %s", bodies[0])
	}
}

func TestRespondRefusesPropsItCannotReadKeysFrom(t *testing.T) {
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
	var got error
	a := app.Configure(app.WithEnv(map[string]string{"APP_NAME": "typed", "APP_ENV": "test", EnvDevTools: "false", EnvSSR: "false", EnvSSRURL: ""}),
		app.WithProviders([]app.Provider{&Provider{Configure: func(cfg *Config, _ *app.ConfigContext) { cfg.RootTemplate = root }}}),
		app.WithRoutes([]app.RouteCallback{func(a app.App) {
			a.Router().Get("/", func(c app.Context) error {
				got = Respond(c, "Home", []string{"not", "props"})
				return got
			})
		}}))
	if err := a.Boot(); err != nil {
		t.Fatal(err)
	}
	a.Handler().ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
	if got == nil || !strings.Contains(got.Error(), "[]string") {
		t.Fatalf("Respond(slice) error = %v, want one naming the type", got)
	}
}
