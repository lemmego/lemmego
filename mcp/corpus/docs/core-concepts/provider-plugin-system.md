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

Registers error-to-handler mappings:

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
        &inertia.Provider{},
        &ormconnector.Provider{},
        &auth.Provider{Opts: &auth.Opts{...}},
        &MyProvider{},
    }
}
```

A provider that needs an environment variable to be *constructed* is built in
the configure phase with `app.Lazy`, and one that only belongs in some
environments is kept with `app.When` — see
[Providers that need the environment](/docs/configuration#providers-that-need-the-environment).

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
