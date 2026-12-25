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

It is worth knowing when you add something of your own. A provider that
needs a database connection has to start after the one that opens it; the
framework's providers declare that and are started in the right order
wherever you list them, and yours can declare it too.

## The bootstrapping pipeline

It starts in `cmd/app/main.go`, which runs the one description of your
application that `bootstrap/app.go` returns:

```go
// cmd/app/main.go
func main() {
    if _, err := os.Stat("templates"); err == nil {
        if err := res.LoadTemplates("templates"); err != nil {
            log.Fatalf("loading templates: %v", err)
        }
    }
    app.Run(bootstrap.App())
}

// bootstrap/app.go
func App() app.Bundle {
    return app.Bundle{
        Options:         []app.OptFunc{app.WithSettings(configs.New)},
        Providers:       LoadProviders(),
        Routes:          LoadRoutes(),
        Middlewares:     LoadMiddlewares(),
        HTTPMiddlewares: LoadHTTPMiddlewares(),
        Commands:        LoadCommands(),
        Listeners:       listeners.Register,
    }
}
```

An `app.Bundle` is your settings, providers, routes, middleware, commands and
event listeners in one value. Your tests boot the same value with
`apptest.WithBundle(bootstrap.App())`, so the application under test is the
one that ships — see [Testing](/docs/testing/).

`main` imports `lemmego.org/res` to load your templates, and that import also
gives every error status its built-in answer — `templates/404.page.gohtml`
for a browser, JSON for an API client — so there is no error map to write. If
you want one error answered your own way, add an `ErrMap` field to the bundle;
see [Error handling](/docs/http/error-handling).

`app.Configure` with `With…` calls builds the same application one piece at a
time, if you prefer it:

```go
app.Configure(app.WithSettings(configs.New)).
    WithProviders(bootstrap.LoadProviders()).
    WithRoutes(bootstrap.LoadRoutes()).
    WithMiddlewares(bootstrap.LoadMiddlewares()).
    WithHTTPMiddlewares(bootstrap.LoadHTTPMiddlewares()).
    WithCommands(bootstrap.LoadCommands()).
    Run()
```

`app.WithSettings` registers your application's own settings. The other
configuration options — `app.WithEnv`, `app.WithAppConfig` and
`app.WithOverride` — are described in [Configuration](/docs/configuration).

## Boot Order

When `Run()` is called, the framework initializes in this order:

1. **Configuration** — the *configure phase*: the framework's `app.Config`
   from `APP_*`, your `configs.Settings`, then the providers (`app.Lazy` and
   `app.When` providers are built here), sorted so each starts after what it
   [declares it needs](/docs/core-concepts/provider-plugin-system#declaring-what-a-provider-needs),
   then each provider's configuration in that order. Nothing is opened or
   dialled, and if any variable is missing or unreadable — or the providers'
   needs form a cycle — the application stops with the whole list before
   step 2. `config:check` runs this step alone.
2. **Commands** — CLI commands are registered
3. **Events** — Middleware, routes, commands, and services events fire
4. **HTTP Middleware** — Global `net/http` middleware wraps the router
5. **Providers** — Each provider runs its `Provide()` method, in the sorted
   order. A provider whose required need nothing has registered stops the
   boot here, before its `Provide` runs, naming the provider to add.
6. **App Middleware** — Application-level middleware is registered
7. **Routes** — Route callbacks register all endpoints
8. **ErrMap** — Your error map's entries are applied; every other error with
   a status gets the built-in answer
9. **Server Start** — The HTTP server begins listening (or CLI executes)

## Timing the boot

To see the order your providers started in and how long each took, set
`LEMMEGO_BOOT_TRACE=1`:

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

It is printed to stderr once the providers have started, and for a boot that
fails too. Unset, nothing is timed. See
[Seeing the order](/docs/core-concepts/provider-plugin-system#seeing-the-order-the-boot-trace)
for what each column means.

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
