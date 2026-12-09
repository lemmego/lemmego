package middleware

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"lemmego.org/app"
	"lemmego.org/config"
)

// corsServe boots an application and serves one request. With routeOpts the
// POST route — and, when withOptions, an OPTIONS route for the same path — is
// wrapped by the route form of CORS; with routerOpts, RouterCORS is installed
// on the router and the routes carry no CORS at all.
func corsServe(t *testing.T, routeOpts *CORSOpts, routerOpts *CORSOpts, withOptions bool, req *http.Request) *httptest.ResponseRecorder {
	t.Helper()
	a := app.Configure().WithConfig(config.M{"app": config.M{"name": "cors-test", "env": "test"}}).
		WithRoutes([]app.RouteCallback{func(a app.App) {
			router := a.Router()
			if routerOpts != nil {
				router.Use(RouterCORS(routerOpts))
			}
			handler := func(c app.Context) error {
				c.ResponseWriter().Header().Set("X-Request-Id", "req-1")
				return c.Text([]byte("ran"))
			}
			if routeOpts == nil {
				router.Post("/api/beacon", handler)
				router.Post("/page", handler)
				return
			}
			cors := CORS(routeOpts)
			if withOptions {
				router.Options("/api/beacon", cors)
			}
			router.Post("/api/beacon", cors, handler)
		}})
	w := httptest.NewRecorder()
	a.Handler().ServeHTTP(w, req)
	return w
}

func preflight(path, origin string) *http.Request {
	r := httptest.NewRequest(http.MethodOptions, path, nil)
	r.Header.Set("Origin", origin)
	r.Header.Set("Access-Control-Request-Method", http.MethodPost)
	return r
}

func crossOrigin(path, origin string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, path, nil)
	if origin != "" {
		r.Header.Set("Origin", origin)
	}
	return r
}

func TestCORSAnswersAPreflightFromAnAllowedOrigin(t *testing.T) {
	opts := &CORSOpts{
		AllowedOrigins:   []string{"https://app.example.com"},
		AllowedMethods:   []string{"post", " put "},
		AllowedHeaders:   []string{"Content-Type", "Authorization"},
		AllowCredentials: true,
		MaxAge:           10 * time.Minute,
	}
	w := corsServe(t, opts, nil, true, preflight("/api/beacon", "https://app.example.com"))
	if w.Code != http.StatusNoContent || w.Body.Len() != 0 {
		t.Fatalf("preflight = %d %q, want an empty 204", w.Code, w.Body.String())
	}
	for name, want := range map[string]string{
		"Access-Control-Allow-Origin":      "https://app.example.com",
		"Access-Control-Allow-Methods":     "POST, PUT",
		"Access-Control-Allow-Headers":     "Content-Type, Authorization",
		"Access-Control-Allow-Credentials": "true",
		"Access-Control-Max-Age":           "600",
		"Vary":                             "Origin",
	} {
		if got := w.Header().Get(name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	if w.Header().Get("Access-Control-Expose-Headers") != "" {
		t.Error("a preflight carried Expose-Headers, which only an actual response needs")
	}
	// Uppercasing the methods must not reach back into the caller's slice.
	if opts.AllowedMethods[0] != "post" {
		t.Errorf("CORS modified the caller's options: %v", opts.AllowedMethods)
	}
}

func TestCORSDefaultsAndAnyOrigin(t *testing.T) {
	w := corsServe(t, &CORSOpts{AllowedOrigins: []string{"*"}}, nil, true, preflight("/api/beacon", "https://anyone.test"))
	for name, want := range map[string]string{
		"Access-Control-Allow-Origin":  "*",
		"Access-Control-Allow-Methods": "GET, POST, HEAD",
		"Access-Control-Allow-Headers": "Content-Type",
	} {
		if got := w.Header().Get(name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	for _, name := range []string{"Access-Control-Max-Age", "Access-Control-Allow-Credentials"} {
		if w.Header().Get(name) != "" {
			t.Errorf("%s was set without being configured", name)
		}
	}
}

// Refusal is the absence of headers. The handler still runs for an actual
// request — CORS is not an authorization check — but a refused preflight is
// answered here rather than handed to a handler for a request the browser
// will never send.
func TestCORSRefusesAnOriginByOmittingTheHeaders(t *testing.T) {
	opts := &CORSOpts{AllowedOrigins: []string{"https://app.example.com"}}

	pre := corsServe(t, opts, nil, true, preflight("/api/beacon", "https://evil.test"))
	if pre.Code != http.StatusNoContent || pre.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Errorf("refused preflight = %d with ACAO %q", pre.Code, pre.Header().Get("Access-Control-Allow-Origin"))
	}

	actual := corsServe(t, opts, nil, true, crossOrigin("/api/beacon", "https://evil.test"))
	if actual.Body.String() != "ran" || actual.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Errorf("refused request = %q with ACAO %q", actual.Body.String(), actual.Header().Get("Access-Control-Allow-Origin"))
	}
	if actual.Header().Get("Vary") != "Origin" {
		t.Error("a refused response must still vary on Origin, or a cache serves it to an allowed one")
	}

	sameOrigin := corsServe(t, opts, nil, true, crossOrigin("/api/beacon", ""))
	if sameOrigin.Body.String() != "ran" || sameOrigin.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Errorf("a request without Origin = %q, ACAO %q", sameOrigin.Body.String(), sameOrigin.Header().Get("Access-Control-Allow-Origin"))
	}

	// An OPTIONS that is not a preflight is the route's own business.
	plain := corsServe(t, opts, nil, true, httptest.NewRequest(http.MethodOptions, "/api/beacon", nil))
	if plain.Code != http.StatusOK {
		t.Errorf("plain OPTIONS = %d, want it passed to the route", plain.Code)
	}

	// An Origin header that is not an origin at all is refused, not panicked on.
	garbage := corsServe(t, opts, nil, true, crossOrigin("/api/beacon", "::not an origin::"))
	if garbage.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Error("a malformed Origin was allowed")
	}
}

func TestCORSExposesHeadersToAnAllowedOrigin(t *testing.T) {
	opts := &CORSOpts{AllowedOrigins: []string{"https://app.example.com"}, ExposeHeaders: []string{"X-Request-Id", "X-RateLimit-Remaining"}}
	w := corsServe(t, opts, nil, true, crossOrigin("/api/beacon", "https://app.example.com"))
	if got := w.Header().Get("Access-Control-Expose-Headers"); got != "X-Request-Id, X-RateLimit-Remaining" {
		t.Errorf("Expose-Headers = %q", got)
	}
	if w.Header().Get("Access-Control-Allow-Origin") != "https://app.example.com" || w.Body.String() != "ran" {
		t.Errorf("allowed request = %q, ACAO %q", w.Body.String(), w.Header().Get("Access-Control-Allow-Origin"))
	}
}

// Each of these silently matched nothing before: browsers send the
// serialised origin, lowercase, without a slash or a default port.
func TestCORSNormalisesConfiguredOrigins(t *testing.T) {
	for configured, browser := range map[string]string{
		"https://app.example.com/":    "https://app.example.com",
		"HTTPS://App.Example.COM":     "https://app.example.com",
		"https://app.example.com:443": "https://app.example.com",
		"http://localhost:80":         "http://localhost",
		"http://localhost:5173":       "http://localhost:5173",
		" https://app.example.com ":   "https://app.example.com",
		"http://[::1]:8080":           "http://[::1]:8080",
		"http://[::1]":                "http://[::1]",
	} {
		w := corsServe(t, &CORSOpts{AllowedOrigins: []string{configured}}, nil, true, crossOrigin("/api/beacon", browser))
		if got := w.Header().Get("Access-Control-Allow-Origin"); got != browser {
			t.Errorf("configured %q, browser sent %q: ACAO = %q", configured, browser, got)
		}
	}
}

func TestCORSPanicsOnAConfigurationItWillNotServe(t *testing.T) {
	for name, opts := range map[string]*CORSOpts{
		"credentials from any origin": {AllowedOrigins: []string{"*"}, AllowCredentials: true},
		"the null origin":             {AllowedOrigins: []string{"null"}},
		"no scheme":                   {AllowedOrigins: []string{"app.example.com"}},
		"a path":                      {AllowedOrigins: []string{"https://app.example.com/api"}},
		"a query":                     {AllowedOrigins: []string{"https://app.example.com?x=1"}},
		"credentials in the url":      {AllowedOrigins: []string{"https://user@app.example.com"}},
		"another scheme":              {AllowedOrigins: []string{"ftp://app.example.com"}},
	} {
		t.Run(name, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Errorf("CORS accepted %v", opts.AllowedOrigins)
				}
			}()
			CORS(opts)
		})
	}
}

func TestCORSRoundsMaxAgeUpToAWholeSecond(t *testing.T) {
	for maxAge, want := range map[time.Duration]string{
		500 * time.Millisecond:  "1",
		time.Second:             "1",
		1500 * time.Millisecond: "2",
		-time.Second:            "",
	} {
		w := corsServe(t, &CORSOpts{AllowedOrigins: []string{"*"}, MaxAge: maxAge}, nil, true, preflight("/api/beacon", "https://a.test"))
		if got := w.Header().Get("Access-Control-Max-Age"); got != want {
			t.Errorf("MaxAge %s = %q, want %q", maxAge, got, want)
		}
	}
}

// The route form only runs on a matched route; without an OPTIONS route the
// preflight never reaches it. This is the failure RouterCORS exists for.
func TestTheRouteFormNeedsAnOptionsRoute(t *testing.T) {
	w := corsServe(t, &CORSOpts{AllowedOrigins: []string{"*"}}, nil, false, preflight("/api/beacon", "https://a.test"))
	if w.Code == http.StatusNoContent || w.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("preflight without an OPTIONS route = %d; the route form cannot see it", w.Code)
	}
}

func TestRouterCORSAnswersAPreflightBeforeRouting(t *testing.T) {
	opts := &CORSOpts{AllowedOrigins: []string{"https://app.example.com"}, ExposeHeaders: []string{"X-Request-Id"}}

	pre := corsServe(t, nil, opts, false, preflight("/api/beacon", "https://app.example.com"))
	if pre.Code != http.StatusNoContent || pre.Header().Get("Access-Control-Allow-Origin") != "https://app.example.com" ||
		pre.Header().Get("Access-Control-Allow-Methods") == "" {
		t.Fatalf("preflight with no OPTIONS route = %d %v", pre.Code, pre.Header())
	}

	refused := corsServe(t, nil, opts, false, preflight("/api/beacon", "https://evil.test"))
	if refused.Code != http.StatusNoContent || refused.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Errorf("refused preflight = %d, ACAO %q", refused.Code, refused.Header().Get("Access-Control-Allow-Origin"))
	}

	actual := corsServe(t, nil, opts, false, crossOrigin("/api/beacon", "https://app.example.com"))
	if actual.Body.String() != "ran" || actual.Header().Get("Access-Control-Allow-Origin") != "https://app.example.com" ||
		actual.Header().Get("Access-Control-Expose-Headers") != "X-Request-Id" {
		t.Errorf("actual request = %q %v", actual.Body.String(), actual.Header())
	}

	// The request a preflight precedes is still routed as usual.
	missing := corsServe(t, nil, opts, false, crossOrigin("/api/missing", "https://app.example.com"))
	if missing.Code != http.StatusNotFound {
		t.Errorf("an unknown path = %d, want 404", missing.Code)
	}
}

func TestPathsLimitWhereCORSApplies(t *testing.T) {
	opts := &CORSOpts{AllowedOrigins: []string{"*"}, Paths: []string{"/api/"}}

	covered := corsServe(t, nil, opts, false, crossOrigin("/api/beacon", "https://a.test"))
	if covered.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Error("/api/beacon is under /api/ and got no CORS headers")
	}
	outside := corsServe(t, nil, opts, false, crossOrigin("/page", "https://a.test"))
	if outside.Header().Get("Access-Control-Allow-Origin") != "" || slices.Contains(outside.Header().Values("Vary"), "Origin") {
		t.Errorf("/page is outside /api/ and got CORS headers: %v", outside.Header())
	}
	notCovered := corsServe(t, nil, opts, false, preflight("/page", "https://a.test"))
	if notCovered.Code == http.StatusNoContent {
		t.Error("a preflight outside Paths was answered as if covered")
	}

	policy := newCORSPolicy(&CORSOpts{Paths: []string{"/api"}})
	for path, want := range map[string]bool{"/api": true, "/api/x": true, "/apis": false, "/": false} {
		if policy.covers(path) != want {
			t.Errorf("covers(%q) = %v, want %v", path, !want, want)
		}
	}
}

func TestANilOptionsAllowsNothing(t *testing.T) {
	policy := newCORSPolicy(nil)
	if origin, ok := policy.allow("https://a.test"); ok || origin != "" {
		t.Errorf("a nil-options policy allowed %q", origin)
	}
	if !strings.Contains(policy.methods, "GET") {
		t.Errorf("nil options lost the method defaults: %q", policy.methods)
	}
}
