package inertia

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"lemmego.org/app"
	"lemmego.org/config"
)

// afterFlush, when set, runs in the /stream handler right after it flushes.
var afterFlush func()

// bootDevTools boots an application with the Inertia provider and a few
// routes, in the given environment and with extra variables set, and returns
// its handler. Server-side rendering is off: there is no renderer here.
func bootDevTools(t *testing.T, env string, opts DevToolsOptions, extra ...map[string]string) http.Handler {
	t.Helper()
	vars := map[string]string{"APP_NAME": "devtools", "APP_ENV": env, EnvDevTools: "", EnvSSR: "false", EnvSSRURL: ""}
	for _, more := range extra {
		for key, value := range more {
			vars[key] = value
		}
	}
	// The provider versions assets from ./public/build/manifest.json.
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.MkdirAll(filepath.Join(dir, "public", "build"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "public", "build", "manifest.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(dir, "root.html")
	if err := os.WriteFile(root, []byte("<!doctype html><html><body>{{ .inertia }}</body></html>"), 0o600); err != nil {
		t.Fatal(err)
	}
	provider := &Provider{Configure: func(cfg *Config, _ *app.ConfigContext) { cfg.RootTemplate = root }, DevTools: opts}
	a := app.Configure(app.WithEnv(vars),
		app.WithProviders([]app.Provider{provider}),
		app.WithRoutes([]app.RouteCallback{func(a app.App) {
			a.Router().Get("/dashboard", func(c app.Context) error {
				Get(c.App()).ShareProp("locale", "en")
				return Get(c.App()).Respond(c, "Dashboard", map[string]any{
					"user":  map[string]any{"name": "Ada", "password": "hunter2"},
					"stats": Defer(func() any { return 1 }, "slow"),
				})
			})
			a.Router().Post("/login", func(c app.Context) error {
				body, _ := io.ReadAll(c.Request().Body)
				return c.JSON(app.M{"received": string(body)})
			})
			a.Router().Get("/api/ping", func(c app.Context) error {
				return c.JSON(app.M{"ok": true, "token": "abc"})
			})
			a.Router().Get("/stream", func(c app.Context) error {
				w := c.ResponseWriter()
				w.Header().Set("Content-Type", "text/html")
				_, _ = w.Write([]byte("<html><body>part"))
				http.NewResponseController(w).Flush()
				if afterFlush != nil {
					afterFlush()
				}
				_, _ = w.Write([]byte("</body></html>"))
				return nil
			})
		}}))
	if err := a.Boot(); err != nil {
		t.Fatal(err)
	}
	return a.Handler()
}

func serve(h http.Handler, r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func inertiaRequest(method, target string, body io.Reader) *http.Request {
	r := httptest.NewRequest(method, target, body)
	r.Header.Set("X-Inertia", "true")
	return r
}

// fetchEntry reads an entry back through the read API, as the extension does.
func fetchEntry(t *testing.T, h http.Handler, id string) map[string]any {
	t.Helper()
	w := serve(h, httptest.NewRequest(http.MethodGet, devToolsEntriesPath+"/"+id, nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET entry %s = %d: %s", id, w.Code, w.Body.String())
	}
	var entry map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &entry); err != nil {
		t.Fatalf("entry is not JSON: %v", err)
	}
	return entry
}

func meta(entry map[string]any) map[string]any { return entry["__meta"].(map[string]any) }

// The first page load names its entry in a header and in a script the
// extension's content script reads, and the entry describes the page.
func TestDevToolsRecordsTheFirstPageLoad(t *testing.T) {
	h := bootDevTools(t, "development", DevToolsOptions{})
	w := serve(h, httptest.NewRequest(http.MethodGet, "/dashboard?token=reset-me", nil))

	id := w.Header().Get(HeaderDevToolsID)
	if len(id) != 26 {
		t.Fatalf("X-Inertia-Devtools-Id = %q, want a ULID", id)
	}
	if got := w.Header().Get(HeaderDevToolsParentOut); got != id {
		t.Errorf("Parent-Out = %q, want the entry's own id for a new batch", got)
	}
	script := `<script data-inertia-devtools-id type="application/json">"` + id + `"</script></body>`
	if !strings.Contains(w.Body.String(), script) {
		t.Fatalf("page lacks the discovery script before </body>:\n%s", w.Body.String())
	}
	if got := w.Header().Get("Content-Length"); got != strconv.Itoa(w.Body.Len()) {
		t.Errorf("Content-Length = %q for a %d-byte body", got, w.Body.Len())
	}

	entry := fetchEntry(t, h, id)
	m := meta(entry)
	if m["requestType"] != "initial" || m["component"] != "Dashboard" || m["status"] != float64(200) || m["method"] != "GET" {
		t.Errorf("__meta = %v", m)
	}
	if url := m["url"].(string); !strings.HasSuffix(url, "/dashboard?token=%5BREDACTED%5D") {
		t.Errorf("url = %q, want the token query parameter redacted", url)
	}
	for _, key := range []string{"tabUuid", "batchId", "serverTimingMs", "redirectLocation", "visitId"} {
		if _, present := m[key]; !present {
			t.Errorf("__meta lacks required key %q", key)
		}
	}
	user := entry["propValues"].(map[string]any)["user"].(map[string]any)
	if user["password"] != "[REDACTED]" || user["name"] != "Ada" {
		t.Errorf("propValues.user = %v, want the password redacted and the name kept", user)
	}
	props := entry["props"].(map[string]any)
	if locale := props["locale"].(map[string]any); locale["shared"] != true {
		t.Errorf("props.locale = %v, want it marked shared", locale)
	}
	if user := props["user"].(map[string]any); user["shared"] != false {
		t.Errorf("props.user = %v, want it not shared", user)
	}
	if stats := props["stats"].(map[string]any); stats["inertiaType"] != "defer" || stats["deferGroup"] != "slow" {
		t.Errorf("props.stats = %v, want a deferred prop in group slow", stats)
	}
	route := entry["route"].(map[string]any)
	if route["uri"] != "/dashboard" || !strings.Contains(route["action"].(string), "bootDevTools") {
		t.Errorf("route = %v, want the matched path and its handler", route)
	}
	if body := entry["http"].(map[string]any)["responseBody"].(map[string]any); body["status"] != "present" {
		t.Errorf("responseBody = %v, want the page object", body)
	}
}

// A follow-up visit carries the batch root as its parent, and the response
// keeps pointing at that root; the tab and visit ids are stored.
func TestDevToolsKeepsABatchFlat(t *testing.T) {
	h := bootDevTools(t, "development", DevToolsOptions{})
	r := inertiaRequest(http.MethodGet, "/dashboard", nil)
	r.Header.Set(HeaderDevToolsParent, "ROOT")
	r.Header.Set(HeaderDevToolsTab, "tab-1")
	r.Header.Set(HeaderDevToolsVisit, "visit-1")
	r.Header.Set("X-Inertia-Partial-Component", "Dashboard")
	w := serve(h, r)

	if got := w.Header().Get(HeaderDevToolsParentOut); got != "ROOT" {
		t.Fatalf("Parent-Out = %q, want the batch root", got)
	}
	if strings.Contains(w.Body.String(), "data-inertia-devtools-id") {
		t.Error("an Inertia JSON response got the HTML discovery script")
	}
	m := meta(fetchEntry(t, h, w.Header().Get(HeaderDevToolsID)))
	if m["batchId"] != "ROOT" || m["tabUuid"] != "tab-1" || m["visitId"] != "visit-1" || m["requestType"] != "partial" {
		t.Errorf("__meta = %v", m)
	}
}

// A prefetch answers with its own id, because the page it fetched may never
// be visited and must not become the batch root.
func TestDevToolsPrefetchDoesNotMoveTheBatchRoot(t *testing.T) {
	h := bootDevTools(t, "development", DevToolsOptions{})
	r := inertiaRequest(http.MethodGet, "/dashboard", nil)
	r.Header.Set(HeaderDevToolsParent, "ROOT")
	r.Header.Set("Purpose", "prefetch")
	w := serve(h, r)
	id := w.Header().Get(HeaderDevToolsID)
	if got := w.Header().Get(HeaderDevToolsParentOut); got != id {
		t.Fatalf("Parent-Out = %q, want the prefetch's own id %q", got, id)
	}
	if m := meta(fetchEntry(t, h, id)); m["requestType"] != "prefetch" {
		t.Errorf("requestType = %v", m["requestType"])
	}
}

func TestDevToolsRequestTypes(t *testing.T) {
	cases := []struct {
		name    string
		inertia bool
		headers map[string]string
		page    bool
		want    string
	}{
		{"precognition", true, map[string]string{"Precognition": "true"}, true, "precognition"},
		{"initial", false, nil, true, "initial"},
		{"http", false, nil, false, "http"},
		{"deferred", true, map[string]string{HeaderDevToolsDeferred: "1", "X-Inertia-Partial-Component": "D"}, true, "deferred"},
		{"poll", true, map[string]string{HeaderDevToolsPoll: "1", "X-Inertia-Partial-Component": "D"}, true, "poll"},
		{"partial", true, map[string]string{"X-Inertia-Partial-Component": "D"}, true, "partial"},
		{"prefetch", true, map[string]string{"Purpose": "prefetch"}, true, "prefetch"},
		{"navigate", true, nil, true, "navigate"},
	}
	for _, tc := range cases {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		if tc.inertia {
			r.Header.Set("X-Inertia", "true")
		}
		for k, v := range tc.headers {
			r.Header.Set(k, v)
		}
		if got := requestType(r, tc.page); got != tc.want {
			t.Errorf("%s: requestType = %q, want %q", tc.name, got, tc.want)
		}
	}
}

// A plain JSON endpoint is recorded as http, with its body captured and
// redacted, and no page.
func TestDevToolsRecordsANonInertiaResponse(t *testing.T) {
	h := bootDevTools(t, "development", DevToolsOptions{})
	r := httptest.NewRequest(http.MethodGet, "/api/ping", nil)
	r.Header.Set("Cookie", "session=secret")
	w := serve(h, r)
	entry := fetchEntry(t, h, w.Header().Get(HeaderDevToolsID))
	if m := meta(entry); m["requestType"] != "http" || m["component"] != nil {
		t.Errorf("__meta = %v", m)
	}
	httpPart := entry["http"].(map[string]any)
	if cookie := httpPart["requestHeaders"].(map[string]any)["cookie"]; cookie != "[REDACTED]" {
		t.Errorf("cookie header = %v, want it redacted", cookie)
	}
	body := httpPart["responseBody"].(map[string]any)
	if body["status"] != "present" || body["value"].(map[string]any)["token"] != "[REDACTED]" {
		t.Errorf("responseBody = %v, want JSON with the token redacted", body)
	}
}

// The handler still reads the whole request body after the recorder has
// looked at it; a write that is not an Inertia visit is not captured.
func TestDevToolsLeavesTheRequestBodyForTheHandler(t *testing.T) {
	h := bootDevTools(t, "development", DevToolsOptions{})

	r := inertiaRequest(http.MethodPost, "/login", strings.NewReader(`{"email":"a@b.c","password":"x"}`))
	r.Header.Set("Content-Type", "application/json")
	w := serve(h, r)
	if !strings.Contains(w.Body.String(), `\"password\":\"x\"`) {
		t.Fatalf("handler saw %s, want the whole body", w.Body.String())
	}
	body := fetchEntry(t, h, w.Header().Get(HeaderDevToolsID))["http"].(map[string]any)["requestBody"].(map[string]any)
	if value := body["value"].(map[string]any); value["password"] != "[REDACTED]" || value["email"] != "a@b.c" {
		t.Errorf("requestBody = %v, want the password redacted", body)
	}

	plain := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader("a=1"))
	plain.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w = serve(h, plain)
	body = fetchEntry(t, h, w.Header().Get(HeaderDevToolsID))["http"].(map[string]any)["requestBody"].(map[string]any)
	if body["status"] != "omitted" || body["reason"] != "non-inertia-request" {
		t.Errorf("requestBody = %v, want it omitted for a non-Inertia write", body)
	}
}

// A response that flushes is a stream: it is passed through as written, not
// held for a script tag.
func TestDevToolsDoesNotHoldBackAStream(t *testing.T) {
	h := bootDevTools(t, "development", DevToolsOptions{})
	w := httptest.NewRecorder()
	var atFlush string
	afterFlush = func() { atFlush = w.Body.String() }
	t.Cleanup(func() { afterFlush = nil })
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/stream", nil))
	if atFlush != "<html><body>part" {
		t.Fatalf("at the flush the client had %q, want what was written so far", atFlush)
	}
	if w.Body.String() != "<html><body>part</body></html>" {
		t.Fatalf("body = %q, want the stream unchanged", w.Body.String())
	}
	body := fetchEntry(t, h, w.Header().Get(HeaderDevToolsID))["http"].(map[string]any)["responseBody"].(map[string]any)
	if body["reason"] != "streamed" {
		t.Errorf("responseBody = %v, want it omitted as streamed", body)
	}
}

// Sub-resources, listed paths and the endpoints themselves are not recorded.
func TestDevToolsExclusions(t *testing.T) {
	h := bootDevTools(t, "development", DevToolsOptions{Except: []string{"/api/*"}})
	image := httptest.NewRequest(http.MethodGet, "/dashboard", nil)
	image.Header.Set("Sec-Fetch-Dest", "image")
	for name, r := range map[string]*http.Request{
		"sub-resource": image,
		"listed path":  httptest.NewRequest(http.MethodGet, "/api/ping", nil),
		"endpoint":     httptest.NewRequest(http.MethodGet, devToolsEntriesPath, nil),
	} {
		if id := serve(h, r).Header().Get(HeaderDevToolsID); id != "" {
			t.Errorf("%s was recorded as %s", name, id)
		}
	}
}

// Nothing is recorded, and no endpoint exists, where DevTools is off.
func TestDevToolsIsOffInProductionByDefault(t *testing.T) {
	h := bootDevTools(t, "production", DevToolsOptions{})
	w := serve(h, httptest.NewRequest(http.MethodGet, "/dashboard", nil))
	if w.Header().Get(HeaderDevToolsID) != "" || strings.Contains(w.Body.String(), "data-inertia-devtools-id") {
		t.Fatal("production recorded a request")
	}
}

// Turned on outside development, entries are served only to whoever
// Authorize allows, and to nobody without it.
func TestDevToolsEndpointsNeedAuthorizationOutsideDevelopment(t *testing.T) {
	for _, tc := range []struct {
		name      string
		authorize func(app.Context) bool
		want      int
	}{
		{"no authorize", nil, http.StatusForbidden},
		{"refused", func(app.Context) bool { return false }, http.StatusForbidden},
		{"allowed", func(app.Context) bool { return true }, http.StatusOK},
	} {
		h := bootDevTools(t, "production", DevToolsOptions{Authorize: tc.authorize}, map[string]string{EnvDevTools: "true"})
		id := serve(h, httptest.NewRequest(http.MethodGet, "/api/ping", nil)).Header().Get(HeaderDevToolsID)
		if id == "" {
			t.Fatalf("%s: forced on, nothing was recorded", tc.name)
		}
		if got := serve(h, httptest.NewRequest(http.MethodGet, devToolsEntriesPath+"/"+id, nil)).Code; got != tc.want {
			t.Errorf("%s: GET entry = %d, want %d", tc.name, got, tc.want)
		}
		if got := serve(h, httptest.NewRequest(http.MethodGet, devToolsEntriesPath, nil)).Code; got != tc.want {
			t.Errorf("%s: GET entries = %d, want %d", tc.name, got, tc.want)
		}
	}
}

func TestDevToolsUnknownEntryIs404(t *testing.T) {
	h := bootDevTools(t, "development", DevToolsOptions{})
	for _, id := range []string{"01ARZ3NDEKTSV4RRFFQ69G5FAV", "not%20an%20id"} {
		if got := serve(h, httptest.NewRequest(http.MethodGet, devToolsEntriesPath+"/"+id, nil)).Code; got != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", id, got)
		}
	}
}

// The listing is every entry's __meta, newest first, filtered and paged.
func TestDevToolsListsEntriesNewestFirst(t *testing.T) {
	h := bootDevTools(t, "development", DevToolsOptions{})
	first := serve(h, httptest.NewRequest(http.MethodGet, "/dashboard", nil)).Header().Get(HeaderDevToolsID)
	time.Sleep(2 * time.Millisecond)
	second := serve(h, httptest.NewRequest(http.MethodGet, "/api/ping", nil)).Header().Get(HeaderDevToolsID)

	list := func(query string) []map[string]any {
		w := serve(h, httptest.NewRequest(http.MethodGet, devToolsEntriesPath+query, nil))
		var out []map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatalf("listing %q: %v: %s", query, err, w.Body.String())
		}
		return out
	}
	all := list("")
	if len(all) != 2 || all[0]["id"] != second || all[1]["id"] != first {
		t.Fatalf("listing = %v, want the two entries newest first", all)
	}
	if got := list("?component=Dashboard"); len(got) != 1 || got[0]["id"] != first {
		t.Errorf("component filter = %v", got)
	}
	if got := list("?type=http"); len(got) != 1 || got[0]["id"] != second {
		t.Errorf("type filter = %v", got)
	}
	if got := list("?exclude=http,initial"); len(got) != 0 {
		t.Errorf("exclude filter = %v", got)
	}
	if got := list("?offset=1&limit=1"); len(got) != 1 || got[0]["id"] != first {
		t.Errorf("offset/limit = %v", got)
	}
}

// Each tab keeps its own newest entries, and nothing outlives the TTL.
func TestDevToolsStoreLimitsEachTabAndExpires(t *testing.T) {
	store := newDevToolsStore(2, time.Hour)
	now := time.Now()
	tab := func(name string) *string { return &name }
	save := func(id string, tabID *string, at time.Time) {
		if err := store.save(devToolsEntry{Meta: devToolsMeta{ID: id, TabUUID: tabID, Utime: float64(at.UnixNano())}}, at); err != nil {
			t.Fatal(err)
		}
	}
	save("a1", tab("a"), now)
	save("b1", tab("b"), now)
	save("a2", tab("a"), now)
	save("a3", tab("a"), now)
	if _, ok := store.get("a1", now); ok {
		t.Error("tab a kept more than its limit")
	}
	for _, id := range []string{"a2", "a3", "b1"} {
		if _, ok := store.get(id, now); !ok {
			t.Errorf("%s was evicted", id)
		}
	}
	if _, ok := store.get("b1", now.Add(2*time.Hour)); ok {
		t.Error("an entry outlived the TTL")
	}
}

// DevTools is on in development and off in production and under test, and
// INERTIA_DEVTOOLS_ENABLED says otherwise either way.
func TestDevToolsEnabled(t *testing.T) {
	on := func(vars map[string]string) bool { return ConfigFromEnv(config.MapEnv(vars)).DevTools }
	if !on(map[string]string{"APP_ENV": "development"}) || !on(map[string]string{"APP_ENV": "local"}) || !on(nil) {
		t.Error("off in development")
	}
	if on(map[string]string{"APP_ENV": "production"}) || on(map[string]string{"APP_ENV": "test"}) {
		t.Error("on in production or test")
	}
	if !on(map[string]string{"APP_ENV": "production", EnvDevTools: "true"}) {
		t.Error("INERTIA_DEVTOOLS_ENABLED=true did not turn it on")
	}
	if on(map[string]string{"APP_ENV": "development", EnvDevTools: "false"}) {
		t.Error("INERTIA_DEVTOOLS_ENABLED=false did not turn it off")
	}
	env := config.MapEnv(map[string]string{EnvDevTools: "yes please"})
	ConfigFromEnv(env)
	if env.Err() == nil {
		t.Error("an unreadable INERTIA_DEVTOOLS_ENABLED is not a problem")
	}
}

func TestClassifyProps(t *testing.T) {
	page := &inertiaPage{
		Props:          map[string]any{"errors": map[string]any{}, "posts": []any{}, "feed": []any{}, "tree": map[string]any{}, "list": []any{}, "token": "x"},
		DeferredProps:  map[string][]string{"default": {"later"}},
		MergeProps:     []string{"posts"},
		PrependProps:   []string{"feed"},
		DeepMergeProps: []string{"tree"},
		ScrollProps: map[string]struct {
			Reset bool `json:"reset"`
		}{"list": {Reset: true}},
		OnceProps: map[string]any{"token": map[string]any{}},
	}
	props := classifyProps(page, map[string]bool{"token": true})
	want := map[string]devToolsProp{
		"errors": {InertiaType: "always", Shared: true},
		"posts":  {InertiaType: "merge", MergeDirection: "append"},
		"feed":   {InertiaType: "merge", MergeDirection: "prepend"},
		"tree":   {InertiaType: "merge", MergeDirection: "append", DeepMerge: true},
		"list":   {InertiaType: "scroll", Reset: true},
		"token":  {InertiaType: "once", Shared: true},
		"later":  {InertiaType: "defer", DeferGroup: "default"},
	}
	for key, w := range want {
		if props[key] != w {
			t.Errorf("props[%q] = %+v, want %+v", key, props[key], w)
		}
	}
}

func TestNewEntryIDIsATimeOrderedULID(t *testing.T) {
	at := time.UnixMilli(1_700_000_000_000)
	a, b := newEntryID(at), newEntryID(at.Add(time.Millisecond))
	if len(a) != 26 || strings.Trim(a, "0123456789ABCDEFGHJKMNPQRSTVWXYZ") != "" {
		t.Fatalf("id %q is not a ULID", a)
	}
	if a >= b {
		t.Errorf("ids do not sort by time: %s, %s", a, b)
	}
	if a == newEntryID(at) {
		t.Error("two ids for the same millisecond collided")
	}
}

func TestInjectDiscoveryScriptGoesBeforeTheLastBody(t *testing.T) {
	got := string(injectDiscoveryScript([]byte("<body>a</body><!-- </body> --></body>"), "ID1"))
	if !strings.HasSuffix(got, `<script data-inertia-devtools-id type="application/json">"ID1"</script></body>`) {
		t.Fatalf("script not before the last </body>: %s", got)
	}
	if got := injectDiscoveryScript([]byte("no body tag"), "ID1"); !bytes.Equal(got, []byte("no body tag")) {
		t.Errorf("a page without </body> changed: %s", got)
	}
}
