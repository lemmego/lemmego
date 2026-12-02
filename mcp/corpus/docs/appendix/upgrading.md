---
title: Upgrade notes
type: docs
prev: docs/appendix/
next: docs/appendix/faq
weight: 162
sidebar:
  open: true
---

Everything on the rest of the site describes the current release. This page is
the exception: it collects the changes that need action when you move an
existing project forward, so you can read it once after an upgrade and ignore
it the rest of the time.

Modules are versioned independently. Only the ones listed here have changes
that affect code you have already written.

## Breaking changes

### `api` v0.17.0 — providers register through `ProviderContext`

`app.Provider.Provide` now receives `*app.ProviderContext`. Custom providers
must change their method signature and register finished services through that
context. Registration returns errors for nil values, duplicate service types,
and registration after startup, so return the error instead of allowing a
panic or silently overwriting another provider's service.

```go
// Before
func (p *Provider) Provide(a app.App) error {
    a.Services().Register[*Cache](newCache())
    return nil
}

// Now
func (p *Provider) Provide(pc *app.ProviderContext) error {
    return pc.Register[*Cache](newCache())
}
```

Register an interface under the interface type that consumers request:

```go
return pc.Register[store.Connection](connection)
```

`App.Services()` and `Context.Services()` now expose a read-only `ServiceView`.
Use `Lookup[T]` for optional dependencies, `Require[T]` when startup should
return a missing-service error, and `MustGet[T]` only when absence is a
programming error. `api/di` and `api/container` were removed; application
services use the single registry owned by `app.App`. The `api/db` SQL
connection contract remains in place.

`Boot()` runs providers once and rolls back entered providers in reverse order
on failure. `Run()` boots automatically and drains HTTP requests before
shutdown; call `Shutdown(ctx)` explicitly when managing the server yourself.
`apptest` now boots the test application and registers shutdown cleanup.

The provider signature changed across the ecosystem. Upgrade these packages
together with `api`:

| Package | Version |
|---|---:|
| `api` | v0.17.0 |
| `apptest` | v0.9.0 |
| `auth` | v0.9.0 |
| `authz` | v0.6.0 |
| `broadcast` | v0.4.0 |
| `bunconnector` | v0.4.0 |
| `cache` | v0.5.0 |
| `cli` | v0.19.1 |
| `gpa` | v0.2.0 |
| `gormconnector` | v0.4.0 |
| `i18n` | v0.3.0 |
| `inertia` | v0.7.0 |
| `mail` | v0.5.0 |
| `mcp` | v0.8.1 |
| `media` | v0.3.0 |
| `modules` | v0.2.0 |
| `notify` | v0.6.0 |
| `oauth2` | v0.5.0 |
| `observe` | v0.12.0 |
| `ormconnector` | v0.8.0 |
| `pay` | v0.4.0 |
| `queue` | v0.7.0 |
| `search` | v0.4.0 |
| `seo` | v0.7.0 |
| `tasker` | v0.4.0 |
| `tenancy` | v0.3.0 |

The `cli` v0.19.1 scaffold pins this set, so new projects start on the
updated provider API. Existing projects should update the framework modules
they use and then run `go mod tidy` and `go test ./...`.


### `cli` v0.15.0 — the application listens on `1490`

`APP_PORT` defaults to `1490` instead of `8080`. New projects get it; an
existing project keeps whatever its `.env` says and needs no change unless you
want to follow.

To follow, three files carry the old value:

```bash
# .env and .env.example
APP_URL=http://localhost:1490
APP_PORT=1490
```

```go
// internal/configs/app.go
"port": config.MustEnv("APP_PORT", 1490),
```

If you selected the `mail`, `pay`, `seo` or `broadcast` modules, their
`APP_URL` fallbacks carry it too — `grep -rn 8080 internal/` finds them.

Anything outside your project that names the port needs the same change: a
reverse proxy, a `docker-compose.yml`, an `EXPOSE` line, a CI job.

The port moved because a libsql project collided with itself: `sqld` serves on
`8080` by default, so the application could not bind its own port. `sqld` keeps
`8080` and the application moved.

### `oauth2` v0.2.0 — one user loader

`Provider.UserResolver` and the `oauth2.UserResolver` type were removed.
Resolving a user from a token is now configured in one place, alongside every
other credential:

```go
// Before — oauth2 resolved its own user
&oauth2.Provider{
    UserResolver: func(ctx context.Context, id string) (any, error) { … },
}

// Now — auth resolves users for every credential type
auth.Opts{
    UserLoader: func(ctx context.Context, id string) (any, error) { … },
}
```

If you read the authenticated user inside a route protected by
`oauth2.Protect`, check what you assert it to. The old `Protect` stored an
`*oauth2.Principal` under auth's user key, so a handler written against your
own user type would have failed the assertion. It stores whatever
`UserLoader` returns, so one handler now works behind either credential.

See [Protecting routes](/docs/oauth2/protecting-routes) for the current setup.

### `api` v0.12.0 — `Min`, `Max` and `Between` enforce on strings

These three rules used to type-assert `.(int)`, so applied to anything else
they silently did nothing. Input that passed them now fails, which is the
point — but check your calls before you deploy, because some of them have
never run.

```go
// This has been enforcing no maximum at all.
v.Field("name", i.Name).Required().Max(255)

// And this, in every project generated by `lemmego new`, has been
// enforcing no password minimum.
v.Field("password", i.Password).Required().Min(8)
```

The rule now measures what it is given: a number by its value, a string by
its **characters**, and a slice, array or map by its items. Pointers are
followed one level, so a `*string` works. The message follows the value, so
nothing needs renaming.

Two things to look at in your own code:

1. **Any `Max` on a string.** Your application has been accepting values past
   that limit. If the limit matches a database column, those values were
   failing further down as a 500 rather than a validation error — so this
   turns a crash into a message, but it also means requests that used to
   succeed with long values will now be refused.
2. **Any `Min` on a string you rely on for security**, which in practice means
   a password. It is being enforced for the first time, so an existing account
   may have a password shorter than your own rule allows. Nothing here changes
   sign-in; only new input is validated.

Nothing changes for a number. Those three messages are byte-identical.

### `api` v0.11.0 — `app.Context` gained two methods

`ctx.T()` and `ctx.Locale()` are new, and `HttpProvider` embeds the interface
that declares them. This only affects you if you **implement `app.Context`
yourself**, which in practice means a hand-written test double.

If you have one, the symptom is a nil pointer dereference rather than a
compile error, because a double usually embeds the interface:

```go
// A double written this way compiles, then panics the first time anything
// calls T() — the promoted method dereferences the nil embedded value.
type fakeContext struct {
    app.Context
}

// Implement the two methods and it is fine again.
func (f *fakeContext) T() app.Translator { return nil }
func (f *fakeContext) Locale() string    { return "" }
```

Returning `nil` from `T()` is correct and supported: every caller in the
framework reads it as "no translator registered" and falls back to the
built-in English. An application that never registers a localization provider
behaves exactly as it did before.

Nothing else changes. Validation messages, HTTP error text and the
`api/db` rule messages are keys internally now, and the English they resolve
to is byte-identical.

### `migration` v0.1.24 — `--step` counts migrations

`migrate down --step N` reverts the last N *migrations*. It previously
reverted the last N *batches*, where a batch is everything applied by one
`migrate up` run.

The two readings agree only when each batch holds a single migration. On a
project whose schema went up in one command — which is every project on its
first deploy — the newest batch is the entire schema, so `down --step 1`
reverted all of it.

**If you are pinned below v0.1.24, do not use `down --step`.** Upgrade, or
roll back deliberately with an explicit count you have checked against
`schema_migrations`.

## New behaviour worth adopting

### `migration` v0.5.1 — pooled URLs are skipped automatically

`migrate` reads `DATABASE_URL_UNPOOLED` ahead of `DATABASE_URL`, so a managed
Postgres provider that publishes both endpoints gets migrated over the direct
one. Set both variables and nothing further is needed.

Migrating through a transaction pooler fails intermittently and can leave a
schema half-changed. If your provider gives you only a pooled URL, see
[Never migrate through a connection pooler](/docs/migrations/running-migrations#never-migrate-through-a-connection-pooler)
for what to set instead.

### `cli` v0.5.5 — `lemmego run` forwards stdin

A command run through `lemmego run` can read standard input, so it can prompt,
accept a pipe, or speak a protocol over stdio. Below this version stdin was
not forwarded and any read returned EOF immediately, which is why
`lemmego run mcp` needs v0.5.5 or later.

## Minimum versions

Features added after a module's first release. Nothing here is a breaking
change; the feature is simply absent below the version given.

| Feature | Needs |
|---|---|
| [Typed application services](/docs/core-concepts/service-container) | `api` v0.17.0 |
| [`database` session driver](/docs/session#database) | `api` v0.6.5 |
| [MCP server over stdio](/docs/mcp) | `cli` v0.5.5 |
| [Named keys and constraints](/docs/migrations/schema-builder#keys-and-constraints) | `migration` v0.5.0 |
| [Unpooled DSN preference](/docs/migrations/running-migrations#which-database-migrate-connects-to) | `migration` v0.5.1 |
| [Localization](/docs/localization) | `i18n` v0.1.0, `api` v0.11.0 |
| [Per-language mail bodies](/docs/localization#translating-email) | `mail` v0.3.0 |
| [A recipient's preferred language](/docs/localization#translating-email) | `notify` v0.4.0 |
| [`og:locale` from the request](/docs/seo) | `seo` v0.5.0 |
| [Translatable authorization refusals](/docs/localization#messages-from-a-module) | `authz` v0.4.0 |

## Upgrading a project

Modules share no release train, so bump the ones you use and let the module
graph settle the rest:

```shell
go get -u github.com/lemmego/api@latest
go mod tidy
go build ./...
```

Then run the test suite. If you do not have one, [Testing](/docs/testing)
starts a real application against a scratch database in about twenty lines.

## Next steps

- [FAQ](/docs/appendix/faq) — the questions that come up most.
- [CLI & generators](/docs/cli/) — updating the CLI itself.
