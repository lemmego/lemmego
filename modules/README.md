# modules

A registry of the features a tenant can have, the rules about which of them
may be switched off, and the seam a host application hands to a feature
module it compiles in.

```go
registry, err := host.RegistryOf(plugins...)   // boot: validate the graph
set := modules.Union(registry, enabledNames)   // per request: core + what the table says
admin.Get("/shifts", host.RequireModule("scheduling"), listShifts)
```

## Three senses of one word

"Module" means three things in this ecosystem, and they are nested: a **Go
module** is a unit of compilation and release; a **Lemmego module** is a
published package; and a **module here** is a **feature a tenant has or has
not** — scheduling, patrols, payroll.

This package is the registry of the third kind, shipped as the second, which
makes it the first. That cost is accepted deliberately, because "feature" is
already the word applications use for a flag that is on for ten percent of
traffic, and this is not that. A module here is the unit of a tick in a
settings screen, of a line on an invoice, and of a Go module an on-premise
build can leave out of the binary entirely.

## The layout, and why it is three packages

| package | needs | holds |
|---|---|---|
| `modules` | **standard library only** | `Module`, `Registry`, `Set`, `Term`, the dependency graph, navigation filtering |
| `modules/store` | `orm` | per-tenant enablement, settings and term overrides, plus the DDL |
| `modules/host` | `api/app` | `Plugin`, `Contributors`, `RequireModule`, `Guards` |

The split is enforced by `deps_test.go` in **both** directions — the root
reaches nothing outside the standard library, the store reaches the ORM and
not the framework, the host seam reaches the framework and not the ORM — and
it is measured rather than intended because the application this came from
had exactly this coupling and nobody saw it. One 1.1 KB file declared the
plugin interface, imported `api/app` for it, and thereby dragged a web server
into the registry *and* into the two packages that imported the registry. An
import added in the wrong file is invisible until somebody profiles a binary.

## Contributions are optional interfaces, not a struct

A module has things to tell the application before any request is served: its
permissions, its migrations, its navigation, its default vocabulary. The
obvious design is one `Manifest` struct holding all of them, and it was the
first design here. It has two faults that only show up later.

The first is that the struct must name every contribution's **type**, so this
package would import an RBAC implementation and a migration package — and an
application using Casbin, or its own roles table, could not use the registry
at all. The second is that adding a kind of contribution is a change to a
shared struct that every module compiles against whether it contributes one
or not.

So a `Plugin` declares only its `Module()`, and each further contribution is
an **optional interface the owning concern declares in its own package** and
type-asserts for — the idiom `api/app` already uses for its seven provider
interfaces.

```go
// rbac's concern, declared by whoever consumes it
type grants interface{ Permissions() []rbac.Permission }

for _, plugin := range host.Contributors[grants](plugins) {
    catalog.Add(plugin.Permissions()...)
}
```

A plugin that contributes nothing is skipped rather than reported, because
not contributing is the normal case. A kind nothing implements yet collects
nothing, which is what makes a new kind additive rather than a migration.

### Migrations travel as Go values, not as published stubs

`lemmego/oauth2` publishes its schema as a stub for the application to edit,
and that is right for a library whose tables the application owns. It is
wrong here, and the reason is worth stating before somebody makes them
consistent: a compiled-in feature module's tables are **not** the
application's to edit — they are the module's, versioned with its code — and
publishing a stub per module would put twenty files in a project that already
compiles the real thing. So a module hands over `[]*migration.Migration` and
the application's migrator runs them.

The store's own schema is the other case and follows `oauth2`: it is
`SchemaStatements`, not a `Migrate` call, because those two tables genuinely
are the application's — in its migration directory, in its
`schema_migrations`, rolled back by its own tooling.

## `RequireModule` answers 404, not 403

A tenant should not learn what it has not bought. 403 says "this exists and
you may not have it", which is a sales catalogue readable off a status code —
and for a competitor holding a trial account it is a list of what everybody
else is paying for. 404 says the same thing as a misspelled URL.

It is also the honest answer: with the module off, the feature genuinely is
not part of this tenant's application. The route exists in the binary, which
is an implementation detail of how the software was built, and a status code
is not the place to disclose it.

A set that was **never loaded** is a 500 and says so, rather than 404ing —
which would be indistinguishable from the feature being switched off, and
would send somebody to a settings screen to turn on something already on.

## Things that fail closed

- **The zero `Set` enables nothing.** An empty set that meant "everything"
  would turn a cache miss answered badly, or a middleware that did not run,
  into a tenant with every feature it never bought.
- **`modules.Union` is the one place "core is always on" is decided**, and it
  runs *after* a cache read every time — so no stored entry can switch the
  chassis off. The store answers what its table holds; the rule lives here;
  the two are therefore separable in a test.
- **A core module cannot declare a dependency.** It is always enabled, so a
  dependency it declares is either also core, in which case the declaration
  says nothing, or optional, in which case the chassis depends on something
  somebody can switch off.
- **Disabling is refused, never cascaded.** Switching off `forms` and
  silently taking `rounds` with it would be a tick that removed two features,
  one of which nobody mentioned — and `rounds` holds patrol history.
- **A cycle or an unresolvable dependency fails the boot**, with the path
  named. "There is a cycle" sends somebody reading twenty declarations;
  `a → b → a` does not.
- **The module name is checked in the database too.** `modules.NamePattern`
  is exported for exactly that, because a row written by a provisioning
  script or a `psql` session never loads the registry — and the symptom would
  be a tenant whose settings screen lists a feature the build does not have.

## Navigation ordering

`Registry.NavigationFor(set, allows)` filters three ways — is the module
compiled in, is it enabled for this tenant, may this reader follow the link —
and is pure, so the interaction is a table test rather than a signed-in
browser.

Order is `Module.Weight`, then the module name, then each module's own
declaration order. Weight exists because the alternative default is worse
than it looks: ordering by module name is deterministic, which is what a test
wants, and arbitrary, which is not what a reader wants — "Attendance,
Payroll, Scheduling" puts the thing people open every morning third because
of a letter. Zero everywhere keeps alphabetical order.

Each `NavigationItem` may also carry an optional `Section` label and a
UI-neutral `Icon` key. The host controls section ordering and maps the icon key
to its own icon library; this package does not render or interpret either one.

## Vocabulary is not translation

A `Term` is what *this tenant* calls a thing — one customer's "guard" is
another's "officer" and a third's "technician" — and every one of those is
the same English word set. Translation is `lemmego/i18n`, whose catalogue is
process-wide; a per-tenant catalogue per locale is a different and much
larger thing, and conflating them would make both worse.

A module declares defaults, a tenant overrides them, `MergeTerms` layers the
two, and `ClearTerm` **deletes** the override rather than writing today's
default back — so a tenant that reset "guard" and later upgraded to a module
calling it "officer" sees "officer".

## The store

Every method takes the request's transaction and resolves the scope **from
the handle** (`Config.ScopeOf`, defaulting to the tenant the ORM transaction
is bound to), so there is no spelling of any of these calls that could name
another tenant's scope. An unbound transaction is `ErrNoScope`, not an empty
scope: an empty scope is legitimate for a single-tenant application, so
treating "I could not tell" as `""` would hand one application's answer to
another's question.

Table and column names come from `Config` and are interpolated **once**, in
`New`, because a placeholder cannot carry an identifier in any SQL dialect.
Nothing from a request reaches that interpolation; everything per-call is
bound.

`Provision` is the one exception that takes a scope explicitly — it runs in
the transaction that is *creating* the tenant, before anything is scoped to
it — and takes an `Execer`, a type **alias** to an unnamed interface so
`*sql.Tx` and `*sql.DB` satisfy it with no adapter.

## Testing

```bash
go test ./...                   # the root and the host seam
export MODULES_POSTGRES_DSN="postgres://$USER@127.0.0.1:5432/modules_test?sslmode=disable"
go test ./store/                # the DDL and the scope rule
```

The Postgres suite **fails rather than skips** without a DSN. It is the only
thing that runs the DDL this package ships — two `CHECK` constraints with a
regular expression, a partial index and composite primary keys — and a skip
and a pass share an exit code. It also runs against a deliberately
**non-default** schema throughout (`modtest_features`, `modtest_vocabulary`,
`workspace_id`), because a suite using the defaults proves the defaults
rather than the configuration.
