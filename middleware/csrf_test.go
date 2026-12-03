package middleware

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/lemmego/api/app"
	"github.com/lemmego/api/config"
)

func csrfRequest(t *testing.T, method, path string, opts *CSRFOpts) *httptest.ResponseRecorder {
	t.Helper()
	a := app.Configure().WithConfig(config.M{"app": config.M{"name": "csrf-test", "env": "test"}}).
		WithMiddlewares([]app.Handler{VerifyCSRF(opts)}).
		WithRoutes([]app.RouteCallback{func(a app.App) {
			router := a.Router()
			router.Get("/page", func(app.Context) error { return nil })
			router.Get("/static/app.js", func(app.Context) error { return nil })
			router.Post("/form", func(app.Context) error { return nil })
			router.Post("/api/hooks", func(app.Context) error { return nil })
		}})
	w := httptest.NewRecorder()
	a.Handler().ServeHTTP(w, httptest.NewRequest(method, path, nil))
	return w
}

func TestVerifyCSRFAcceptsReadAndIssuesCookie(t *testing.T) {
	w := csrfRequest(t, http.MethodGet, "/page", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("GET status = %d, want 200: %s", w.Code, w.Body.String())
	}
	cookie := w.Result().Cookies()
	if len(cookie) != 1 || cookie[0].Name != "XSRF-TOKEN" || cookie[0].Value == "" {
		t.Fatalf("CSRF cookie = %#v, want a non-empty XSRF-TOKEN", cookie)
	}
}

func TestVerifyCSRFSkipsStaticCookieAndRejectsUnsafeRequest(t *testing.T) {
	static := csrfRequest(t, http.MethodGet, "/static/app.js", nil)
	if got := static.Result().Cookies(); len(got) != 0 {
		t.Fatalf("static response set cookies: %#v", got)
	}

	unsafe := csrfRequest(t, http.MethodPost, "/form", nil)
	if unsafe.Code != 419 {
		t.Fatalf("POST without a token status = %d, want 419", unsafe.Code)
	}
}

func TestVerifyCSRFHonorsExcludedPaths(t *testing.T) {
	w := csrfRequest(t, http.MethodPost, "/api/hooks", &CSRFOpts{ExcludePatterns: []string{"/api/.*"}})
	if w.Code != http.StatusOK {
		t.Fatalf("excluded POST status = %d, want 200: %s", w.Code, w.Body.String())
	}
}

func TestShouldExcludePathConcurrentCacheAccess(t *testing.T) {
	patterns := []string{`^/api/`, `^/hooks/.*`, `[invalid`}
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				shouldExcludePath("/api/users", patterns)
			}
		}()
	}
	wg.Wait()
}

// A CSRF token is a shared secret for the session, not a per-request nonce.
// Verification therefore compares and nothing more: it does not rotate the
// token. Rotating on every verified request meant any client reusing one — a
// client that missed a Set-Cookie, had a request already in flight, came back
// from the back/forward cache, or was a second tab — got 419, and stayed
// broken until a full page load.
func TestTokensMatch(t *testing.T) {
	const token = "a-stable-token"

	if !tokensMatch(token, token) {
		t.Fatal("identical tokens must verify")
	}
	// The same pair must keep verifying; nothing is consumed.
	if !tokensMatch(token, token) {
		t.Fatal("a token must still verify on a second request")
	}

	for _, c := range []struct{ name, session, request string }{
		{"different", token, "something-else"},
		{"empty session", "", token},
		{"empty request", token, ""},
		{"both empty", "", ""},
		{"prefix only", token, token[:4]},
	} {
		if tokensMatch(c.session, c.request) {
			t.Errorf("%s: must not verify", c.name)
		}
	}
}

// TestExclusionPatternsCannotBeSmuggledIntoAPath is the regression for an
// unanchored exclusion match.
//
// The patterns were tested with regexp.MatchString, which is "contains". So
// the pattern every project writes — "/api/.*" — excluded any path with
// "/api/" anywhere in it, and a state-changing route whose own path happened
// to contain that segment had CSRF silently off. Nothing in the exclusion
// list showed it, which is what makes it the expensive kind of bug.
func TestExclusionPatternsCannotBeSmuggledIntoAPath(t *testing.T) {
	patterns := []string{`/api/.*`, `/webhooks/stripe`}

	excluded := []string{
		"/api/users",
		"/api/",
		"/webhooks/stripe",
	}
	for _, path := range excluded {
		if !shouldExcludePath(path, patterns) {
			t.Errorf("%s should be excluded", path)
		}
	}

	notExcluded := []string{
		// The smuggling case: not under /api/ at all.
		"/jobs/cool-startup/api/delete",
		"/circles/api/members",
		"/@ada/api/follow",
		"/settings/profile",
		"/",
	}
	for _, path := range notExcluded {
		if shouldExcludePath(path, patterns) {
			t.Errorf("%s was excluded from CSRF verification", path)
		}
	}
}

// TestAnchoredPatternsStillWork: a pattern that anchors itself is the other
// style people write, and wrapping must not break it.
func TestAnchoredPatternsStillWork(t *testing.T) {
	patterns := []string{`^/api/`, `^/hooks/.*$`}

	for _, path := range []string{"/api/users", "/hooks/x"} {
		if !shouldExcludePath(path, patterns) {
			t.Errorf("%s should be excluded", path)
		}
	}
	for _, path := range []string{"/jobs/x/api/y", "/hooks"} {
		if shouldExcludePath(path, patterns) {
			t.Errorf("%s was excluded", path)
		}
	}
}

// TestAlternationBindsAcrossTheWholePattern: anchoring by string
// concatenation would turn `a|b` into `\Aa|b`, which anchors only the first
// branch and leaves the second one matching anywhere.
func TestAlternationBindsAcrossTheWholePattern(t *testing.T) {
	patterns := []string{`/api/.*|/webhooks/.*`}

	if !shouldExcludePath("/webhooks/stripe", patterns) {
		t.Error("/webhooks/stripe should be excluded by the second branch")
	}
	if shouldExcludePath("/jobs/x/webhooks/y", patterns) {
		t.Error("the second branch matched in the middle of a path")
	}
}

// TestAnExactPatternStaysExact documents the escape hatch: end the pattern
// with $ when a prefix is not what you meant.
func TestAnExactPatternStaysExact(t *testing.T) {
	patterns := []string{`/login$`}

	if !shouldExcludePath("/login", patterns) {
		t.Error("/login should be excluded")
	}
	if shouldExcludePath("/login-with-github", patterns) {
		t.Error("/login-with-github was excluded by an exact pattern")
	}
}
