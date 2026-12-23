// Package middleware provides HTTP middleware components for the Lemmego framework.
//
// This file contains CSRF (Cross-Site Request Forgery) protection middleware
// that generates and validates tokens to prevent CSRF attacks. It uses secure
// token generation and validation with session-based token storage.
package middleware

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"lemmego.org/app"
	"lemmego.org/req"
	"lemmego.org/session"
)

// CSRFOpts holds configuration options for CSRF middleware.
type CSRFOpts struct {
	// ExcludePatterns are regex patterns for paths that skip CSRF
	// verification. For example: []string{"/api/.*", "/webhooks/stripe"}
	//
	// Each pattern is matched from the start of the path, so a pattern
	// without a trailing $ is a prefix: "/api/.*" and "/api/" both exclude
	// everything under /api/, and "/login" would also exclude
	// "/login-with-github". End a pattern with $ to match one exact path.
	//
	// The anchoring is not a convenience. An unanchored match means the
	// pattern is tested as "contains", so "/api/.*" would exclude
	// "/jobs/cool-startup/api/delete" — a state-changing route that is not
	// under /api/ at all, with CSRF silently off. An exclusion list that
	// excludes more than it says is a hole nobody reading it would see.
	ExcludePatterns []string
}

// compiledRegexCache caches compiled regex patterns for performance.
var compiledRegexCache = make(map[string]*regexp.Regexp)
var regexCacheMutex sync.RWMutex

// getRandomToken generates a cryptographically secure random token of the specified length.
// It uses crypto/rand for secure random number generation and base64 encoding for the token.
func getRandomToken(length int) string {
	b := make([]byte, length)
	_, err := rand.Read(b)
	if err != nil {
		slog.Error("Critical error generating random token", "error", err)
		panic("Failed to generate CSRF token")
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// matchedToken reports whether the request carries the session's CSRF token.
//
// It does not rotate the token, and that is intended. Rotating on every verified
// request means any client that reuses a token — one that missed a Set-Cookie,
// had a request already in flight, was restored from the back/forward cache,
// or is a second tab — is rejected with 419, and stays rejected until a full
// page load. Most server-rendered frameworks keep a per-session token for
// this reason; a CSRF token is a shared secret, not a nonce. The token still
// changes whenever the session itself is regenerated.
func matchedToken(c app.HttpProvider) bool {
	sessionToken, _ := c.Session("_token").(string)
	token := getTokenFromRequest(c)

	return tokensMatch(sessionToken, token)
}

// tokensMatch compares the session token with the one the request carried,
// in constant time so the comparison leaks nothing through timing.
func tokensMatch(sessionToken, requestToken string) bool {
	if sessionToken == "" || requestToken == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(sessionToken), []byte(requestToken)) == 1
}

func getTokenFromRequest(c app.HttpProvider) string {
	token := c.Header("X-XSRF-TOKEN")
	// The plain token a page embeds (see CSRFToken), as frontends commonly
	// send it from <meta name="csrf-token">. Without it those requests carry
	// a valid token in a header nobody reads and are refused with 419.
	if token == "" {
		token = c.Header("X-CSRF-TOKEN")
	}
	if token == "" {
		token = c.Request().PostFormValue("_token")
	}
	if token == "" {
		token = c.Request().FormValue("_token")
	}

	//if token == "" {
	//	if csrfCookie, err := c.Request().Cookie("XSRF-TOKEN"); err == nil {
	//		token = strings.TrimSpace(csrfCookie.Value)
	//	}
	//}

	if token == "" {
		body := map[string]any{}
		if err := req.DecodeJSONBody(c.ResponseWriter(), c.Request(), &body); err != nil {
			token = ""
		}
		if val, ok := body["_token"].(string); ok {
			token = val
		}
	}
	return token
}

// shouldExcludePath checks if the given path matches any of the exclusion patterns.
func shouldExcludePath(path string, patterns []string) bool {
	for _, pattern := range patterns {
		// Check cache first
		regexCacheMutex.RLock()
		regex, ok := compiledRegexCache[pattern]
		regexCacheMutex.RUnlock()
		if !ok {
			// Anchored at the start, with the pattern in a non-capturing
			// group so that a top-level alternation inside it still binds
			// the way its author wrote it: `\A(?:a|b)` and not `\Aa|b`,
			// which would anchor only the first branch.
			var err error
			regex, err = regexp.Compile(`\A(?:` + pattern + `)`)
			if err != nil {
				slog.Warn("Invalid CSRF exclusion pattern", "pattern", pattern, "error", err)
				continue
			}
			regexCacheMutex.Lock()
			// Another goroutine may have compiled the same pattern while we
			// were compiling it. Reusing that value keeps the cache consistent.
			if cached, exists := compiledRegexCache[pattern]; exists {
				regex = cached
			} else {
				compiledRegexCache[pattern] = regex
			}
			regexCacheMutex.Unlock()
		}

		if regex.MatchString(path) {
			return true
		}
	}
	return false
}

// CSRFToken is the token VerifyCSRF established for this request's session,
// for a page to embed — a <meta name="csrf-token"> tag or a shared prop — so
// a script can send it back as X-CSRF-TOKEN or _token. Empty when VerifyCSRF
// has not run on the request, which is the honest answer: a token made up
// here would match nothing.
func CSRFToken(c app.Context) string {
	if token, ok := c.Get("_token").(string); ok && token != "" {
		return token
	}
	if token, ok := c.Session("_token").(string); ok {
		return token
	}
	return ""
}

// VerifyCSRF creates and returns a CSRF protection middleware handler with optional configuration.
// If opts is nil, default options are used (no exclusions).
func VerifyCSRF(opts *CSRFOpts) app.Handler {
	return func(c app.Context) error {
		// Check if this route should be excluded from CSRF verification
		if opts != nil && len(opts.ExcludePatterns) > 0 {
			if shouldExcludePath(c.Request().URL.Path, opts.ExcludePatterns) {
				return c.Next()
			}
		}

		if c.IsReading() || matchedToken(c) {
			// Refresh the cookie on every response, not only HTML ones.
			// Skipping it on an XHR navigation leaves the client with no
			// token to send on the next write.
			if !strings.HasPrefix(c.Request().URL.Path, "/static") {
				// Stored only when new. Putting the same token back marked
				// the session changed on every read: a session-store write
				// and a fresh session cookie on each response, and a CDN
				// does not cache a response that sets a cookie.
				token, _ := c.Session("_token").(string)
				if token == "" {
					token = getRandomToken(40)
					c.PutSession("_token", token)
				}
				c.Set("_token", token)

				// TODO: Find a way to share the token with inertia
				//
				//if err == nil && i != nil {
				//	i.ShareProp("csrfToken", token)
				//}

				// Beside the session cookie, so with its lifetime, path,
				// domain and Secure flag — but readable by the page's own
				// script, which is what it is for.
				cookie := csrfCookieSettings(c.App())
				c.SetCookie(&http.Cookie{
					Name:     "XSRF-TOKEN",
					Value:    token,
					Expires:  time.Now().Add(cookie.lifetime),
					Path:     cookie.path,
					Domain:   cookie.domain,
					Secure:   cookie.secure,
					HttpOnly: false,
					SameSite: http.SameSiteLaxMode, // Prevents the browser from sending this cookie along with cross-site requests
				})
			}
			return c.Next()
		}

		return c.PageExpired()
	}
}

// defaultCSRFCookieLifetime is how long the token cookie lives when the session
// configuration does not say.
const defaultCSRFCookieLifetime = 2 * time.Hour

// csrfCookie is how the token cookie is issued.
type csrfCookie struct {
	lifetime     time.Duration
	path, domain string
	secure       bool
}

// csrfCookieSettings reads the token cookie's settings from the application's
// *session.Config, so the token lives as long as the session it protects and
// is sent wherever the session cookie is. An application without a session
// provider gets two hours, the path "/", a host-only cookie, and Secure in
// production.
func csrfCookieSettings(a app.App) csrfCookie {
	if cfg, ok := app.Lookup[*session.Config](a); ok && cfg != nil {
		cookie := csrfCookie{lifetime: cfg.Lifetime, path: cfg.Cookie.Path, domain: cfg.Cookie.Domain, secure: cfg.Cookie.Secure}
		if cookie.lifetime <= 0 {
			cookie.lifetime = defaultCSRFCookieLifetime
		}
		if cookie.path == "" {
			cookie.path = "/"
		}
		return cookie
	}
	cookie := csrfCookie{lifetime: defaultCSRFCookieLifetime, path: "/"}
	if a != nil {
		cookie.secure = a.InProduction()
	}
	return cookie
}
