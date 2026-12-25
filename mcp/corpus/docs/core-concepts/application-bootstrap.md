---
title: Application Bootstrap
type: docs
prev: docs/core-concepts/
next: docs/core-concepts/service-container
weight: 21
sidebar:
  open: true
---

Before your application can answer a single request, a lot has to be true:
configuration read, a database connected, routes registered, middleware
installed. **Bootstrapping** is that startup sequence, and this page is the
order it happens in.

It is worth knowing because the order has consequences. A provider that needs
a database connection must run after the one that opens it — get that wrong
and it silently finds nothing. Most of the time the generated
`bootstrap/providers.go` already has it right, and you only come here when you
are adding something of your own.

## The bootstrapping pipeline

It starts in `cmd/app/main.go`, where each `With…` call adds one more piece
before `Run` starts listening:

```go
func main() {
    webApp := app.Configure(app.WithSettings(configs.New))

    webApp.
        WithRoutes(bootstrap.LoadRoutes()).
        WithHTTPMiddlewares(bootstrap.LoadHTTPMiddlewares()).
        WithMiddlewares(bootstrap.LoadMiddlewares()).
        WithCommands(bootstrap.LoadCommands()).
        WithProviders(bootstrap.LoadProviders()).
        WithErrMap(bootstrap.LoadErrMap()).
    Run()
}
```

The `app.Configure()` function creates a new `AppEngine` instance using functional options:

```go
app.Configure(
    app.WithSettings(configs.New),
    app.WithRoutes([]RouteCallback{...}),
    app.WithProviders([]Provider{...}),
)
```

`app.WithSettings` registers your application's own settings. The other
configuration options — `app.WithEnv`, `app.WithAppConfig` and
`app.WithOverride` — are described in [Configuration](/docs/configuration).

## Boot Order

When `Run()` is called, the framework initializes in this order:

1. **Configuration** — the *configure phase*: the framework's `app.Config`
   from `APP_*`, your `configs.Settings`, then each provider's configuration
   in list order (`app.Lazy` and `app.When` providers are built here). Nothing
   is opened or dialled, and if any variable is missing or unreadable the
   application stops with the whole list before step 2. `config:check` runs
   this step alone.
2. **Commands** — CLI commands are registered
3. **Events** — Middleware, routes, commands, and services events fire
4. **HTTP Middleware** — Global `net/http` middleware wraps the router
5. **Providers** — All service providers run their `Provide()` methods
6. **App Middleware** — Application-level middleware is registered
7. **Routes** — Route callbacks register all endpoints
8. **ErrMap** — Error-to-handler mappings are applied
9. **Server Start** — The HTTP server begins listening (or CLI executes)

## Run Modes

The application detects whether it's running as a web server or CLI command:

```go
// Returns true if command-line arguments were provided
a.RunningInConsole()

// Check the environment
a.InProduction()
a.Config().Env == "development"
```

If CLI arguments are provided, `Run()` executes the matching command instead of starting the web server.

## Lifecycle Events

The framework dispatches typed events as the server starts and stops — listen
for them with `event.Listen`:

```go
event.Listen(a, func(ctx context.Context, _ app.ServerStartedEvent) error { … })  // the server is listening
event.Listen(a, func(ctx context.Context, _ app.ServerStoppingEvent) error { … }) // a shutdown signal arrived
```

See [Event System](/docs/core-concepts/event-system#lifecycle-events). The
string names of earlier releases (`app.ServerStarted`, `app.RoutesRegistered`
and the rest) still fire and are deprecated.

Listen to these events to hook into the application lifecycle (see [Event System](/docs/core-concepts/event-system/)).

## Next steps

- [Service container](/docs/core-concepts/service-container) — where booted
  services are kept.
- [Provider & plugin system](/docs/core-concepts/provider-plugin-system) — the
  interface every module arrives through.
- [Event system](/docs/core-concepts/event-system) — hooking the lifecycle
  events boot emits.
