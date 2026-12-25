---
title: Context
type: docs
prev: docs/http/error-handling
next: docs/http/api-docs
weight: 36
sidebar:
  open: true
---

Every handler you write takes one argument — `c app.Context` — and that single
value is how you do everything. It is the request and the response in one
object: you read from it to find out what was asked, and you call methods on
it to answer.

```go
func Show(c app.Context) error {
    id := c.Param("id")           // reading: what was asked for
    return c.JSON(app.M{"id": id}) // answering
}
```

Through `c` you reach the URL parameters, the query string, the body, uploaded
files, headers and cookies, the session, the signed-in user, and every way of
replying. You will not often need to import anything else inside a handler.

This page is the full list, so treat it as reference rather than something to
read through — the pages before it cover the parts you need first.

`app.Context` is `*app.Ctx`: one value per request, built by the router. It is
a concrete type rather than an interface, so every method below is an ordinary
method call, and a test that needs one builds a real one with
`app.NewContext(a, w, r)` instead of implementing anything:

```go
type Context = *Ctx
```

### `c` is a `context.Context`

Most of what you call from a handler — a query, the cache, the queue, mail,
notifications — takes a `context.Context` first. Pass `c`:

```go
posts, err := cache.Remember(c, "posts:front", time.Hour, loadFrontPage)
err = notify.Send(c, user, PostPublished{Title: post.Title})
```

`c` answers `Deadline`, `Done`, `Err` and `Value` from the request's own
context, read at the moment you call them, so a value a middleware put on the
request is seen and `c` is cancelled when the visitor goes away.
`c.RequestContext()` still returns the request's context, if you'd rather pass
that.

{{< callout type="warning" >}}
**Don't keep `c` in a goroutine that outlives the request.** Like the request's
context, it is cancelled when the response is sent. Give background work
`context.WithoutCancel(c)` or a context of its own.
{{< /callout >}}

If you write a middleware that replaces the request to add a value, derive the
new context from `c.RequestContext()`, not from `c` itself — `SetRequest`
panics on a request whose context was derived from `c`, since every lookup
would go round in a circle:

```go
c.SetRequest(c.Request().WithContext(context.WithValue(c.RequestContext(), key, v)))
```

A module that reads one value on every query, such as a database connection,
can declare an `app.CtxKey` and set it with `c.SetValue(key, v)`: `c` keeps it
in a field of its own, so looking it up costs the same however many values the
request carries, and it is put on the request's context too.

## Request Data

### URL Parameters and Query Strings

```go
id := c.Param("id")           // Route parameter: /users/{id}
page := c.Query("page")       // Query string: ?page=2
```

Both are strings. To have one parsed, name the type:

```go
id, err := c.ParamAs[int64]("id")             // /users/42 → 42
page, err := c.QueryAs[int]("page")           // ?page=2 → 2
key, err := c.ParamText[uuid.UUID]("key")     // anything with UnmarshalText
since, err := c.QueryText[time.Time]("since") // ?since=2026-12-01T10:00:00Z
```

`ParamAs` and `QueryAs` take a string, a `bool`, any integer size or a float —
or a type of your own defined on one, such as `type Status string`. Any other
type does not compile; one whose pointer has an `UnmarshalText` method, such as
a UUID, a `time.Time` or a `netip.Addr`, is read with `ParamText` and
`QueryText`. Integers are decimal, a boolean is anything `strconv.ParseBool`
reads plus a checkbox's `on` and `off`, and `NaN` and `Inf` are not numbers.

A value that is missing, empty, or cannot be read as the type is an
`*app.ParamError`. Return it and the client gets a **400** whose message names
the parameter — `path parameter "id" must be an integer`, `query parameter
"page" is required` — as JSON or plain text, in production too. The value sent
is kept out of the message (it is on the error, as `Value`). To answer it some
other way, put a `&app.ParamError{}` key in your error map.

A query parameter with a default takes it from `QueryOr`:

```go
limit, err := c.QueryOr[int]("limit", 20)  // ?limit= or no limit → 20
if err != nil {
    return err // ?limit=all → 400: query parameter "limit" must be an integer
}
```

Only an absent or empty value is the default. One that is there but cannot be
read is the same 400 `QueryAs` gives, not a silent fallback. `QueryTextOr` is
the same for `QueryText`. There is no `ParamOr`: a route that matched has every
parameter in its pattern.

A missing value is also `app.ErrMissingParam`, for code that needs to tell it
apart itself: `errors.Is(err, app.ErrMissingParam)`.

### Request Body & Form Data

```go
body, _ := c.Body()              // Raw form body (map[string][]string)
form, _ := c.Form()              // Parsed form (supports multipart)
```

### File Uploads

```go
file, header, err := c.FormFile("avatar")  // Get uploaded file
if c.HasFile("avatar") {                    // Check if file was uploaded
    // Process file
}
```

### Content Type Detection

```go
c.HasJSONRequest()              // Content-Type: application/json
c.HasFormDataRequest()          // Content-Type: multipart/form-data
c.HasFormURLEncodedRequest()    // Content-Type: application/x-www-form-urlencoded
c.HasMultiPartRequest()         // Is multipart request?
```

### Request Metadata

```go
r := c.Request()              // *http.Request
w := c.ResponseWriter()        // http.ResponseWriter
ctx := c.RequestContext()      // context.Context
method := r.Method
path := r.URL.Path
```

## Input Decoding

```go
// Decode JSON body into struct
var input MyInput
if err := c.DecodeJSON(&input); err != nil { ... }

// Parse the body, whatever it is: the Content-Type picks the decoder
if err := c.ParseInput(&input); err != nil { ... }

// Parse and validate: MyInput has a Validate method
input, err := c.Validate[MyInput]()
```

`c.Validate[T]()` is `c.Inputs().Validate[T]()`; see
[Request handling](/docs/http/request-handling#input-structs-and-validation).

## Content Negotiation

```go
c.WantsJSON()           // prefers JSON: Accept ranks it first, or an XHR accepting */*
c.WantsHTML()           // accepts text/html
c.WantsXML()            // accepts application/xml
```

`WantsJSON` asks what the client prefers, not what it would accept. A browser
accepts anything, ending its `Accept` with `*/*;q=0.8`, so it does not want
JSON. A signed-out browser is redirected to the login page, while an API
client gets a 401.

## Reading State

```go
c.IsReading()           // Is this a GET/HEAD/OPTIONS request?
c.Status()              // Get current response status code
```

## Request-Scoped Storage

Store and retrieve data across middleware and handlers:

```go
// Set in middleware
c.Set("user", currentUser)

// Get in handler
user, ok := c.GetAs[*User]("user")
```

`GetAs` reports false for a key nobody set and for a value of another type,
where `c.Get("user").(*User)` panics on either.

### Load something once per request

When several parts of one request read the same thing, such as the tenant's
settings or the user's permissions, `c.Memo` loads it the first time and hands
every later caller the same value:

```go
settings, err := c.Memo[*Settings]("settings:"+tenantID, func() (*Settings, error) {
    return repo.Settings(ctx, tenantID)
})
```

`app.Memo(c, key, load)` is the same call as a function.

Unlike `c.Set`, the memo is shared by every `Context` built from the request,
however early in the chain it was built. A repository that has only a
`context.Context` uses `app.MemoContext`. A failed load is not kept, so the next
caller tries again. After the request changes something it memoized, call
`app.ForgetMemo(ctx, key)` so the rest of the request reads it afresh.

Outside a request, as in a queued job, there is no memo and every call loads.
Give a job's context one with `app.WithMemo(ctx)`.

## Session Access

```go
// Read
val := c.Session("key")                       // any
cartID, ok := c.SessionAs[int64]("cart_id")   // typed

// Write
c.PutSession("key", value)

// Read and remove
val := c.PopSession("key")
cartID, ok := c.PopSessionAs[int64]("cart_id")
```

The typed reads report false for a missing key, a value of another type, or an
application without a session. `PopSessionAs` removes the value whatever its
type.

## Flash Messages

A flash is a value for the next request only — a "Saved" notice after a
redirect:

```go
c.Flash("success", "Post saved")             // for the next request
return c.RedirectRoute("posts.index")

notice, ok := c.Flashed[string]("success")   // on that request, as often as you like
c.FlashNow("error", "Fix the fields below")  // for the page this request renders
c.Reflash()                                  // carry a received flash over another redirect
```

An Inertia page receives the flash as `page.flash`, and a template rendered
with `res` as `.flash`. Code holding only a `context.Context` uses
`app.FlashTo(ctx, key, value)` and `app.Flashes(ctx)`. Flash messages need the
session provider; see [Session → Flash messages](/docs/session#flash-messages).

## Cookie Management

```go
// Read
cookie := c.Cookie("session_id")

// Write
c.SetCookie(&http.Cookie{
    Name:  "preference",
    Value: "dark-mode",
    Path:  "/",
})
```

## Headers

```go
// Read
ua := c.Header("User-Agent")

// Write
c.SetHeader("X-Request-Id", requestID)
```

## Status

```go
c.Status()                    // Get current status code
c.SetStatus(http.StatusCreated) // Set status
c.WriteStatus(http.StatusOK)  // Write status to response
```

## Response Types

### JSON

```go
return c.JSON(app.M{
    "id":    1,
    "name":  "John",
})
```

### XML

```go
// From a map
return c.XML(app.M{"status": "ok"})

// From a struct
return c.XML(myStruct)

// From a raw string
return c.XML("<status>ok</status>")
```

### HTML

```go
return c.HTML([]byte("<h1>Hello</h1>"))
```

### Text

```go
return c.Text([]byte("Hello, World!"))
```

### Redirect

```go
return c.Redirect("/dashboard")
return c.RedirectRoute("posts.show", post.ID) // by route name
return c.Back() // redirect to referrer
```

### URLs of named routes

```go
url, err := c.URL("posts.show", post.ID)        // absolute, from APP_URL
path, err := c.RoutePath("posts.edit", post.ID) // /posts/42/edit
```

See [Naming routes](/docs/http/routing#naming-routes).

### File Responses

```go
// Serve a file from the filesystem
return c.File("path/to/file.pdf")

// Serve a file from a storage disk
return c.StorageFile("uploads/report.pdf")

// Download a file with a custom filename
return c.Download("path/to/file.pdf", "report.pdf")
```

### Raw Write

```go
c.Write([]byte("raw data"))
```

## Template Rendering

### Go Templates

```go
import "lemmego.org/res"

tmpl := res.NewTemplate(c, "index.page.gohtml")
tmpl = tmpl.WithData(map[string]any{"title": "Hello"})
return c.Render(tmpl)
```

### Templ

```go
import "lemmego.org/templ"

return c.Templ(components.Hello("World"))
```

## Error Helpers

```go
c.Error(status, err)            // Send error with status code

// Typed errors (return these from handlers)
return c.InternalServerError(err)
return c.NotFound()
return c.NotFound(fmt.Errorf("user %d not found", id))
return c.BadRequest(err)
return c.Unauthorized(err)
return c.Forbidden(err)
return c.MethodNotAllowed(err)
return c.PageExpired(err)
return c.UnprocessableEntity(err)
return c.NoContent()              // 204

// Validation error helper
return c.ValidationError(err)
```

## Validation

```go
v := c.Validator()
v.Field("email", input.Email).Required().Email()
if err := v.Validate(); err != nil {
    return c.UnprocessableEntity(err)
}
```

## Storing Uploads

```go
stored, err := c.Store("avatar", "public", "avatars",
    app.MaxSize(2<<20), app.FileTypes("image/png", "image/jpeg"))
// stored.Path, stored.URL, stored.Size, stored.ContentType
// A failed rule or a missing file is a validation error under "avatar".

stored, err = c.Store("avatar", "", "avatars", app.StoreAs("user-42"))
// The default disk, stored as avatars/user-42.<sniffed extension>. With no
// MaxSize or FileTypes, UPLOAD_MAX_SIZE (10MB) and UPLOAD_ALLOWED_TYPES apply.

stored, err = c.Store("export", "", "imports", app.AnyType()) // any type

stored, err = c.StoreFile(header, "public", "gallery") // a file in hand

disk, err := c.Disk("s3") // a disk, for Put, Get, URL, TemporaryURL…
```

See [File System](/docs/filesystem/).

## Referer

```go
ref := c.Referer()            // Referer header
```

## Middleware Chain

```go
func myMiddleware(next app.Handler) app.Handler {
    return func(c app.Context) error {
        // Pre-processing
        err := next(c) // Call the next handler
        // Post-processing
        return err
    }
}
```

## App Access

```go
a := c.App()                  // Access the App instance
cfg := a.Config()             // Configuration
sess, ok := app.Lookup[*session.Session](a) // Session manager, if one is registered
fs := a.FileSystem()          // Filesystem manager
```

## Wrapping a Raw Handler

A handler registered through the router already receives a `Context`. The
exception is a **third-party `http.Handler` mounted on the router** — a
management dashboard, an embedded admin UI — which is handed an
`*http.Request` and nothing else, and is therefore cut off from auth, sessions
and the container.

`app.NewContext` bridges that gap:

```go
func guard(a app.App, next http.Handler) http.Handler {
    return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
        c := app.NewContext(a, w, r)
        if err := auth.Check(c); err != nil {
            http.Error(w, "unauthorized", http.StatusUnauthorized)
            return
        }
        next.ServeHTTP(w, c.Request())
    })
}
```

Two things to know:

- **`Set` rebinds the request.** Pass `c.Request()` to the handler you wrap,
  not the `r` you started with, or everything your check established — the
  loaded user, most of all — is silently dropped.
- **No router middleware has run.** A raw mount bypasses the handler chain
  entirely, so nothing has looked at the request's cookie yet. Call
  `auth.Check` yourself; reading the user without it finds nobody.

This is what the queue dashboard uses — see
[Queues](/docs/queue#web-dashboard). Reach for it nowhere else.

## Method Reference

`*Ctx` has every method of the interfaces below, and also `App`, `Config`,
`Services`, `Inputs`, `Next`, `Flash`, `FlashNow` and `Reflash`, and the typed reads, which are generic methods
and so cannot be declared by any interface: `GetAs`, `SessionAs`,
`PopSessionAs`, `Flashed`, `ParamAs`, `QueryAs`, `QueryOr`, `ParamText`, `QueryText`,
`QueryTextOr`, `Validate` and `Memo`. The interfaces remain for code that wants to
accept only part of a request — a helper that only writes a response can take
an `app.HttpResponder` — and `*Ctx` satisfies each of them.

```go
type Context = *Ctx

type GetSetter interface {
    Get(key string) any
    Set(key string, value any)
}

type HttpProvider interface {
    ParamQueryResolver      // Param, Query
    InputDecoder            // ParseInput, DecodeJSON
    BodyParser              // Body, Form, FormFile, HasFile, HasMultiPartRequest,
                            // HasFormDataRequest, HasFormURLEncodedRequest, HasJSONRequest
    RequestBodyValidator    // Validator
    HeaderGetSetter         // Header, SetHeader
    AcceptHeaderResolver    // WantsJSON, WantsHTML, WantsXML
    RequestGetSetter        // Request, SetRequest
    RequestResponseResolver // Request, ResponseWriter, RequestContext
    CookieGetSetter         // Cookie, SetCookie
    SessionGetSetter        // Session, PopSession, PutSession
    HttpResponder           // JSON, XML, Text, HTML, Templ, Redirect, Back, File,
                            // StorageFile, StreamFile, Download, Write, Render
    Downloader              // Download
    Uploader                // Store, StoreFile, Disk
    ErrorProvider           // Error, InternalServerError, NotFound, BadRequest,
                            // Unauthorized, Forbidden, PageExpired, MethodNotAllowed,
                            // UnprocessableEntity, NoContent, ValidationError
    IsReading() bool
    Status() int
    SetStatus(code int) HttpResponder
    WriteStatus(code int) HttpResponder
    Referer() string
}
```

## Next steps

- [Frontend](/docs/frontend/) — the rendering approaches behind the template
  helpers.
- [Session](/docs/session) — the store behind the session accessors.
- [The current user](/docs/security/current-user) — who is asking, on every
  authenticated path.
