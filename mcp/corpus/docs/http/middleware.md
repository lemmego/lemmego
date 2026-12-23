---
title: Middleware
type: docs
prev: docs/http/routing
next: docs/http/request-handling
weight: 32
sidebar:
  open: true
---

**Middleware** is a function that sits between an arriving request and the
handler that answers it. It sees the request first, and it decides one of two
things: wave it through, or answer it itself and stop there.

That is the whole idea. It earns its place because some questions get asked by
a lot of routes — "is this person signed in?" is the same check on fifty
pages. Write it once as middleware and each route opts in by listing it.

Chain a few together and you have a series of checkpoints:

```text
request → log it → is it signed in? → is it under the rate limit? → handler → response
```

Any link can refuse, and if one does, the links after it and your handler
never run at all.

You get two layers of this, and they differ in *where* they sit:

1. **HTTP middleware** wraps the entire router. It runs before Lemmego has
   worked out which route matches, so it sees every request including ones
   that will 404.
2. **Application middleware** runs after a route has matched, and receives
   Lemmego's `Context` rather than raw `net/http` values.

Reach for the first when something must apply to absolutely everything —
recovering from a panic, logging a request. Reach for the second when your
check needs to know about your application: who is signed in, whether a form
token is valid, whether this person may edit this post.

Don't worry about setting either of these up to begin with: a project from
`lemmego new` already installs panic recovery, logging and CSRF for you.

## HTTP middleware

HTTP middleware uses the standard library's own shape,
`func(http.Handler) http.Handler` — a function that takes the next handler and
returns one wrapping it. That is deliberate: any middleware you already have
for `net/http`, or find in somebody else's library, works here unchanged.

These run first, before any routing happens. If one needs to know which route
ends up serving the request, it can ask the router to tell it — see
[Finding the matched route](/docs/http/routing#finding-the-matched-route-from-http-middleware).

### Built-in HTTP Middleware

```go
middleware.Recoverer()       // Panic recovery
middleware.RequestLogger()   // Request logging, at info level: nothing is built above it
middleware.MethodOverride    // PUT/DELETE via _method field
middleware.RouterCORS(opts)  // Cross-origin requests; see CORS below
```

### Registration

HTTP middleware is registered in `bootstrap/http_middleware.go`:

```go
func LoadHTTPMiddlewares() []app.HTTPMiddleware {
    return []app.HTTPMiddleware{
        middleware.Recoverer(),
        middleware.RequestLogger(),
        middleware.MethodOverride,
    }
}
```

## App Middleware

App middleware uses `func(next Handler) Handler` and operates on the Lemmego `Context`.

### Built-in App Middleware

```go
middleware.VerifyCSRF(&middleware.CSRFOpts{})   // CSRF protection
```

### Registration

App middleware is registered in `bootstrap/middleware.go`:

```go
func LoadMiddlewares() []app.Handler {
    return []app.Handler{
        middleware.VerifyCSRF(&middleware.CSRFOpts{
            ExcludePatterns: []string{"/api/.*"},
        }),
    }
}
```

### Route-Scoped Middleware

Apply middleware to specific routes or groups:

```go
// Before middleware (runs before the handler)
r.UseBefore(auth.Protected)

// Per-route middleware — auth.Protected ships with the framework,
// AdminOnly is one you write yourself (see below)
api.Group("/admin").UseBefore(auth.Protected, middleware.AdminOnly)

// After middleware (runs after the handler)
r.UseAfter(middleware.AuditLog)
```

`auth.Protected` rejects unauthenticated requests, `auth.Guest` rejects authenticated
ones (for login/register routes), and `auth.OptionalAuth` populates the user when one
is present without ever blocking.

## Writing Custom Middleware

### App Middleware

```go
func RequestTimer(next app.Handler) app.Handler {
    return func(c app.Context) error {
        start := time.Now()
        err := next(c)
        duration := time.Since(start)
        slog.Info("request completed", "duration", duration)
        return err
    }
}
```

### HTTP Middleware

```go
func NoSniff(next http.Handler) http.Handler {
    return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
        w.Header().Set("X-Content-Type-Options", "nosniff")
        next.ServeHTTP(w, r)
    })
}
```

### Registration

```go
// bootstrap/middleware.go
func LoadMiddlewares() []app.Handler {
    return []app.Handler{
        RequestTimer,                    // Custom app middleware
        middleware.VerifyCSRF(nil),      // Built-in
    }
}

// bootstrap/http_middleware.go
func LoadHTTPMiddlewares() []app.HTTPMiddleware {
    return []app.HTTPMiddleware{
        NoSniff,                         // Custom HTTP middleware
        middleware.Recoverer(),          // Built-in
    }
}
```

## Middleware Reference

### Recovery

Catches panics, logs the stack trace, and returns a 500 error. Supports development mode with stack traces in responses:

```go
middleware.Recovery()                                   // Default options
middleware.RecoveryWithOpts(middleware.DevelopmentRecoveryOpts)
middleware.RecoveryWithCustomFunc(customHandler)
```

### CSRF

Protects against cross-site request forgery using session-based tokens. Uses constant-time comparison and supports exclusion patterns:

```go
middleware.VerifyCSRF(&middleware.CSRFOpts{
    ExcludePatterns: []string{"/api/.*", "/webhook"},
})
```

The token is a per-session secret: it is stored in the session, mirrored into the `XSRF-TOKEN` cookie, and not rotated on each request. See [CSRF Protection](/docs/security/csrf).

### CORS

A browser stops a page on one origin — `https://app.example.com` — from
reading a response from another, such as your API at `https://api.example.com`,
unless the response says that origin may. CORS (Cross-Origin Resource Sharing)
is those response headers. Before a request with a JSON body, or any method
other than `GET`, `HEAD` or `POST`, the browser first sends an `OPTIONS`
request, called a *preflight*, to ask.

You only need CORS for routes a page on another origin calls directly: a public
API, an embedded widget's beacon. Your own pages are on your own origin and
need none.

Install it as HTTP middleware, so it answers a preflight before any route is
matched:

```go
// bootstrap/http_middleware.go
func LoadHTTPMiddlewares() []app.HTTPMiddleware {
    return []app.HTTPMiddleware{
        middleware.Recoverer(),
        middleware.RouterCORS(&middleware.CORSOpts{
            AllowedOrigins: []string{"https://app.example.com"},
            AllowedMethods: []string{"GET", "POST", "PUT", "DELETE"},
            AllowedHeaders: []string{"Content-Type", "Authorization"},
            Paths:          []string{"/api"},
        }),
        middleware.RequestLogger(),
        middleware.MethodOverride,
    }
}
```

| Option | Default | Meaning |
|---|---|---|
| `AllowedOrigins` | none | Origins that may call, such as `https://app.example.com`. `"*"` allows any |
| `AllowedMethods` | `GET`, `POST`, `HEAD` | Methods a preflight may ask for |
| `AllowedHeaders` | `Content-Type` | Request headers a preflight may ask for |
| `ExposeHeaders` | none | Response headers the page's script may read beyond the basic ones, such as a rate limit's remaining count |
| `AllowCredentials` | `false` | Lets the browser send cookies and read the response |
| `MaxAge` | browser default | How long the browser may cache a preflight, rounded up to whole seconds |
| `Paths` | every path | Path prefixes to apply CORS to. `/api` covers `/api` and `/api/…`, not `/apis` |

Write an origin the way a browser sends it: a scheme and a host, plus a port
only when it is not the default. Don't worry about case, a trailing slash or
an explicit `:443` — they are normalised for you.

Some configurations stop the application at startup rather than run:

- **`AllowCredentials` with `"*"`.** That would let any site act with your
  visitor's session. List the origins instead.
- **`"null"`.** It is the origin of every sandboxed iframe and local file, so
  allowing it allows all of them.
- **A value that is not an origin**, such as one with a path or no scheme.

#### On individual routes

`middleware.CORS` is the same policy as route middleware. Route middleware
only runs on a route that matched, so give the path an `OPTIONS` route too, or
the preflight is answered 404 and the browser reports a CORS error:

```go
cors := middleware.CORS(&middleware.CORSOpts{AllowedOrigins: []string{"*"}})
r.Options("/api/v1/beacon", cors)
r.Post("/api/v1/beacon", cors, handler)
```

#### Behaviour and limits

A request from an origin you have not allowed gets no CORS headers, and the
browser refuses to hand the response to the page. A preflight from such an
origin is answered without running your handler.

**CORS is not access control.** For a simple request, your handler still runs
whatever the origin; only the browser's reading of the response is blocked.
Anything that isn't a browser — `curl`, a server — ignores CORS entirely.
Protect the route with [authentication](/docs/security/authentication) as
well.

### Method Override

Enables PUT, PATCH, and DELETE on HTML forms via `_method` field or `X-HTTP-Method-Override` header:

```go
middleware.MethodOverride
```

Usage in forms:

```html
<form method="POST" action="/tasks/1">
    <input type="hidden" name="_method" value="DELETE">
</form>
```

## Next steps

- [Request handling](/docs/http/request-handling) — reading and validating what
  the request carries.
- [Error handling](/docs/http/error-handling) — what to return when middleware
  turns a request away.
- [CSRF protection](/docs/security/csrf) — the middleware a scaffolded project
  already runs.
