---
title: Provider & Plugin System
type: docs
prev: docs/core-concepts/service-container
next: docs/core-concepts/plugins
weight: 23
sidebar:
  open: true
---

Adding a feature to your application usually means several small things at
once: open a connection, put something in the container, maybe add a route and
a CLI command. A **provider** is where all of that for one feature lives.

It is a struct with a `Provide` method. At startup the framework hands it your
application, and it registers whatever it contributes:

```go
func LoadProviders() []app.Provider {
    return []app.Provider{
        &ormconnector.Provider{},
        &session.Provider{},
        &mail.Provider{...},
    }
}
```

That list in `bootstrap/providers.go` is, in effect, what your application is
made of. Adding a module from these docs means adding a line to it; removing
the line removes the feature, with nothing left behind in framework code.

Your own code can be a provider too, and that is the usual way to set up
something at startup that your handlers need later.

## The provider interface

Every provider implements this interface:

```go
type Provider interface {
    Provide(*ProviderContext) error
}
```

The `Provide` method receives a provider context for configuration, service registration, and middleware setup:

```go
type MyProvider struct{}

func (p *MyProvider) Provide(a *app.ProviderContext) error {
    settings := app.Get[*configs.Settings](a) // your application's settings
    svc := NewMyService(a.Config().URL, settings.WeatherKey)
    return a.Register(svc)
}
```

`a.Config()` is the framework's typed `app.Config`; your settings and every
module's configuration are in the container.

## Specialized Provider Interfaces

Providers can optionally implement more specific interfaces:

### ConfigLoader

Resolves the provider's own configuration in the configure phase, before any
provider's `Provide` runs:

```go
func (p *MyProvider) LoadConfig(c *app.ConfigContext) {
    app.ResolveConfig(c, "weather", ConfigFromEnv, p.Configure)
}
```

`Provide` then reads it with `app.RequireConfig[Config](a, "weather")`. See
[Configuration for module authors](/docs/configuration#configuration-for-module-authors).

### Wrapper

A provider that wraps another — holding a module's provider and calling its
`Provide` itself — returns it from `Unwrap`, so the configure phase resolves
the wrapped module's configuration:

```go
func (p *tenantProvider) Unwrap() app.Provider { return p.inner }
```

Without `Unwrap`, or a `LoadConfig` that forwards to the wrapped provider, the
module's configuration is never resolved and its `Provide` fails with
`app.ErrConfigNotResolved`.

`Unwrap` also carries the wrapped provider's `Needs` and `Provides` (see
[below](#declaring-what-a-provider-needs)), so your wrapper starts where the
module's provider would. A struct that embeds the module's provider gets both
without `Unwrap`, because Go promotes the methods.

### RouteProvider

Registers routes during bootstrapping:

```go
type MyProvider struct{}

func (p *MyProvider) AddRoutes() app.RouteCallback {
    return func(a app.App) {
        r := a.Router()
        r.Get("/my-route", myHandler)
    }
}
```

### CommandProvider

Adds CLI commands:

```go
func (p *MyProvider) AddCommands() []app.Command {
    return []app.Command{
        func(a app.App) *cobra.Command {
            return &cobra.Command{
                Use:   "my:command",
                Short: "Does something",
                Run: func(cmd *cobra.Command, args []string) {
                    // implementation
                },
            }
        },
    }
}
```

### MiddlewareProvider

Registers app-level middleware:

```go
func (p *MyProvider) AddMiddlewares() []app.Handler {
    return []app.Handler{
        myCustomMiddleware,
    }
}
```

### ErrMapProvider

Registers error-to-handler mappings, which answer their errors in place of
the [built-in error answers](/docs/http/error-handling#the-built-in-answers):

```go
func (p *MyProvider) AddErrMap() app.ErrMap {
    return app.ErrMap{
        app.ErrNotFound: notFoundHandler,
    }
}
```

### PublishableProvider

Registers assets for publishing:

```go
func (p *MyProvider) AddPublishables() []*app.Publishable {
    return []*app.Publishable{...}
}
```

### ShutdownProvider

Executes cleanup on application shutdown:

```go
func (p *MyProvider) Shutdown(ctx context.Context) error {
    return myDBConnection.Close()
}
```

## Registration

Providers are registered in `bootstrap/providers.go`:

```go
func LoadProviders() []app.Provider {
    return []app.Provider{
        &fs.Provider{},
        &session.Provider{},
        &ormconnector.Provider{},
        &inertia.Provider{},
        &auth.Provider{Users: ormauth.Users[models.User]()},
        &MyProvider{},
    }
}
```

You rarely need to think about the order of the framework's own providers.
Each declares what it needs from the others, so in the list above the
database connector is pulled forward to start just before the session
provider, which needs it.
The next section shows how to do the same for a provider of your own.

A provider that needs an environment variable to be *constructed* is built in
the configure phase with `app.Lazy`, and one that only belongs in some
environments is kept with `app.When` — see
[Providers that need the environment](/docs/configuration#providers-that-need-the-environment).

## Declaring what a provider needs

Providers start one at a time, and a provider can only use what the ones
that started before it registered. When yours reads another provider's
service in `Provide` — the database connection, say — tell the framework, and
it starts yours after that provider wherever the two are listed.

A provider declares what it needs with a `Needs` method. Each entry is a
**key**: `app.KeyOf[T]()` names the service registered under exactly the type
`T`, the same `T` you pass to `app.Get[T]`:

```go
import (
    "lemmego.org/app"
    "lemmego.org/db"
)

type NotificationsProvider struct{}

// The in-app channel writes to the database connection.
func (p *NotificationsProvider) Needs() []app.Key {
    return []app.Key{app.KeyOf[db.Connection]()}
}

func (p *NotificationsProvider) Provide(a *app.ProviderContext) error {
    conn := app.Get[db.Connection](a) // registered: the connector started first
    // ...
    return nil
}
```

That is the whole change. `NotificationsProvider` can now go anywhere in
`LoadProviders`, and if no database connector is listed the boot stops before
its `Provide` runs and says which provider to add.

### Saying what a provider registers

A need orders your provider after every provider that **declares** it
provides the key. The database connectors, the session provider, inertia, the
logger, mail, cache, auth and `providers/fs` already declare theirs. If a
provider of your own registers something others need, declare it with
`Provides`:

```go
func (p *WeatherProvider) Provides() []app.Key {
    return []app.Key{app.KeyOf[*weather.Client]()}
}

func (p *WeatherProvider) Provide(a *app.ProviderContext) error {
    return a.Register(weather.NewClient(/* ... */))
}
```

The two methods are separate interfaces, `app.Needer` and `app.Supplier`, so a
provider implements whichever applies, or neither.

### Needs a provider can do without

Mark a key `Optional()` when your provider works without the service but
should start after it when it is there:

```go
func (p *Provider) Needs() []app.Key {
    return []app.Key{
        app.KeyOf[db.Connection]().Optional(),     // only one driver stores on it
        app.KeyOf[*session.Session]().Optional(),
    }
}
```

The session provider needs the connection this way, because only
`SESSION_DRIVER=database` stores on it. An optional key that nothing provides
is not an error.

### If you write a module

A package that defines a service other providers need can say what provides
it, so the error a missing one causes names the fix. Call `app.ProvidedBy`
once, from `init`:

```go
func init() {
    app.ProvidedBy[*weather.Client]("&weather.Provider{} (example.com/weather)")
}
```

### How the order is decided

In the configure phase, after `app.Lazy` and `app.When` providers are built
and before any provider's configuration is read, the framework walks the list
in order. When a provider needs something that a provider listed **below** it
provides, that supplier is **pulled forward** to start just before it — and
whatever the supplier needs is pulled forward first, in list order. Nothing
else moves. So:

- A list that already satisfies every need starts exactly as written.
- Providers that declare nothing keep their order relative to each other.
  With `[session, inertia, ormconnector]`, the connector is pulled up and the
  providers start `ormconnector, session, inertia`: inertia stays after the
  session provider.
- A supplier pulled forward brings its own needs with it:
  `[queue, logger, ormconnector, session]` starts
  `ormconnector, queue, logger, session`.
- Each provider's `LoadConfig` runs in the sorted order too, so
  `app.ConfigOf` sees a needed provider's configuration whichever was listed
  first.
- A supplier that is pulled forward installs its middleware, routes and
  commands at its new position, ahead of the providers listed between it
  and the provider that needs it.

The sort costs a few microseconds, once per boot.

That last point matters when the supplier installs middleware. Middleware
runs in the order providers start, so a need — even an optional one — on a
provider listed below can pull it, and its middleware, ahead of every
provider listed between the two. Declare only what your `Provide` really
depends on. That is the rule the framework's providers follow, and why a list
that already satisfies every declared need is left exactly as written.
`LEMMEGO_BOOT_TRACE=1` shows `(listed N)` beside any provider that moved.

A provider that resolves another's service in `Provide` **without declaring
`Needs`** still depends on where it is listed: nothing tells the framework to
pull its supplier forward. Declare the need, and `LEMMEGO_BOOT_TRACE=1`
(below) shows you the order they really started in.

### When a need is missing

A required need that nothing has registered by the time the provider is about
to start stops the boot before its `Provide` runs, with an
`app.MissingNeedError`:

```text
provider 4 (*plugins.NotificationsProvider) needs db.Connection, and nothing
registered one before it started. No listed provider declares that it provides
one; add a database connector — &ormconnector.Provider{} (lemmego.org/connectors/orm),
&gormconnector.Provider{} (lemmego.org/connectors/gorm) or &bunconnector.Provider{}
(lemmego.org/connectors/bun) — to the providers — the order they are listed in
does not matter. A provider of your own that registers it should declare so
with Provides() []app.Key
```

The check runs when the provider is about to start, not when the list is
sorted, so a provider of your own that registers the service without
declaring it still satisfies the need — as long as it is listed earlier.

### When needs form a cycle

If two providers each need something the other provides, neither can start
first. That is a configuration problem, reported with every other one by the
boot and by `go run ./cmd/app config:check`, naming each provider in the cycle
and what it needs from the next:

```text
providers: the providers' declared needs form a cycle, so none of them can
start first: provider 2 (*billing.Provider) needs *ledger.Store, which
provider 3 (*ledger.Provider) provides; provider 3 (*ledger.Provider) needs
*billing.Client, which provider 2 (*billing.Provider) provides. Remove one of
these needs, or mark it Optional if that provider can start without it
```

The numbers are each provider's position in the list as you wrote it.

### Seeing the order: the boot trace

Set `LEMMEGO_BOOT_TRACE=1` and the application prints, to stderr once the
providers have started, the order they started in and how long each took:

```shell
LEMMEGO_BOOT_TRACE=1 go run ./cmd/app
```

```text
lemmego boot trace (LEMMEGO_BOOT_TRACE)
  #  provider                           config  provide
     environment, app config, settings  7µs
     provider order (2 moved)           0µs
  1  *ormconnector.Provider (listed 2)  40µs    9.8ms
  2  *queue.Provider (listed 1)         12µs    1.1ms
total 11.0ms: configure 59µs, provide 10.9ms, 2 providers
```

The two rows under the header are the configure phase: reading the environment, the
framework's configuration and your settings, then sorting the providers.
Each provider follows in start order with its `LoadConfig` time (`-` when it
has none) and its `Provide` time, and `(listed N)` when the sort moved it. A
boot that fails prints the trace too, with the provider that failed marked
`failed` and the ones after it `not started` — a quick way to see where a slow
or broken boot stops.

`1`, `true`, `yes` or `on` turns it on; unset, empty, `0`, `false`, `no` and
`off` leave it off. Off, the boot reads no clock for it at all, so there is no
cost to leaving it unset in production. In code the name is
`app.BootTraceEnv`.

### What the framework's providers declare

| Provider | Needs | Provides |
|---|---|---|
| `ormconnector`, `gormconnector`, `bunconnector` | — | `db.Connection`, and `*orm.DB`, `*gorm.DB` or `*bun.DB` |
| `session.Provider` | `db.Connection` (optional) | `*session.Session` |
| `queue.Provider`, observe, search, OAuth2 | `db.Connection` (optional) | — |
| MCP server | `db.Connection`, `*session.Session` (both optional) | — |
| `auth.Provider` | `*session.Session`, `db.Connection` (both optional) | `*auth.Auth` |
| tenancy | `*orm.DB` (optional) | — |
| broadcast | `*auth.Auth` (optional) | — |
| media | `*fs.FileSystem` (optional) | — |
| `fs.Provider` | — | `*fs.FileSystem` |
| `i18ninertia.Provider` | `*inertia.Inertia` | — |
| `inertia.Provider`, logger, mail, cache | — | what each registers |

Providers not in this table — AI, pay, RBAC and audit among them — declare
nothing, so list them after the providers whose services they use.

## Native app contributions

An optional feature that ships a native mobile workflow can keep its screens
with its Go module. Add a `lemmego.mobile.json` at the module root, name the
mobile entry and routes, and list the permissions and native configuration it
needs. `lemmego mobile sync` discovers these manifests from the packages in
`go list -deps -json ./cmd/app` and writes `.lemmego/mobile.generated.json`.

This is a build-time contribution contract, not a runtime dependency on the
CLI. A module absent from the server's Go build is absent from the generated
mobile manifest as well. The host app can then bundle its SaaS module set or
the selected on-premise modules without maintaining a second catalog. The
host app still owns authentication, bootstrap, persistence, and shared
navigation; the module owns its workflow screen implementation.

## Built-in Providers

| Provider | Package | Purpose |
|----------|---------|---------|
| `fs.Provider` | `lemmego.org/providers/fs` | File system abstraction |
| `session.Provider` | `lemmego.org/providers/session` | Session management |
| `inertia.Provider` | `lemmego.org/inertia` | Inertia.js integration |
| `ormconnector.Provider` | `lemmego.org/connectors/orm` | Built-in ORM database connection |
| `gormconnector.Provider` | `lemmego.org/connectors/gorm` | GORM database connection |
| `bunconnector.Provider` | `lemmego.org/connectors/bun` | Bun ORM database connection |
| `auth.Provider` | `lemmego.org/auth` | Authentication |

## Next steps

- [Dependency injection](/docs/core-concepts/dependency-injection) — binding
  what your provider registers.
- [The connection seam](/docs/database/connection-seam/) — how a database
  provider reaches the rest of the framework.
- [Event system](/docs/core-concepts/event-system) — the lifecycle events a
  provider can listen for.
