## When to use this skill

When debugging what one request did, or when the observe dashboard shows
requests with nothing underneath them.

## The driver wrapper is what makes it work

`observe` collects queries at the **`database/sql` driver layer**, not through
an ORM hook. One wrapper therefore covers the ORM, raw `database/sql`, the
queue's job store and the session store — everything that borrows the
connection; an ORM-level hook would cover one of those.

With the Lemmego ORM the connector applies the wrapper itself:

    &ormconnector.Provider{Observe: true}

That is what a generated project with observe has. The connector registers the
driver `DB_DRIVER` names, wrapped with `observe.Wrap`, once per process, and
opens the pool through it; `DB_DRIVER` still supplies the dialect, so the
migrator and the ORM generate the same SQL. `observe.Wrap` returns a driver it
already wrapped unchanged, so a project that also names an observed `Driver:`
of its own does not record each statement twice.

**An empty dashboard is almost always a missing wrapper.** It reads as "this
application makes no queries" rather than as "nothing is instrumented", which
is why it is worth checking first: is `Observe: true` on the connector?

GORM and Bun build their pools themselves, so for them wrap the driver by hand
and open the pool on it:

    sql.Register("postgres-observed", observe.Wrap(stdlib.GetDefaultDriver()))

Do not set `DB_DRIVER=postgres-observed`; the dialect comes from `DB_DRIVER`.

## Reading a recording

Prefer the MCP tools over the dashboard when you are the one debugging:

- `observe-requests` — recent requests
- `observe-request` — one request and everything it caused
- `observe-slow-queries`, `observe-repeated-queries` — the N+1 finder
- `observe-errors`, `observe-tagged`

`observe-repeated-queries` is the one to reach for when a page is slow: the same
statement with different bindings is the signature of a missing `With`.

## Configuration and the recorder

The provider reads `observeprovider.Config` from `OBSERVE_*` at boot (a bad
value stops it), with a `Configure` hook for code. Wire watchers from a
provider of your own with the application's recorder —
`app.Lookup[*observe.Recorder](a)` — or `observe.RecorderFor(ctx)` from a
context. `observe.Default()` is process-wide: in a test binary it belongs to
whichever application booted first.

## The root is standard library only

`observe.Wrap` works outside a Lemmego application, which is deliberate — so a
plain `database/sql` program can use it. `observe.New(store, opts...)` with
`store/memory.New()` builds a recorder by hand; `rec.Close(ctx)` flushes it.
`Pause` and `Resume` exist; there is no `Enable` or `Flush`.

## Check first

`search-docs` section `observe`, `module-api` on `observe` for signatures. In a
generated project the wrapper is `Observe: true` on the connector in
`bootstrap/providers.go` — check it before registering a driver of your own.
