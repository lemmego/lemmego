---
title: Error Handling
type: docs
prev: docs/http/response-handling
next: docs/http/context
weight: 35
sidebar:
  open: true
---

Sometimes you can't answer a request. The record isn't there, the visitor
isn't signed in, the input makes no sense. HTTP has a status code for each of
those, and it matters which one you send — a `404` and a `500` mean quite
different things to a browser, a crawler, a cache and your own monitoring.

The good news is that you don't have to build those responses yourself. Your
handler just **returns an error**, and the framework turns it into the right
status in the right format — an HTML error page for a browser, JSON for an API
client — in one place, the same way every time. That is why your handlers
return `error`.

## Typed HTTP errors

These are error values standing for a status code. Return one and the
framework knows what to send:

```go
app.ErrUnauthorized          // 401
app.ErrForbidden             // 403
app.ErrNotFound              // 404
app.ErrBadRequest            // 400
app.ErrMethodNotAllowed      // 405
app.ErrPageExpired           // 419
app.ErrUnprocessableEntity   // 422
app.ErrInternalServerError   // 500
```

Return them from handlers manually:

```go
func MyHandler(c app.Context) error {
    return app.ErrNotFound
}
```

A record the ORM could not find is a 404 too. `orm.ErrNotFound` — returned
as it is or wrapped with `%w` — is answered exactly as `app.ErrNotFound` is,
so a handler can pass the error up without checking for it:

```go
func Show(c app.Context) error {
    post, err := db.Model[Post]().Find(c, c.Param("id"))
    if err != nil {
        return fmt.Errorf("showing post: %w", err) // 404 when it does not exist
    }
    return c.JSON(post)
}
```

Any error with a `NotFound() bool` method that returns true is treated the
same way, so a package of your own can mark its errors without importing
`app`. An error that already carries a status — `app.ErrForbidden`, say —
keeps it.

## Context Error Helpers

The context provides convenience methods for common error responses:

```go
func MyHandler(c app.Context) error {
    return c.NotFound()
    return c.Unauthorized()
    return c.Forbidden()
    return c.BadRequest(err)
    return c.InternalServerError(err)
    return c.ValidationError(err)
    return c.PageExpired()
    return c.MethodNotAllowed()
    return c.UnprocessableEntity(err)
}
```

These methods automatically negotiate JSON vs HTML responses based on the request's `Accept` header.

## The built-in answers

You don't need to write anything to answer an error. When a handler returns
an error that carries a status — one of the errors above, a not-found error,
an error type of your own (see [below](#custom-error-types)), or a request
body that could not be parsed — the framework answers it according to who
asked:

| Who asked | The answer |
|---|---|
| An Inertia page (the `X-Inertia` header) | a `303` redirect back, with the message under `errors.message` for the page to show |
| A browser (its `Accept` header asks for HTML) | `templates/<status>.page.gohtml`, when that template exists; plain text otherwise |
| Anything else | `{"message": "Not Found"}` as JSON when the client wants JSON; plain text otherwise |

HTML is checked before JSON, because a browser's `Accept` ends in `*/*`,
which would also read as wanting JSON.

The message is the one your error carries. The framework's standard texts —
`Not Found`, `Forbidden` — are translated into the request's locale; a message
you wrote yourself is sent as it is.

The exception is a `5xx` in production. `c.InternalServerError(err)` carries
its cause — `server error: dial tcp 10.0.0.5:3306: …` — and the cause is for
your logs, not your users, so in production the client gets the status's
standard message, `Internal Server Error`, and the cause is logged with the
request. Outside production the message is shown as it is.

A validation error keeps its own answer: a `422` with each field's message,
or, for an Inertia form, back to the form with the errors on its fields. See
[Input structs and validation](/docs/http/request-handling#input-structs-and-validation).

### Unexpected errors

Any other error — a failed query, a nil map, anything without a status — is a
`500`, and it is logged. What the client sees depends on the environment:

- **In production**, the message is `Internal Server Error`, and a browser
  gets the 500 page. Nothing about the failure leaves the server.
- **Outside production**, the message is the error's own text, so you see
  what went wrong. An Inertia request gets it as plain text, which Inertia
  shows in its error dialog.

### Returning an `app.M` (deprecated)

A handler that returns an `app.M` as its error — `return app.M{"ok": true}`,
which compiles because `app.M` implements `error` — answers `200` with the
map's JSON, wrapped or not. That is deprecated in v0.8: the first such answer
in a process logs a warning naming the route, and v0.9 removes `app.M`'s
`Error` method, so the compiler will point at every one left. Answer with
`return c.JSON(app.M{"ok": true})`.

### Error pages

Every new project ships pages for the statuses a browser meets most, in
`templates/`:

- `401.page.gohtml`
- `403.page.gohtml`
- `404.page.gohtml`
- `419.page.gohtml`
- `500.page.gohtml`

Each is rendered with three values: `title` (the status as text, `"404"`),
`message` and `status`. Edit them freely. To give another status a page, add
a template named after it — `templates/429.page.gohtml` for too many
requests:

```html
{{template "base" .}} {{ define "content" }}
<main class="error">
    <h1>{{ .title }}</h1>
    <p>{{ .message }}</p>
    <p>Slow down a little and try again in a minute.</p>
</main>
{{ end }}
```

A status with no template gets plain text.

The pages are rendered by `lemmego.org/res`, which registers itself when it is
imported; a new project's `cmd/app/main.go` imports it to load the templates.
To render error pages some other way, register your own renderer with
`app.RegisterErrorPages` in `main`, before `app.Run`. Report `false` for a
status you have no page for, and that status gets plain text:

```go
app.RegisterErrorPages(func(c app.Context, status int, message string) (bool, error) {
    page, ok := errorPages[status] // your own rendered HTML, by status
    if !ok {
        return false, nil
    }
    c.SetStatus(status)
    return true, c.HTML(page)
})
```

## Answering an error your own way

Sometimes you want one error answered differently — an unauthenticated
visitor sent to the sign-in page rather than shown a 401. Add an `ErrMap` to
your bundle in `bootstrap/app.go`. An entry answers its error before the
built-in answer is considered; every error without an entry keeps the
built-in one:

```go
// bootstrap/app.go
func App() app.Bundle {
    return app.Bundle{
        // ...
        ErrMap: app.ErrMap{
            app.ErrUnauthorized: func(c app.Context) error {
                return c.Redirect("/login")
            },
        },
    }
}
```

The handler can read the error with `c.Get("error")`.

### How an error finds its entry

An entry answers its error whether you return it bare or wrapped —
`fmt.Errorf("loading the post: %w", app.ErrForbidden)` reaches the
`app.ErrForbidden` entry. The application walks the error's chain from the
outside in, as `errors.Is` does, and the first error in it that has an entry
answers. At each error it looks for:

1. **The entry that is that error.** An `app.ErrForbidden` entry answers
   `app.ErrForbidden`; an entry keyed by your package's sentinel answers that
   sentinel.
2. **Otherwise, an entry of the same type.** `app.ErrForbidden` is a
   `*app.ForbiddenError`, so its entry also answers the `*ForbiddenError` that
   `c.Forbidden(err)` returns, and an entry keyed by `&PaymentError{}` answers
   every `*PaymentError`.

Errors made with `errors.New`, `fmt.Errorf` or `errors.Join` all share a type,
so they match by identity only: an entry keyed by your own `errors.New`
sentinel answers that sentinel, wrapped or bare, and nothing else.

```go
var ErrQuotaExceeded = errors.New("quota exceeded")

ErrMap: app.ErrMap{
    ErrQuotaExceeded: func(c app.Context) error {
        return c.Redirect("/billing")
    },
},
```

An error with its own `Is` or `As` method is asked about each entry only when
nothing in its chain matched directly. `orm.ErrNotFound`, wrapped or not, is
answered as `app.ErrNotFound`, so an `app.ErrNotFound` entry answers every
404.

## Custom Error Types

Implement the `HttpError` interface for custom typed errors:

```go
type ValidationFailed struct {
    Field   string
    Message string
}

func (e *ValidationFailed) GetHttpMessage() app.HttpMessage {
    return app.HttpMessage{
        Status: http.StatusUnprocessableEntity,
        Message: e.Field + ": " + e.Message,
    }
}
```

## App-Level Error Handling

The framework's recovery middleware catches panics and returns appropriate responses:

```go
middleware.Recovery()                     // Production: log + 500
middleware.RecoveryWithOpts(middleware.DevelopmentRecoveryOpts) // Dev: log + stack trace
```

## Next steps

- [Context](/docs/http/context) — the error helpers on the request context.
- [Logging](/docs/logging) — where a failed request gets written down.
- [Request debugging](/docs/observe/) — reading back everything one request
  did.
