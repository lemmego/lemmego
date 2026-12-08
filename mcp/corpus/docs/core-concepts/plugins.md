---
title: Building Lemmego Plugins
type: docs
prev: docs/core-concepts/provider-plugin-system
next: docs/core-concepts/tenant-feature-modules
weight: 24
sidebar:
  open: true
---

Lemmego plugins are Go modules that contribute services to an application at
build time. They are compiled into the application binary; they are not loaded
as shared libraries at runtime.

## Create a plugin

From an existing Lemmego application, run:

```sh
lemmego plugin new inventory-sync \
  --developer "Example Developer" \
  --email dev@example.com \
  --module github.com/example/inventory-sync \
  --min-framework v0.2.8 \
  --kind integration \
  --capability crm.customer-sync \
  --requires database:sql:postgres \
  --requires-any persistence:orm,persistence:gorm \
  --optional-requires queue:redis
```

The command creates `plugins/inventory-sync` as an independent Go module with
a `lemmego.plugin.json` manifest and a provider starter. The manifest contains
the plugin identity, kind, developer details, Go module path, and minimum
framework version. The default kind is `integration`, which creates an
`app.Provider`. Use `--kind feature-module` to scaffold a provider that also
implements `modules/host.Plugin` and declares tenant feature metadata. The
manifest ID is stable; the Marketplace listing slug is a separate
public URL and can change without changing plugin identity. `after` can list
plugin IDs whose providers must run first. Go module
tags, rather than a second manifest version field, identify published releases.
The manifest schema and its validation live in the public `lemmego.org/plugin`
package, giving the CLI and marketplace a shared contract to validate against.
When `--name` is omitted, the command asks for a display name and offers a
slug-derived default. Developer details and the module path can be supplied as
flags or entered interactively.

When the capability and provider-order flags are omitted, the command asks for
the capabilities the plugin provides, the host capabilities it requires or
optionally uses, and plugin IDs that must load first. A plugin's Go package
dependencies belong in its `go.mod`; Go installs them when the host adds the
plugin. Host capabilities describe selected integrations such as the chosen
ORM adapter, which Go imports alone cannot reliably determine.

The `--capability`, `--requires`, `--requires-any`, `--optional-requires`, and
`--after` flags can each be repeated. Plugins can declare `capabilities` they
provide, `requires` they need together, and `requiresAny` groups where at least
one capability from each group must be available. For example, a plugin can
support either the ORM or GORM adapter without requiring both. Each
`--requires-any` flag takes one comma-separated group; repeat the flag for
additional groups. `optionalRequires` lists capabilities that enable extra
behavior. New Lemmego projects record their selected adapters and modules in
`.lemmego/project.json`. Capability names include `database:sql:postgres`,
`persistence:orm`, `auth`, and `module:search`. `plugin sync` warns and omits a
provider when a required capability is unavailable or an alternative group
has no match, or when the application's pinned Lemmego version is below the
plugin's declared minimum; it warns but keeps the provider when only an optional
capability is missing. A project created before this metadata existed keeps its
plugins enabled and gets a warning when their requirements cannot be checked.
Alternative groups use manifest schema 2 and require Lemmego v0.2.8 or newer;
the CLI keeps older manifests at schema 1 when they do not declare alternatives.

These are app capabilities rather than a second list of Go imports. A plugin's
own `go.mod` declares the packages it needs to compile. Capabilities describe
which choices the host application must have selected—for example,
`persistence:gorm`, `persistence:bun`, or `persistence:orm` when a plugin is
tied to one persistence adapter. The framework does not infer those runtime
requirements from the plugin's imports.

For example, a plugin that requires PostgreSQL and the search module could
declare:

```json
{
  "capabilities": ["crm.customer-sync"],
  "requires": ["database:sql:postgres", "module:search"],
  "requiresAny": [["persistence:orm", "persistence:gorm"]],
  "optionalRequires": ["queue:redis"]
}
```

## Add a versioned plugin

Add a released plugin by its Go module path and version:

```sh
lemmego plugin add github.com/example/inventory-sync@v1.2.0
```

The CLI checks the module's manifest and framework minimum, adds the module to
`go.mod`, and writes its ID and module path to `.lemmego/plugins.json`. Commit
that file with `go.mod` and `go.sum`. Remove a plugin with:

```sh
lemmego plugin remove inventory-sync
```

By default, `plugin add` uses your configured Go module proxy and VCS settings,
so private plugins work when you configure `GOPRIVATE` and your usual VCS
credentials. Go's checksum verification remains enabled.

To require Marketplace approval and verify the published artifact hashes, opt
in explicitly:

```sh
lemmego plugin add github.com/example/inventory-sync@v1.2.0 --source marketplace
```

Use `--marketplace` with this source to select a local or self-hosted Marketplace
endpoint. Publishing a plugin to the Marketplace remains optional.

## Link a local module

For a plugin checked out elsewhere, run:

```sh
lemmego plugin link ../inventory-sync
```

This adds the module to the application's Go workspace, records the local
override in ignored `.lemmego/plugins.local.json`, and generates provider
wiring under `internal/plugins`. Scaffolds include a
`plugins.LinkedProviders()` hook in `LoadProviders`; linked providers run
after the framework's built-in providers. The path and Go workspace are local
to your machine, and the CLI ignores both in Git. Remove the override with:

```sh
lemmego plugin unlink inventory-sync
```

After editing a plugin manifest or changing the set of installed plugins,
regenerate the provider list with:

```sh
lemmego plugin sync
```

## Validate a manifest

```sh
lemmego plugin validate plugins/inventory-sync
```

The manifest is technical metadata, not a security boundary. A compiled plugin
runs with the permissions of the application process. Review source code and
dependencies before linking or deploying a plugin.

Create a deterministic source archive from a clean Git working tree with:

```sh
lemmego plugin package plugins/inventory-sync
```

The archive contains tracked files only and rejects common secret-file names.

## Publish a release

The Lemmego Marketplace is a separate Lemmego application deployed at
[`marketplace.lemmego.org`](https://marketplace.lemmego.org); it is not bundled
into the framework or application binary. It owns developer accounts, plugin
listings, release intake, validation, review, and the approved Go module proxy.

Create a developer account and plugin listing at
[`marketplace.lemmego.org`](https://marketplace.lemmego.org). The developer
workspace manages the public developer profile and listing details, including
the plugin slug, category, name, description, repository, website, documentation,
privacy policy, and terms of service. Set up authenticator-based two-factor
authentication before submitting a release. Upload a PNG or JPEG logo from the
listing editor; Marketplace re-encodes it and removes image metadata before
serving it publicly.

Commit the plugin source and create a Git tag for the release version. Push the
tag to the plugin's Go module host, then submit the release:

```sh
lemmego plugin publish plugins/inventory-sync \
  --version v1.2.0 \
  --client-id "$LEMMEGO_PLUGIN_PUBLISH_CLIENT_ID"
```

The CLI checks that the tagged commit is the current plugin source, packages
tracked files from a clean working tree, and uses OAuth device authorization
plus an authenticator or recovery code to submit the archive. Marketplace workers
validate the manifest and build the plugin and a generated host application in
a Docker sandbox. If the plugin declares a frontend contribution, the sandbox
also builds its declared pages, entries, and styles with a minimal Vite host.
Passing releases enter the staff review queue. Approval makes the listing and
release available in the public catalog and module proxy; a rejected release
includes a review reason.

## Contributions and compatibility

A provider may implement Lemmego's optional contribution interfaces for routes,
commands, middleware, and shutdown. Feature modules may additionally contribute
permissions, migrations, navigation, and tenant enablement. Frontend and mobile
assets use their respective package manifests; see [Vite frontend
contributions](/docs/frontend/vite/), [Provider and plugin
system](/docs/core-concepts/provider-plugin-system/), and [Mobile module
contributions](/docs/frontend/mobile-contributions/).

For web contributions, `lemmego.frontend.json` can declare npm packages in
`peerDependencies`. The host application installs those packages in its own
`package.json`; `lemmego frontend sync` warns when a declared peer is missing
but does not modify package-manager files. Declare every package the frontend
source imports other than the framework runtime: those are the only packages
the host resolves on the module's behalf.

A feature module implements `modules/host.Plugin` in addition to
`app.Provider`. The generated `plugins.LinkedModuleRegistry()` helper collects
those linked plugins and validates their module dependency graph at startup.
Provider-only integrations remain available through `plugins.LinkedProviders()`
without becoming tenant-toggleable features.

Call the registry helper during application boot when the application uses the
tenant module system:

```go
registry, err := plugins.LinkedModuleRegistry()
if err != nil {
    return fmt.Errorf("registering feature modules: %w", err)
}
```

The returned registry can then be used with `modules.Union` and
`host.RequireModule`, as described in [Tenant feature modules](/docs/core-concepts/tenant-feature-modules/).

Go imports determine build dependencies. A plugin that claims support for
multiple database or ORM adapters should validate each supported combination
in its own build and integration checks. The manifest's required capabilities
let the host skip a provider with a warning when the selected app configuration
does not satisfy its declared runtime needs; optional capability gaps warn but
leave the provider enabled.
