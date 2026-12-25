---
title: Routing
type: docs
prev: docs/http/
next: docs/http/middleware
weight: 31
sidebar:
  open: true
---

## What a route is

When someone visits your site, their browser sends your application a short
message. Stripped of everything else, it comes down to two pieces of
information:

```text
GET /users/42
```

A **method** — `GET` — telling you what kind of action this is, and a
**path** — `/users/42` — telling you what it concerns. That is very nearly all
you are given, and from it you have to decide which of your Go functions
should answer.

A **route** is how you write down one of those decisions. It pairs a method
and a path with a function to run:

> `GET` + `/hello` → run this function

That is all a route is. Your whole application is, underneath, a list of these
pairings, and the **router** is what holds the list and finds the right one
when a request arrives. The function it picks is called a **handler**, because
it handles the request.

If nothing matches, there is no function to run, so your visitor gets a `404
Not Found`. That is not a bug in your code — just the absence of a line
covering that address.

### Methods

The method is a verb describing intent, and the convention is near-universal:

| Method | Means | Typically |
|---|---|---|
| `GET` | fetch something, change nothing | viewing a page |
| `POST` | create something | submitting a form |
| `PUT` | replace something | saving a whole record |
| `PATCH` | change part of something | editing one field |
| `DELETE` | remove something | deleting a record |

Nothing in HTTP stops you breaking these meanings — you *could* delete a
record from a `GET` route. But browsers, caches and crawlers all assume you
have not, and they will happily re-request a `GET` on their own. So keep
`GET` for reading, always.

## Writing routes

You'll write your routes in `internal/routes/`. Each method on the router
registers one:

```go
// internal/routes/web.go
package routes

func WebRoutes(a app.App) {
    r := a.Router()

    r.Get("/hello", func(c app.Context) error {
        return c.Text([]byte("World"))
    })

    r.Post("/submit", func(c app.Context) error {
        return c.JSON(app.M{"status": "ok"})
    })
}
```

Read that first one as: *when a `GET` arrives for `/hello`, run this
function.*

Your handler takes one argument, `c app.Context`, and returns an `error`. That
argument carries everything about the request, and it is also how you answer —
`c.Text` sends plain text, `c.JSON` sends JSON. Return `nil` and you are
saying the request is answered; return an error and the framework turns it
into an error page or a JSON error for you, so you don't have to build one.

`app.M` is just shorthand for `map[string]any`, so that second handler sends
`{"status":"ok"}`. Always answer through `c.JSON`: returning an `app.M` as
the handler's error still sends it in v0.8, but is deprecated and stops
compiling in v0.9.

There is a method for every HTTP method: `Get`, `Post`, `Put`, `Patch`,
`Delete`, `Head`, `Options`, `Connect` and `Trace`.

## Route parameters

Most of your addresses won't be fixed. `/users/42` and `/users/43` are
different pages, and you obviously can't write a route for each one — you
don't know your users' ids yet, and there may be millions of them.

So a path pattern can have a **hole** in it, with a name:

```text
/users/{id}
```

That matches `/users/42`, `/users/43`, and `/users/` followed by anything
without a slash in it. Whatever lands in the hole — `42` — is the **route
parameter**, and the router keeps it for you under the name you chose. You
read it back with `c.Param("id")`:

```go
r.Get("/users/{id}", func(c app.Context) error {
    id := c.Param("id")
    return c.Text([]byte("User: " + id))
})
```

One route now serves every user, and the parameter tells your handler which
one was asked for.

Two things to keep in mind about that value:

- **You always get a string**, because a URL is text. `/users/42` hands you
  `"42"`. Ask for the type you want instead, and `/users/banana` is an error
  that answers 400 when you return it:

  ```go
  id, err := c.ParamAs[int64]("id")
  if err != nil {
      return err // 400: path parameter "id" must be an integer
  }
  ```

  See [Context](/docs/http/context#url-parameters-and-query-strings) for the
  types it reads.
- **Somebody else typed it.** Anyone can request `/users/999999` or
  `/users/'%20OR%201=1`, so treat it as input you need to check, never as a
  fact about your data.

You can have several parameters in one pattern, and each fills exactly one
segment — it stops at the next `/`:

```go
r.Get("/launch/{slug}/comments/{commentID}", handlers.ShowComment)
```

{{< callout type="info" >}}
**A hole must be a whole segment.** `/users/{id}` is valid; `/user-{id}` and
`/@{handle}` are not, because there the fixed text and the hole share one
segment, and Go's router cannot split a segment in two.

If you want a URL of that shape — `/@alice`, say — rewrite the path in
[HTTP middleware](/docs/http/middleware) before matching happens: the request
arrives for `/@alice`, your middleware turns it into `/u/alice`, and an
ordinary `/u/{handle}` route answers it.
{{< /callout >}}

## Route groups

Sometimes you'll have twenty routes that all start with `/api`, and fifteen
that all need the same sign-in check. A **group** lets you say either of those
things once.

It helps to know what a group actually is, because it is less than it sounds:
it is a small object holding a path prefix and a list of middleware, and it
sticks both onto each route as you register it. When you call
`api.Get("/users", …)` on a group whose prefix is `/api`, what reaches the
router is an ordinary route for `/api/users`. Once your routes are registered
there is no group left at all — just routes, exactly as if you had typed each
one out in full.

So a group costs you nothing while your application runs. What you get is
writing the prefix and the rule **once**:

```go
api := r.Group("/api")
api.Get("/users", handlers.UserIndex)    // → /api/users
api.Post("/users", handlers.UserStore)   // → /api/users

admin := r.Group("/admin")
admin.UseBefore(auth.Protected)          // applies to every route below
admin.Get("/dashboard", handlers.AdminDashboard)
```

Every route in that `admin` group now needs a signed-in user, because
`UseBefore` attached the check to the group instead of to each route.

That is the real reason to reach for a group. Repeating `auth.Protected` on
thirty admin routes works fine until the day you add the thirty-first and
forget — and that one unprotected route will look exactly like its thirty
neighbours in the file. Put it on the group and a new route cannot forget
something it never had to mention.

Groups nest, and the prefixes join:

```go
v1 := api.Group("/v1")
v1.Get("/products", handlers.ProductIndex)   // → /api/v1/products
```

A group can also prefix the [names](#naming-routes) of its routes, so you
write `admin.` once rather than on every route:

```go
admin := r.Group("/admin").Name("admin.")
admin.Get("/dashboard", handlers.AdminDashboard).Name("dashboard") // admin.dashboard
```

## Naming routes

Sooner or later you'll need a route's address somewhere else in your code: a
redirect after a form is saved, a link in an email, a test. Spelling the path
out each time — `"/posts/" + strconv.Itoa(id)` — works until the day you move
the route, and then every copy is silently wrong.

Give the route a **name** instead, and build its address from the name:

```go
r.Get("/posts/{id}", handlers.PostShow).Name("posts.show")
```

```go
// in any handler
url, err := c.URL("posts.show", post.ID)   // https://example.com/posts/42
path, err := c.RoutePath("posts.show", 42) // /posts/42
return c.RedirectRoute("posts.show", post.ID)
```

- `c.URL` builds the **absolute** URL, starting with your `APP_URL` — what you
  want in an email or anything leaving your site.
- `c.RoutePath` builds just the path — what you want in a link on your own
  pages.
- `c.RedirectRoute` redirects to the path, with `302` unless you set another
  status first.

The values you pass fill the route's parameters **in order**. Each can be a
string, any integer, or any value with a `String()` method; strings are
escaped for you, so `"a b"` becomes `a%20b`. If you'd rather a model decide
how it appears in a URL — by its slug, say — give it a `RouteKey` method:

```go
func (p *Post) RouteKey() string { return p.Slug }

c.URL("posts.show", post) // https://example.com/posts/hello-world
```

Add a query string with `app.Query` as the last value. Its keys are written
sorted, so the same values always build the same URL:

```go
c.RoutePath("posts.index", app.Query{"page": 2, "tag": []string{"go", "web"}})
// /posts?page=2&tag=go&tag=web
```

Outside a request — in a job, a command or an event listener — use
`app.URL` with the context you were given. Any context the application hands
you knows which application it belongs to:

```go
link, err := app.URL(ctx, "posts.show", postID)
```

And for a link that must prove it came from you, such as an unsubscribe link,
`signedurl.Route` signs it with your `APP_KEY`. Protect the route with
`signedurl.Middleware`:

```go
link, err := signedurl.Route(ctx, "newsletter.unsubscribe", 7*24*time.Hour, sub.ID)
```

### When a name or a value is wrong

You'll get an error rather than a broken link:

- a name nothing registered wraps `app.ErrUnknownRoute`;
- too few or too many values, an empty string, a value of a type with no URL
  form, or one a [constraint](#constraining-parameters) refuses, wraps
  `app.ErrRouteParams`.

Returned from a handler, either answers 500 like any other error, so a typo
cannot quietly send your visitor somewhere wrong.

Two routes with the same name are caught before your application serves its
first request: it refuses to start and tells you which two routes clash.

## Constraining parameters

A parameter matches anything without a slash, so `/posts/{id}` matches
`/posts/banana` too. When only some values make sense, say so with `Where`:

```go
r.Get("/posts/{id}", handlers.PostShow).Where("id", app.Digits)
```

Now `/posts/banana` answers `404` before your handler runs, and
`c.URL("posts.show", "banana")` is an error. These are ready to use:

| Constraint | Accepts |
|---|---|
| `app.Digits` | one or more digits: `42` |
| `app.Alpha` | letters: `abc` |
| `app.AlphaNumeric` | letters and digits: `a1` |
| `app.Slug` | lower-case words joined by hyphens: `hello-world-2` |
| `app.UUID` | a UUID: `123e4567-e89b-12d3-a456-426614174000` |
| `app.OneOf("draft", "published")` | exactly one of the values given |

A constraint is just `func(string) bool`, so you can write your own. It runs
on every request to the route, so keep it to a quick look at the string.

## Resource routes

Most of what an application stores — posts, projects, invoices — gets the same
handful of pages: a list, a form to create one, the store, one item, a form to
edit it, the update, and the delete. A **resource** registers all of them, with
names, from one struct:

```go
r.Resource("posts", app.Resource{
    Index:   handlers.PostIndex,
    Create:  handlers.PostCreate,
    Store:   handlers.PostStore,
    Show:    handlers.PostShow,
    Edit:    handlers.PostEdit,
    Update:  handlers.PostUpdate,
    Destroy: handlers.PostDestroy,
})
```

| Field | Method and path | Name |
|---|---|---|
| `Index` | `GET /posts` | `posts.index` |
| `Create` | `GET /posts/create` | `posts.create` |
| `Store` | `POST /posts` | `posts.store` |
| `Show` | `GET /posts/{id}` | `posts.show` |
| `Edit` | `GET /posts/{id}/edit` | `posts.edit` |
| `Update` | `PUT /posts/{id}` (and `PATCH`) | `posts.update` |
| `Destroy` | `DELETE /posts/{id}` | `posts.destroy` |

Leave a field out and its route isn't registered. For a JSON API, use
`r.APIResource`, which leaves out `Create` and `Edit` — the two routes that only
serve an HTML form.

`lemmego gen handler post` writes the seven handlers and a `PostResource()`
function returning this struct, so registering them is one line:
`r.Resource("posts", handlers.PostResource())`.

`Resource` returns the set of routes it registered, so you can configure them
together:

```go
r.Resource("posts", handlers.PostResource()).
    Param("post").          // /posts/{post}, read with c.Param("post")
    Where(app.Digits).      // constrain that parameter on every route
    Writes().               // just store, update and destroy…
    UseBefore(auth.Protected) // …need a signed-in user
```

`Reads()` selects the other four. On a group, a resource takes the group's path
and name prefixes: `r.Group("/admin").Name("admin.").Resource("posts", …)`
serves `/admin/posts`, named `admin.posts.index` and so on.

## When the routing table is checked

Your routes are registered while your application boots — by your route files
and by modules — and checked once, just before it serves its first request.
At that point each route's middleware and handlers are joined into one list,
so a request doesn't rebuild it. Every problem found is reported together and
your application doesn't start:

```text
the routing table has 2 problems:
  - route name "posts.show" is given to both GET /posts/{id} and GET /p/{id}
  - GET /posts/{id}: Where("slug") names a placeholder the path does not have
```

Registering a route or middleware after that point panics, because nothing
would ever run it. Register everything in a route file or a provider.

## Middleware on a route

**Middleware** is a function that runs *before* your handler and gets to
decide whether your handler runs at all — a checkpoint on the way in. Checking
that somebody is signed in is the usual example: look at the request, then
either wave it through or answer it yourself with a redirect to the sign-in
page.

The good news is that there is nothing new to learn here. Middleware in
Lemmego is not a special type — it is an ordinary handler, listed before the
one that answers:

```go
r.Get("/search", auth.OptionalAuth, handlers.SearchIndex)
r.Post("/posts", auth.Protected, handlers.PostStore)
```

Each one runs in turn. To pass control along, a handler calls `c.Next()`; to
stop the chain, it simply returns without calling it. That is how
`auth.Protected` turns away a visitor who is not signed in.

And `auth.Protected` is `func(c app.Context) error`, exactly like the handlers
you write. That is the entire contract — there is no middleware interface for
you to satisfy.

[Middleware](/docs/http/middleware) covers writing your own, and the second
kind that wraps the entire router.

## Registering your route files

Writing a function full of routes is not quite enough — something has to call
it. You'll find that list in `bootstrap/routes.go`:

```go
// bootstrap/routes.go
package bootstrap

func LoadRoutes() []app.RouteCallback {
    return []app.RouteCallback{
        routes.WebRoutes,
        routes.ApiRoutes,
    }
}
```

A `RouteCallback` is just `func(a app.App)` — a function that gets handed your
running application and uses it to reach `a.Router()`. When you add a new route
file, add its function here too.

Don't worry about creating this file: `lemmego new` writes it for you, with
`WebRoutes` and `ApiRoutes` already listed.

## Router reference

`a.Router()` returns an `app.Router`, which is a pointer to the router itself,
`*app.HTTPRouter`:

```go
func (r *HTTPRouter) Group(prefix string) *Group
func (r *HTTPRouter) UseBefore(handlers ...Handler)
func (r *HTTPRouter) UseAfter(handlers ...Handler)
func (r *HTTPRouter) Get(pattern string, handlers ...Handler) *Route
// … Post, Put, Patch, Delete, Head, Options, Connect, Trace
func (r *HTTPRouter) Resource(name string, res Resource) *ResourceRoutes
func (r *HTTPRouter) APIResource(name string, res Resource) *ResourceRoutes
func (r *HTTPRouter) Path(name string, params ...any) (string, error)
func (r *HTTPRouter) Use(middlewares ...HTTPMiddleware)
func (r *HTTPRouter) HasRoute(method string, pattern string) bool
func (r *HTTPRouter) Routes() []RouteInfo
func (r *HTTPRouter) Handle(pattern string, handler http.Handler)
func (r *HTTPRouter) HandleFunc(pattern string, handler func(http.ResponseWriter, *http.Request))
```

A `*Route` has `Name`, `Where`, `UseBefore` and `UseAfter`, each returning the
route so they chain. A `*Group` has the same registration methods as the
router, plus `Group`, `Name`, `UseBefore` and `UseAfter`.

`Handle` and `HandleFunc` mount a plain `net/http` handler, for reusing code
written against the standard library.

## Inspecting routes

### Listing every route

Want to see everything you have registered, including the routes modules
added on your behalf? The `list-routes` tool on the [MCP server](/docs/mcp)
reports every route's method, resolved path and the function that serves it,
from your running application.

From Go, `Router().Routes()` returns the same table as `[]app.RouteInfo`:

```go
for _, r := range a.Router().Routes() {
    fmt.Printf("%-6s %-30s %s\n", r.Method, r.Path, r.Handler)
}
```

Each `RouteInfo` carries:

| Field | Holds |
|---|---|
| `Method` | `GET`, `POST`, … |
| `Path` | The full pattern, group prefixes included, such as `/posts/{id}` |
| `Handlers` | How many handlers the route runs |
| `Middlewares` | How many before- and after-middleware the route runs |
| `Handler` | The last handler's package-qualified function name, such as `example.com/app/internal/handlers/post.PostStoreHandler`. A closure reads as its enclosing function with a `.funcN` suffix |
| `Name` | The route's name, such as `posts.show`, or empty |
| `Params` | The path's parameters in order, such as `["id"]` |

Routes you mounted with `Handle` or `HandleFunc` go straight to the standard
library's mux, so they are not in this list.

### Finding the matched route from HTTP middleware

[HTTP middleware](/docs/http/middleware#http-middleware) runs before the router
has picked a route, so it cannot simply ask which one it is. If your
middleware needs to know — to label a metric with `/posts/{id}` instead of
`/posts/42`, say — wrap the request's context with `app.ObserveRoute`. The
router calls your function once, with the matched route, before that route's
middleware and handlers run:

```go
func RouteMetrics(next http.Handler) http.Handler {
    return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
        var matched app.RouteInfo
        ctx := app.ObserveRoute(r.Context(), func(info app.RouteInfo) {
            matched = info
        })
        next.ServeHTTP(w, r.WithContext(ctx))

        if matched.Path != "" {
            slog.Info("request", "route", matched.Path, "handler", matched.Handler)
        }
    })
}
```

A request that no route matched — a static file, the 404 catch-all — is never
reported, so your function is not called and `matched` stays empty.

## Next steps

- [Middleware](/docs/http/middleware) — writing your own checkpoints.
- [Request handling](/docs/http/request-handling) — reading form and JSON
  bodies, and validating them.
- [Context](/docs/http/context) — the full API of the `c` every handler
  receives.
