---
title: Architecture
type: docs
prev: docs/prompting
next: docs/appendix/
weight: 180
sidebar:
  open: true
---

This page is a map of how a request moves through a Lemmego application and
which layer owns which decision. It is reference material: if you are building
something, the pages it links to are where the instructions are.

## Request path

```
HTTP Request
    |
    v
+------------------+
| HTTP Middleware  |  Recovery, Logging, Method Override (net/http level)
+------------------+
    |
    v
+------------------+
| Router           |  Chi-based routing, URL matching
+------------------+
    |
    v
+------------------+
| App Middleware   |  CSRF, Auth, custom app middleware (Handler level)
+------------------+
    |
    v
+------------------+
| Route Handler    |  Business logic, renders response
+------------------+
    |
    v
+------------------+
| Service Layer    |  Business logic services
+------------------+
    |
    v
+------------------+
| Repository/GPA   |  Data access (type-safe generic repositories)
+------------------+
    |
    v
+------------------+
| Database/Storage |  PostgreSQL, MySQL, SQLite, Redis, S3, etc.
+------------------+
```

## Patterns you will meet

### One description of the application (Bootstrap)

The application is described once, as an `app.Bundle` that
`bootstrap/app.go` returns, and `cmd/app/main.go` runs it:

```go
app.Run(bootstrap.App()) // settings, providers, routes, middleware, commands
```

Tests boot the same bundle, so what they test is what ships. A chain of
`With*` methods on `app.Configure(...)` builds the same application one piece
at a time.

### Provider/Plugin Pattern

Services are registered via `Provider` implementations. Each provider receives a `ProviderContext` during boot. It provides application configuration and typed service access, plus methods to register the services the provider creates:

```go
type Provider interface {
    Provide(*ProviderContext) error
}
```

A provider can declare the services it needs from others (`Needs`) and the
ones it registers (`Provides`), and the framework starts each after what it
needs, wherever it is listed.

This enables:
- Loose coupling between components
- Pluggable backend support (GPA providers)
- Framework extensibility without modifying core code

### Middleware Pipeline

Two middleware layers serve different purposes:
- **HTTP Middleware** wraps the entire router (recovery, logging)
- **App Middleware** operates at the handler level (CSRF, auth)

### Service Container

Simple type-based service registry with generic retrieval:

```go
return boot.Register(myService) // during Provide
// Consumer: svc, ok := a.Services().Lookup[*MyService]()
```

### Repository Pattern

Data access is abstracted through generic repositories:

```go
type Repository[T any] interface {
    Create(ctx, entity *T) error
    FindByID(ctx, id) (*T, error)
    // ...
}
```

### Convention over Configuration

The framework follows sensible defaults:
- Route files in `internal/routes/`
- Templates in `templates/` with `.page.gohtml` / `.layout.gohtml` / `.partial.gohtml` naming
- Each module reads its own configuration from the environment, and your
  application's own settings live in `internal/configs/configs.go`
- Auto-detection of frontend tooling (Templ, Vite, etc.)

### Errors answered in one place

A handler returns an error, and the framework answers it: an error with a
status gets a redirect back for an Inertia page, `templates/<status>.page.gohtml`
for a browser when there is one, and JSON for anything else; any other error
is a 500. An
`ErrMap` answers particular errors your own way:

```go
type ErrMap = map[error]Handler
```

See [Error handling](/docs/http/error-handling).

## Data Flow

### Request Lifecycle

1. Client sends HTTP request
2. HTTP middleware processes (recovery, logging)
3. Router matches the URL to a route
4. Route-level middleware runs (CSRF, auth)
5. Input decoding middleware parses the request body
6. Handler executes business logic
7. Handler renders response (JSON, HTML, redirect, etc.)
8. Response middleware runs (logging, headers)

### Dependency Flow

```
Config → Providers → Services → Repositories → GPA Providers → Database
                ↓
           Routes + Middleware
                ↓
          HTTP Server
```

## Next steps

- [Core concepts](/docs/core-concepts/) — the bootstrap, container and provider
  system up close.
- [The HTTP layer](/docs/http/) — the request path in detail.
- [GPA overview](/docs/database/) — the persistence abstraction underneath.
