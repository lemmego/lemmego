# Lemmego Core

[![Go Reference](https://pkg.go.dev/badge/lemmego.org/app.svg)](https://pkg.go.dev/lemmego.org/app)
[![Coverage Status](https://coveralls.io/repos/github/lemmego/lemmego/badge.svg?branch=main)](https://coveralls.io/github/lemmego/lemmego?branch=main)
[![codecov](https://codecov.io/gh/lemmego/lemmego/branch/main/graph/badge.svg)](https://codecov.io/gh/lemmego/lemmego)

The core of [Lemmego](https://lemmego.org), a full-stack web framework for Go:
routing, a request context, middleware, sessions, validation, configuration, a
service container and the provider system every other module arrives through.

> ⚠️ Pre-1.0 and under active development. Minor versions may change public
> APIs.

You rarely add this by hand — `lemmego new` generates a project that already
depends on it. Full documentation is at
[lemmego.org/docs](https://lemmego.org/docs).

## A handler

```go
import "lemmego.org/app"

func Show(c app.Context) error {
    id := c.Param("id")

    post, err := repos.Post(c.App()).FindByID(c, id)
    if err != nil {
        return c.NotFound(err)
    }

    return c.JSON(app.M{"post": post})
}
```

A handler is `func(c app.Context) error`. One value carries everything about
the request and every way of replying, and returning an error is how you hand
a failure to the framework's error mapping rather than writing a response for
it. An error with a status — `app.ErrNotFound`, `orm.ErrNotFound`, a
validation failure — is answered for you: a redirect back for an Inertia
request, `templates/<status>.page.gohtml` for a browser (with
`lemmego.org/res` imported, as `cmd/app/main.go` does), JSON otherwise. An
`ErrMap` entry answers one error differently, returned bare or wrapped: the
entry that is the error, or else one of its type (an `errors.New` sentinel
matches only itself).

You answer **once**. Pick the reply that fits and return it.

## Partial-update inputs

Use `req.Optional[T]` when an update must distinguish a field that was omitted
from one explicitly set to `null`. `Present` is false for an omitted field;
`Present` and `Null` are true for JSON `null`; otherwise `Value` holds the
decoded value. Form fields use the same presence tracking, with an empty field
represented as a present empty value.

```go
type UpdatePostInput struct {
    Description req.Optional[string] `json:"description" form:"description"`
}

func (i *UpdatePostInput) Validate(c app.Context) error {
    v := c.Validator()
    if i.Description.Present && !i.Description.Null {
        v.Field("description", i.Description.Value).Max(5000)
    }
    return v.Validate()
}
```

An omitted field can leave stored data untouched, while an explicit JSON
`null` can clear it. `Optional` is for request inputs; map it to the app's
domain update semantics before persisting.

## Routing

```go
func WebRoutes(a app.App) {
    r := a.Router()

    r.Get("/", handlers.Home)
    r.Post("/posts", handlers.Store)

    admin := r.Group("/admin")
    admin.UseBefore(auth.Protected, middleware.AdminOnly)
    admin.Get("/users", handlers.Users)
}
```

A group is a path prefix and a list of middleware, stamped onto each route as
you register it — so `UseBefore` on thirty admin routes is one line instead of
thirty, and once your routes are registered there is no group left at all.

Name a route to build its address instead of spelling it, and register a
resource's seven routes, named, from one struct:

```go
r.Get("/posts/{id}", handlers.PostShow).Name("posts.show").Where("id", app.Digits)
r.Resource("posts", handlers.PostResource()).Writes().UseBefore(auth.Protected)

url, err := c.URL("posts.show", post.ID) // absolute, from APP_URL
c.Flash("success", "Post saved")          // for the next request only
return c.RedirectRoute("posts.show", post.ID)
```

`a.Router()` is the concrete `*app.HTTPRouter`. Each route's middleware and
handlers are joined into one chain before the application serves; two routes
with one name stop the boot. `a.Router().Routes()` reports the whole table,
names included, which is what `lemmego/mcp`'s `list-routes` reads.

`c` is a `context.Context`, so a handler passes `c` to queries, the cache and
the queue.

## Binding the HTTP server

Set `APP_HOST` and `APP_PORT` to choose the listener address. An empty host
listens on all interfaces, port `0` picks a free one, and `net.JoinHostPort`
formatting keeps IPv6 addresses valid.

```ini
# .env
APP_HOST=127.0.0.1
APP_PORT=1490
```

## Configuration belongs to the application

Configuration is read from the environment once, when the application starts,
before any provider runs — the *configure phase*. Every module reads its own
variables into a typed configuration, your application's own settings are a
typed `configs.Settings`, and every variable that is missing or cannot be read
is reported together before anything is opened:

```go
webApp := app.Configure(app.WithSettings(configs.New))
```

`go run ./cmd/app config:check` runs the configure phase alone and exits 1
when there are problems. An empty value is the same as an unset one.

Each application keeps its own configuration, so two applications in one
process — two tests — never see each other's settings. Read it from where you
are:

| Where | The framework's | Your settings | A module's |
| --- | --- | --- | --- |
| a handler | `c.Config().URL` | `configs.From(c)` | `app.Lookup[*session.Config](c.App())` |
| a provider | `a.Config()` | `app.Lookup[*configs.Settings](a)` | `app.Lookup[*db.Config](a)` |
| a job, hook or command | `app.ConfigFrom(ctx)` | `configs.From(ctx)` | `app.GetFrom[*cache.Config](ctx)` |

The application puts itself on every context it hands out — each request's,
each job's, each command's (`cmd.Context()`), each dispatched event's, and
`apptest.App.Ctx()` — so `app.FromContext(ctx)` finds the application.
`app.GetFrom`, `app.ConfigFrom` and `configs.From` panic on a context with no
application; `app.LookupFrom` reports absence instead.

A module's configuration is changed in code with its provider's `Configure`
hook. Precedence, lowest first: defaults, the environment, the `Configure`
hook, `app.WithOverride`, then validation. A provider built from an
environment variable is wrapped in `app.Lazy`, and one kept only in some
environments in `app.When`. A provider that wraps a module's provider
implements `Unwrap() app.Provider` so the module's configuration is resolved;
a module's `Provide` reads its configuration with `app.RequireConfig`, which
fails with `app.ErrConfigNotResolved` when nothing resolved it.

## The service container

```go
return boot.Register(mailer) // inside Provide
mailer, ok := c.Services().Lookup[*mail.Mailer]() // inside a handler
```

Keyed by type, so there is nothing to name and nothing to spell wrong.

**`MustGet` panics when the service is absent.** Use it only for a required
dependency whose absence means the application is misconfigured. For an
optional service, use `Lookup` and handle the missing case. When startup
requires a service, use `Require` and return its error from `Provide`.

## Providers

A provider is a unit of setup. It receives a `ProviderContext` at boot and registers fully constructed
services. The context gives access to configuration and services already
registered by earlier providers.

```go
type MyProvider struct{}

func (p *MyProvider) Provide(a *app.ProviderContext) error {
    return a.Register(NewThing(a.Config()))
}
```

```go
// bootstrap/providers.go
func LoadProviders() []app.Provider {
    return []app.Provider{
        &logger.Provider{},
        &ormconnector.Provider{},
        &session.Provider{},
        &fs.Provider{},
    }
}
```

**Call `Boot()` before serving requests. Startup runs once. If startup fails,
providers that have started are shut down in reverse order, including the
provider that returned the error. Call `Shutdown(ctx)` to stop the application
explicitly; `Run()` drains active HTTP requests before shutdown.

Providers declare their dependencies, so the order they are listed in is a
hint.** A provider implementing `Needs() []app.Key` starts after every
provider whose `Provides() []app.Key` lists one of its keys — `app.KeyOf[T]()`
names the service registered under `T` — whatever the list says; among
providers that need nothing of each other the listed order is kept, so a list
that already works starts unchanged. The connectors provide `db.Connection`,
and the session store, queue, observe, OAuth2, search and the MCP server need
it (optionally: `Key.Optional()` orders without requiring). A cycle is a
configuration problem `config:check` reports; a required need nothing
registered stops the boot before that provider starts, naming what would
provide it. A provider of your own that resolves another's service without
declaring it still depends on where it is listed. `LEMMEGO_BOOT_TRACE=1`
prints each provider's configuration and `Provide` time in the order they
started.

Implement more interfaces to contribute more:

| Interface | Contributes |
|---|---|
| `Provider` | `Provide(*ProviderContext) error` — the one everything implements |
| `RouteProvider` | `AddRoutes() RouteCallback` |
| `MiddlewareProvider` | `AddMiddlewares() []Handler` |
| `CommandProvider` | `AddCommands() []Command` |
| `PublishableProvider` | `AddPublishables() []*Publishable` — files copied into the project, such as a migration |
| `ShutdownProvider` | `Shutdown(ctx) error` |
| `ErrMapProvider` | `AddErrMap() ErrMap` — how an error becomes a response |

A module ships its migration as a publishable rather than creating tables at
boot, so the schema is yours to read, edit, roll back and find in
`schema_migrations`.

## Middleware

```go
func AdminOnly(c app.Context) error {
    user, ok := auth.UserAs[*models.User](c)
    if !ok || !user.IsStaff {
        return c.Forbidden(errors.New("staff only"))
    }
    return c.Next()
}
```

Middleware is an ordinary `app.Handler`. Call `c.Next()` to continue, or
return a response to stop the request there.

`UseBefore` and `UseAfter` on the router or a group apply it to a set of
routes; passing it to the route itself applies it to one.

**`UseBefore` prepends**, so middleware registered that way runs ahead of the
middleware listed on an individual route. If a shell or layout middleware
reads the current user, it will see a signed-out request on a signed-in one
unless the authentication middleware ran first — resolve the user lazily in
that case.

## The packages

| Package | What it holds |
|---|---|
| `app` | the application, the router, `Context`, the container, health checks, events |
| `config` | reading the environment: `config.Env`, which collects every problem rather than panicking, and `Problems` |
| `req` | binding and validating input — JSON, URL-encoded, multipart |
| `res` | rendering templates |
| `db` | connection management, plus the `Unique` and `Exists` validation rules |
| `session` | sessions over scs, with `memory`, `file`, `redis` and `database` drivers — `database` is `session/sqlstore` on SQLite, MySQL, MariaDB and PostgreSQL, with nothing to import — and the flash `c.Flash` writes |
| `middleware` | request logging, recovery, CSRF, CORS, method override |
| `encryption` | symmetric encryption over your `APP_KEY` |
| `logger` | the provider that owns `slog.SetDefault`, over [`lemmego/log`](https://lemmego.org/log) |
| `fs`, `providers/fs` | storage disks over [`lemmego/fsys`](https://lemmego.org/fsys), built on first use: context on every call, `URL` and `TemporaryURL`, `c.Store`, `fs/storagetest` |
| `event` | typed in-process events: `event.Listen`, `event.Dispatch` (errors joined), `event.ListenQueued`; `event/eventtest` fakes them |
| `utils` | small helpers, including `Bcrypt` (cost from `BCRYPT_ROUNDS`, default 10; apptest sets 4) |

### Two notes on `config`

**An empty value is unset.** A stray `FOO=` line in a production `.env` gives
`FOO`'s default, so a non-empty default can only be turned off in code. Any
other value is literal: `null` is the string `null`.

**A value that cannot be parsed stops the boot**, with every other problem in
the same report. Nothing falls back to a default with a warning; run
`config:check` before you deploy.

### One note on events

`app.Dispatch`/`app.On` is **untyped and synchronous on the calling
goroutine**, and a listener's error is logged rather than returned. It is
right for observability — a counter, a log line — and wrong for slow work.
Enqueue a job instead.

## Health checks

```go
a.HealthChecker().RegisterCheck("database", app.HealthCheck{
    Name:      "database",
    CheckFunc: checkDB,
    Critical:  true,
})
```

`app/health.go` supplies the checker and
`HealthCheckHandler`, `LivenessHandler` and `ReadinessHandler` — but it
registers **no routes**. Your application mounts them, which a scaffolded
project does at `/health`, `/livez` and `/readyz`.

`RegisterDefaultChecks` covers the filesystem and the session store only, so a
database check is yours to add. Register a check as critical only when your
site is useless without it: a readiness probe that fails on something
non-essential pulls every instance out of rotation for a site that still
serves pages.

## Testing

```bash
go test ./...
GOWORK=off go test ./...   # as a published module
```

For testing an application built on this, use
[`lemmego/apptest`](https://lemmego.org/apptest), which boots the real
application — `apptest.WithBundle(bootstrap.App())`, the `app.Bundle` main
runs with `app.Run` — against a scratch database, with database assertions,
`ActingAs(user)`, and [`lemmego/factory`](https://lemmego.org/factory)
factories drawing from a seeded [`lemmego/fake`](https://lemmego.org/fake)
Faker, the application's [`lemmego/clock`](https://lemmego.org/clock) to
freeze and move — the scheduler reads it too, so `scheduletest.RunDue` runs
what a travelled clock makes due — and fakes for the queue, mail and
notifications (`queuetest`, `mailtest`, `notifytest`).

## Contributing

Pull requests are welcome. For major changes, please open an issue first to
discuss what you would like to change, and please update tests as
appropriate.

## License

[MIT](https://choosealicense.com/licenses/mit/)
