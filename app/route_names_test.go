package app_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"lemmego.org/app"
)

func routeEngine(t testing.TB, routes func(r app.Router)) app.AppEngine {
	t.Helper()
	engine := app.Configure(app.WithEnv(map[string]string{
		"APP_NAME": "routes", "APP_ENV": "test", "APP_URL": "https://example.test/",
	}), app.WithRoutes([]app.RouteCallback{func(a app.App) { routes(a.Router()) }}))
	t.Cleanup(func() { _ = engine.Shutdown(context.Background()) })
	return engine
}

func serve(t testing.TB, h http.Handler, method, target string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(method, target, nil))
	return w
}

type slugged struct{ slug string }

func (s slugged) RouteKey() string { return s.slug }

func ok(c app.Context) error { return c.Text([]byte(c.Request().Method + " " + c.Request().URL.Path)) }

func TestNamedRoutesBuildPathsAndURLs(t *testing.T) {
	var got map[string]string
	engine := routeEngine(t, func(r app.Router) {
		r.Get("/posts/{id}", ok).Name("posts.show")
		r.Get("/files/{path...}", ok).Name("files")
		r.Get("/{$}", ok).Name("home")
		admin := r.Group("/admin").Name("admin.")
		admin.Get("/", ok).Name("dashboard")
		users := admin.Group("/users").Name("users.")
		users.Get("/{user}/posts/{post}", ok).Name("post")
		r.Get("/probe", func(c app.Context) error {
			got = map[string]string{}
			for key, call := range map[string]func() (string, error){
				"url":       func() (string, error) { return c.URL("posts.show", 42) },
				"path":      func() (string, error) { return c.RoutePath("posts.show", uint64(7)) },
				"escaped":   func() (string, error) { return c.RoutePath("posts.show", "a b/c?") },
				"rest":      func() (string, error) { return c.RoutePath("files", "docs/a b.txt") },
				"home":      func() (string, error) { return c.RoutePath("home") },
				"prefixed":  func() (string, error) { return c.RoutePath("admin.dashboard") },
				"nested":    func() (string, error) { return c.RoutePath("admin.users.post", 3, slugged{"hello-world"}) },
				"query":     func() (string, error) { return c.RoutePath("admin.dashboard", app.Query{"tag": []string{"go", "a&b"}, "page": 2}) },
				"urlvalues": func() (string, error) { return c.RoutePath("posts.show", 1, url.Values{"q": {"x"}}) },
				"package":   func() (string, error) { return app.URL(c.RequestContext(), "posts.show", 5) },
			} {
				v, err := call()
				if err != nil {
					v = "error: " + err.Error()
				}
				got[key] = v
			}
			return c.NoContent()
		})
	})
	serve(t, engine.Handler(), http.MethodGet, "/probe")
	want := map[string]string{
		"url":       "https://example.test/posts/42",
		"path":      "/posts/7",
		"escaped":   "/posts/a%20b%2Fc%3F",
		"rest":      "/files/docs/a%20b.txt",
		"home":      "/",
		"prefixed":  "/admin",
		"nested":    "/admin/users/3/posts/hello-world",
		"query":     "/admin?page=2&tag=go&tag=a%26b",
		"urlvalues": "/posts/1?q=x",
		"package":   "https://example.test/posts/5",
	}
	for key, w := range want {
		if got[key] != w {
			t.Errorf("%s = %q, want %q", key, got[key], w)
		}
	}
}

func TestRouteURLErrors(t *testing.T) {
	r := routeEngineRouter(t, func(r app.Router) {
		r.Get("/posts/{id}", ok).Name("posts.show").Where("id", app.Digits)
	})
	for name, tc := range map[string]struct {
		name   string
		params []any
		want   error
		text   string
	}{
		"unknown":     {name: "posts.missing", want: app.ErrUnknownRoute, text: "posts.missing"},
		"too few":     {name: "posts.show", want: app.ErrRouteParams, text: "takes 1 parameters [id], got 0"},
		"too many":    {name: "posts.show", params: []any{1, 2}, want: app.ErrRouteParams},
		"empty":       {name: "posts.show", params: []any{""}, want: app.ErrRouteParams, text: "{id} is empty"},
		"type":        {name: "posts.show", params: []any{1.5}, want: app.ErrRouteParams, text: "cannot be float64"},
		"constraint":  {name: "posts.show", params: []any{"abc"}, want: app.ErrRouteParams, text: "fails its constraint"},
		"query value": {name: "posts.show", params: []any{1, app.Query{"x": 1.5}}, want: app.ErrRouteParams},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := r.Path(tc.name, tc.params...)
			if !errors.Is(err, tc.want) || !strings.Contains(err.Error(), tc.text) {
				t.Fatalf("Path = %v, want %v containing %q", err, tc.want, tc.text)
			}
		})
	}
}

// routeEngineRouter boots an engine and returns its frozen router.
func routeEngineRouter(t testing.TB, routes func(r app.Router)) app.Router {
	t.Helper()
	var router app.Router
	engine := routeEngine(t, func(r app.Router) { router = r; routes(r) })
	engine.Handler()
	return router
}

func TestRedirectRoute(t *testing.T) {
	engine := routeEngine(t, func(r app.Router) {
		r.Get("/posts/{id}", ok).Name("posts.show")
		r.Post("/posts", func(c app.Context) error { return c.RedirectRoute("posts.show", 9) })
		r.Post("/broken", func(c app.Context) error { return c.RedirectRoute("nope") })
	})
	w := serve(t, engine.Handler(), http.MethodPost, "/posts")
	if w.Code != http.StatusFound || w.Header().Get("Location") != "/posts/9" {
		t.Fatalf("redirect = %d to %q, want 302 to /posts/9", w.Code, w.Header().Get("Location"))
	}
	w = serve(t, engine.Handler(), http.MethodPost, "/broken")
	if w.Code != http.StatusInternalServerError || w.Header().Get("Location") != "" {
		t.Fatalf("an unknown route answered %d with Location %q, want 500 and no redirect", w.Code, w.Header().Get("Location"))
	}
}

func TestWhereAnswers404ForARefusedValue(t *testing.T) {
	engine := routeEngine(t, func(r app.Router) {
		r.Get("/posts/{id}", ok).Where("id", app.Digits)
		r.Get("/tags/{tag}", ok).Where("tag", app.OneOf("go", "web"))
	})
	h := engine.Handler()
	for target, want := range map[string]int{"/posts/12": 200, "/posts/x1": 404, "/tags/go": 200, "/tags/rust": 404} {
		if w := serve(t, h, http.MethodGet, target); w.Code != want {
			t.Errorf("GET %s = %d, want %d", target, w.Code, want)
		}
	}
}

// Every problem in the table is reported at once, before anything serves.
func TestRouteTableProblemsStopTheBoot(t *testing.T) {
	engine := routeEngine(t, func(r app.Router) {
		r.Get("/a", ok).Name("dup")
		r.Get("/b", ok).Name("dup")
		r.Get("/c/{id}", ok).Where("slug", app.Slug)
		r.Resource("bad/name", app.Resource{Index: ok})
	})
	defer func() {
		err, _ := recover().(error)
		var table *app.RouteTableError
		if !errors.As(err, &table) || len(table.Problems) != 3 {
			t.Fatalf("recover() = %v, want a RouteTableError with three problems", err)
		}
		for _, want := range []string{`"dup" is given to both GET /a and GET /b`, `Where("slug")`, `resource "bad/name"`} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%q does not say %q", err, want)
			}
		}
	}()
	engine.Handler()
}

func TestRegisteringAfterServingPanics(t *testing.T) {
	var router app.Router
	engine := routeEngine(t, func(r app.Router) { router = r; r.Get("/", ok) })
	engine.Handler()
	for name, register := range map[string]func(){
		"route":      func() { router.Get("/late", ok) },
		"middleware": func() { router.Use(func(h http.Handler) http.Handler { return h }) },
		"before":     func() { router.UseBefore(ok) },
		"group":      func() { router.Group("/g").Get("/", ok) },
	} {
		t.Run(name, func(t *testing.T) {
			defer func() {
				if r, _ := recover().(string); !strings.Contains(r, "after the application started serving") {
					t.Fatalf("recover() = %q, want the late-registration panic", r)
				}
			}()
			register()
		})
	}
}

// The net/http middleware is composed once, not per request.
func TestHTTPMiddlewareIsComposedOnce(t *testing.T) {
	built := 0
	engine := routeEngine(t, func(r app.Router) {
		r.Use(func(next http.Handler) http.Handler {
			built++
			return next
		})
		r.Get("/", ok)
	})
	h := engine.Handler()
	for range 3 {
		serve(t, h, http.MethodGet, "/")
	}
	if built != 1 {
		t.Fatalf("middleware constructor ran %d times for 3 requests, want 1", built)
	}
}

func TestResourceRoutes(t *testing.T) {
	var router app.Router
	protected := func(c app.Context) error {
		if c.Request().Header.Get("Authorization") == "" {
			return app.ErrUnauthorized
		}
		return c.Next()
	}
	engine := routeEngine(t, func(r app.Router) {
		router = r
		r.Resource("posts", app.Resource{
			Index: ok, Create: ok, Store: ok, Show: ok, Edit: ok, Update: ok, Destroy: ok,
		}).Param("post").Where(app.Digits).Writes().UseBefore(protected)
		r.Group("/api").Name("api.").APIResource("tags", app.Resource{Index: ok, Create: ok, Show: ok, Edit: ok})
	})
	h := engine.Handler()

	var lines []string
	for _, info := range router.Routes() {
		lines = append(lines, info.Method+" "+info.Path+" "+info.Name)
	}
	want := []string{
		"GET /posts posts.index",
		"GET /posts/create posts.create",
		"POST /posts posts.store",
		"GET /posts/{post} posts.show",
		"GET /posts/{post}/edit posts.edit",
		"PUT /posts/{post} posts.update",
		"PATCH /posts/{post} ",
		"DELETE /posts/{post} posts.destroy",
		"GET /api/tags api.tags.index",
		"GET /api/tags/{id} api.tags.show",
	}
	if got := strings.Join(lines[:len(want)], "\n"); got != strings.Join(want, "\n") {
		t.Fatalf("routes:\n%s\nwant:\n%s", got, strings.Join(want, "\n"))
	}

	for _, tc := range []struct {
		method, target string
		code           int
	}{
		{"GET", "/posts", 200},
		{"GET", "/posts/create", 200},
		{"GET", "/posts/5", 200},
		{"GET", "/posts/abc", 404},
		{"POST", "/posts", 401},
		{"PATCH", "/posts/5", 401},
		{"DELETE", "/posts/5", 401},
	} {
		if w := serve(t, h, tc.method, tc.target); w.Code != tc.code {
			t.Errorf("%s %s = %d, want %d", tc.method, tc.target, w.Code, tc.code)
		}
	}
	if _, err := router.Path("api.tags.create"); !errors.Is(err, app.ErrUnknownRoute) {
		t.Errorf("an API resource named its create route: %v", err)
	}
	if p, err := router.Path("posts.edit", 5); err != nil || p != "/posts/5/edit" {
		t.Errorf(`Path("posts.edit", 5) = %q, %v`, p, err)
	}
}

// Building a URL allocates the result and nothing else.
func TestRoutePathAllocatesOnce(t *testing.T) {
	r := routeEngineRouter(t, func(r app.Router) {
		r.Get("/boards/{board}/posts/{id}", ok).Name("posts.show")
	})
	if n := testing.AllocsPerRun(100, func() { _, _ = r.Path("posts.show", "roadmap", 42) }); n != 1 {
		t.Fatalf("Path allocates %v times, want 1", n)
	}
}

func BenchmarkRoutePath(b *testing.B) {
	r := routeEngineRouter(b, func(r app.Router) {
		r.Get("/boards/{board}/posts/{id}", ok).Name("posts.show")
	})
	b.ReportAllocs()
	for b.Loop() {
		_, _ = r.Path("posts.show", "roadmap", 42)
	}
}

func TestConstraints(t *testing.T) {
	for _, tc := range []struct {
		name  string
		check app.Constraint
		yes   []string
		no    []string
	}{
		{"Digits", app.Digits, []string{"0", "123"}, []string{"", "1a", "-1"}},
		{"Alpha", app.Alpha, []string{"abc", "ABC"}, []string{"", "a1"}},
		{"AlphaNumeric", app.AlphaNumeric, []string{"a1", "Z9"}, []string{"", "a-1"}},
		{"Slug", app.Slug, []string{"hello", "hello-world-2"}, []string{"", "-a", "a-", "a--b", "Hello"}},
		{"UUID", app.UUID, []string{"123e4567-e89b-12d3-a456-426614174000", "123E4567-E89B-12D3-A456-426614174000"}, []string{"", "123e4567e89b12d3a456426614174000", "123e4567-e89b-12d3-a456-42661417400g"}},
	} {
		for _, v := range tc.yes {
			if !tc.check(v) {
				t.Errorf("%s(%q) = false", tc.name, v)
			}
		}
		for _, v := range tc.no {
			if tc.check(v) {
				t.Errorf("%s(%q) = true", tc.name, v)
			}
		}
	}
}
