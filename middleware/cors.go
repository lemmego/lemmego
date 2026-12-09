package middleware

// This file contains CORS (Cross-Origin Resource Sharing) middleware, for
// the routes a page on another origin calls directly: an embedded SDK's
// beacon, a public API.
//
// Install it on the router, which answers a browser's preflight before any
// route is matched:
//
//	a.Router().Use(middleware.RouterCORS(&middleware.CORSOpts{
//	    AllowedOrigins: []string{"https://app.example.com"},
//	    Paths:          []string{"/api/"},
//	}))
//
// or on individual routes. A browser sends a preflight OPTIONS request before
// any cross-origin request with a JSON body, and route middleware only runs
// on a route that matched — so the route form needs an OPTIONS route for the
// same path, or the preflight is answered 404 and the browser reports a CORS
// error that names nothing:
//
//	cors := middleware.CORS(&middleware.CORSOpts{AllowedOrigins: []string{"*"}})
//	r.Options("/api/v1/beacon", cors)
//	r.Post("/api/v1/beacon", cors, handler)

import (
	"fmt"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"lemmego.org/app"
)

// CORSOpts configures CORS.
type CORSOpts struct {
	// AllowedOrigins are the origins, such as "https://example.com", that
	// may call the route. "*" allows any origin. Empty allows none: the
	// headers are not written, and the browser refuses the response.
	//
	// An origin is a scheme and a host, with a port only when it is not the
	// scheme's default — exactly what a browser sends. Case, a trailing
	// slash and a default port are normalised away, because each of them
	// silently matched nothing before; anything that is not an origin at all
	// (a path, a query, a missing scheme) makes CORS panic at startup.
	// "null" is refused too: it is the origin of every sandboxed iframe and
	// local file, so allowing it allows any of them.
	AllowedOrigins []string

	// AllowedMethods default to GET, POST and HEAD.
	AllowedMethods []string

	// AllowedHeaders default to Content-Type, which a JSON body needs.
	AllowedHeaders []string

	// ExposeHeaders are response headers a page's script may read beyond
	// the handful every browser exposes — a rate limit's remaining count, a
	// request id. Without them the header arrives and the script sees null.
	ExposeHeaders []string

	// AllowCredentials lets the browser send cookies and read the response.
	// It cannot be combined with "*": a page on any origin acting with the
	// visitor's session is exactly what CORS exists to stop, so CORS panics
	// on that configuration rather than serve it.
	AllowCredentials bool

	// MaxAge is how long a browser may cache a preflight, rounded up to a
	// whole second: the header counts seconds, and rounding a half-second
	// down to "0" would turn caching off, the opposite of what was asked.
	// Zero leaves it to the browser, which also caps it (two hours in
	// Chromium).
	MaxAge time.Duration

	// Paths limits CORS to these path prefixes. "/api" covers /api and
	// /api/..., not /apis. Empty covers every path the middleware sees,
	// which is the usual choice for the route form.
	Paths []string
}

// CORS returns route middleware that answers preflight requests itself and
// adds the CORS headers to the response of an allowed origin. A request
// from an origin that is not allowed gets no CORS headers, which the browser
// treats as a refusal; the handler still runs for a simple request, as it
// would without CORS, so CORS is not an authorization check.
//
// It runs only on routes that matched; see RouterCORS for the form that
// needs no OPTIONS route.
func CORS(opts *CORSOpts) app.Handler {
	policy := newCORSPolicy(opts)
	return func(c app.Context) error {
		if !policy.apply(c.ResponseWriter(), c.Request()) {
			return c.Next()
		}
		return c.NoContent()
	}
}

// RouterCORS is CORS as router middleware, for a.Router().Use. It runs
// before routing, so a preflight is answered for a path whether or not it
// has an OPTIONS route — the request it precedes is then routed as usual.
func RouterCORS(opts *CORSOpts) app.HTTPMiddleware {
	policy := newCORSPolicy(opts)
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if policy.apply(w, r) {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// corsPolicy is CORSOpts validated and rendered once, at startup.
type corsPolicy struct {
	anyOrigin   bool
	origins     map[string]bool
	credentials bool
	methods     string
	headers     string
	expose      string
	maxAge      string
	paths       []string
}

func newCORSPolicy(opts *CORSOpts) *corsPolicy {
	if opts == nil {
		opts = &CORSOpts{}
	}
	policy := &corsPolicy{origins: map[string]bool{}, credentials: opts.AllowCredentials}
	for _, raw := range opts.AllowedOrigins {
		if strings.TrimSpace(raw) == "*" {
			policy.anyOrigin = true
			continue
		}
		origin, err := normalizeOrigin(raw)
		if err != nil {
			panic("middleware: CORS: " + err.Error())
		}
		policy.origins[origin] = true
	}
	if policy.anyOrigin && policy.credentials {
		panic("middleware: CORS cannot allow credentials from any origin")
	}

	methods := orDefault(opts.AllowedMethods, []string{http.MethodGet, http.MethodPost, http.MethodHead})
	for i, method := range methods {
		methods[i] = strings.ToUpper(strings.TrimSpace(method))
	}
	policy.methods = strings.Join(methods, ", ")
	policy.headers = strings.Join(orDefault(opts.AllowedHeaders, []string{"Content-Type"}), ", ")
	policy.expose = strings.Join(opts.ExposeHeaders, ", ")
	if opts.MaxAge > 0 {
		policy.maxAge = strconv.FormatInt(int64((opts.MaxAge+time.Second-1)/time.Second), 10)
	}
	policy.paths = opts.Paths
	return policy
}

// apply writes the CORS headers for r and reports whether r is a preflight
// the middleware has answered, in which case the caller ends the request
// with 204 rather than passing it on.
func (p *corsPolicy) apply(w http.ResponseWriter, r *http.Request) bool {
	if !p.covers(r.URL.Path) {
		return false
	}
	header := w.Header()
	header.Add("Vary", "Origin")
	preflight := r.Method == http.MethodOptions && r.Header.Get("Access-Control-Request-Method") != ""

	origin, allowed := p.allow(r.Header.Get("Origin"))
	if !allowed {
		// No headers is the refusal. A preflight still ends here: passing
		// it on would run a handler for a request the browser will never
		// send.
		return preflight
	}
	header.Set("Access-Control-Allow-Origin", origin)
	if p.credentials {
		header.Set("Access-Control-Allow-Credentials", "true")
	}
	if !preflight {
		if p.expose != "" {
			header.Set("Access-Control-Expose-Headers", p.expose)
		}
		return false
	}
	header.Set("Access-Control-Allow-Methods", p.methods)
	header.Set("Access-Control-Allow-Headers", p.headers)
	if p.maxAge != "" {
		header.Set("Access-Control-Max-Age", p.maxAge)
	}
	return true
}

// allow returns the Access-Control-Allow-Origin value for a request's
// Origin, and whether it is allowed at all.
func (p *corsPolicy) allow(raw string) (string, bool) {
	if raw == "" {
		return "", false
	}
	if p.anyOrigin {
		return "*", true
	}
	origin, err := normalizeOrigin(raw)
	if err != nil || !p.origins[origin] {
		return "", false
	}
	// Echo the browser's own spelling, which is what it compares against.
	return raw, true
}

func (p *corsPolicy) covers(path string) bool {
	if len(p.paths) == 0 {
		return true
	}
	return slices.ContainsFunc(p.paths, func(prefix string) bool {
		trimmed := strings.TrimSuffix(prefix, "/")
		return path == trimmed || strings.HasPrefix(path, trimmed+"/")
	})
}

// normalizeOrigin reduces an origin to the form a browser serialises it in:
// lowercase scheme and host, no trailing slash, no default port.
func normalizeOrigin(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if strings.EqualFold(raw, "null") {
		return "", fmt.Errorf(`the "null" origin is every sandboxed iframe and local file; allowing it allows all of them`)
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" ||
		(u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		return "", fmt.Errorf("%q is not an origin; an origin is scheme://host[:port], such as https://example.com", raw)
	}
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	if (scheme == "https" && port == "443") || (scheme == "http" && port == "80") {
		port = ""
	}
	if port != "" {
		return scheme + "://" + net.JoinHostPort(host, port), nil
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	return scheme + "://" + host, nil
}

func orDefault(values, fallback []string) []string {
	if len(values) == 0 {
		return fallback
	}
	return slices.Clone(values)
}
