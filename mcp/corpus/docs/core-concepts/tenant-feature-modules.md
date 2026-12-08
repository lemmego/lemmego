---
title: Tenant Feature Modules
type: docs
prev: docs/core-concepts/plugins
next: docs/core-concepts/dependency-injection
weight: 25
sidebar:
  open: true
---

Lemmego has two related extension contracts. An `app.Provider` contributes
application services and integrations at build time. A feature module also
implements `modules/host.Plugin`; it declares a tenant-visible feature that can
be enabled or disabled, such as scheduling, patrols, or reporting.

Create the feature-module starter from a Lemmego project:

```sh
lemmego plugin new patrols \
  --kind feature-module \
  --developer "Example Developer" \
  --email dev@example.com \
  --module github.com/example/patrols \
  --min-framework v0.2.7
```

The generated provider implements `Provide` and `Module`. The module declares
its stable feature name and user-facing title; it may also declare dependencies,
navigation, and default terms. Its Go module remains independently versioned
and can be left out of an on-premise build that does not include the feature.

When a module plugin is linked, `lemmego plugin sync` generates
`plugins.LinkedModuleRegistry()`. Call it during startup to collect feature
modules and validate their dependency graph:

```go
registry, err := plugins.LinkedModuleRegistry()
if err != nil {
    return fmt.Errorf("registering feature modules: %w", err)
}
```

The returned registry describes what the binary contains. Tenant enablement is
a separate decision: combine that registry with the tenant's stored module set
using `modules.Union`, then place the result on the request context with
`host.WithSet`. Route handlers can use `host.RequireModule("patrols")` to keep
routes unavailable when a tenant does not have that module enabled.

```go
enabled := modules.Union(registry, tenantEnabledModuleNames)
requestContext := host.WithSet(ctx, enabled)
```

Provider-only plugins, such as an external payment or shipping integration,
stay in `plugins.LinkedProviders()` and do not become tenant-toggleable modules.
The module registry is optional; an application that has no tenant-level
feature selection does not need to use it.

See the [plugin authoring guide](/docs/core-concepts/plugins/) for versioning,
local links, Marketplace publication, capability declarations, and release
review.
