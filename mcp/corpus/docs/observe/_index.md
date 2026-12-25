---
title: Request Debugging
type: docs
prev: docs/logging
next: docs/security/
weight: 91
sidebar:
  open: true
---

`lemmego/observe` records what your application did while answering one
request — and underneath it, every query, log line, cache operation, job and
mail that request caused, in order, with timings.

Reach for it when a page is slow or wrong and your logs cannot tell you why.
A log is a flat stream with no notion of which request a line belongs to, so
"what did *this* request do" is the one question it cannot answer.

```
$ lemmego run observe:last
  request   412.80ms  GET /feed
  query       3.10ms  SELECT * FROM posts WHERE circle_id IS NULL ORDER BY id DESC LIMIT 25
  query       1.90ms  SELECT * FROM users WHERE id = $1
  query       1.80ms  SELECT * FROM users WHERE id = $1
  …
  log         0.00ms  the avatar renderer fell back to the default

N+1: 25 executions of SELECT * FROM users WHERE id = ?  (47ms total)
```

## Install

```bash
go get lemmego.org/observe
```

Entries live in one table, so publish the migration and run it:

```bash
lemmego run publish --tags=observe-migrations
go build ./...          # the published migration must be compiled in
lemmego run migrate up
```

{{< callout type="warning" >}}
Don't skip the rebuild. The migration was written by a binary that does not
contain it yet, so `migrate up` won't see it until you build again.
{{< /callout >}}

The published migration renders its table for the database the migrator is
migrating, so the same file works on SQLite, MySQL and Postgres, and for a
test's scratch database whatever `DB_DRIVER` says.

Upgrading from an earlier version? Publish again — you'll get an `ALTER` for
each column added since, and a republish only writes files that are missing.

## Turn it on

Register the provider. It keeps its entries on the database connection when
there is one, and starts after the connector wherever you list it:

```go
// bootstrap/providers.go
import (
    observeprovider "lemmego.org/observe/provider"
    "lemmego.org/observe/watch/observeslog"
)

func LoadProviders() []app.Provider {
    return []app.Provider{
        &logger.Provider{
            // Your log lines land under the request that produced them.
            Extra: []slog.Handler{observeslog.Handler()},
        },
        &ormconnector.Provider{Observe: true}, // records every statement — see below
        &observeprovider.Provider{
            DashboardAuth: func(c app.Context) bool {
                _ = auth.Check(c)
                user, ok := auth.UserAs[*models.User](c)
                return ok && user.IsStaff
            },
        },
    }
}
```

```bash
OBSERVE_ENABLED=true
```

It records nothing until you set that, because entries hold request headers,
bound query parameters and every statement you ran.

{{< callout type="warning" >}}
Call `auth.Check(c)` inside `DashboardAuth`, as above. The dashboard mounts on
the bare mux, so none of your route middleware has run by then, and
`auth.UserAs` is a context read rather than a lookup. Leave the `Check` out
and the predicate answers false for everybody — including you.
{{< /callout >}}

## Record your queries

Queries are collected below your ORM, at the `database/sql` driver layer, so
one wrapper covers `lemmego/orm`, GORM, Bun, `sqlx`, raw `database/sql`,
migrations, `tasker` and your session store.

With the Lemmego ORM, turn it on where the connection is opened:

```go
// bootstrap/providers.go
&ormconnector.Provider{Observe: true},
```

The connector opens its connection through `observe.Wrap`: it registers the
driver `DB_DRIVER` names, wrapped, as `lemmego-observed-<driver>` (once per
process), and opens the pool with it. The dialect still comes from
`DB_DRIVER`, so migrations and the SQL the ORM writes are unchanged. Everything
that borrows the connection is recorded — the ORM's queries, raw SQL, the
queue and the session store. A project made by `lemmego new` with the observe
module has this line already.

If you set the connector's `Driver` as well, `Observe` wraps that driver
instead. A driver that is already wrapped is not wrapped again, so each
statement is recorded once either way.

### With GORM, Bun or a pool of your own

Register a wrapped driver yourself and open your pool through it:

```go
import (
    "database/sql"

    "github.com/jackc/pgx/v5/stdlib"
    "lemmego.org/observe"
)

func init() {
    sql.Register("pgx-observed", observe.Wrap(stdlib.GetDefaultDriver()))
}

// sqlDB, err := sql.Open("pgx-observed", dsn)
```

Hand a GORM dialector or Bun that instrumented `*sql.DB`, and wrap a
`driver.Connector` with `observe.WrapConnector` when you use `sql.OpenDB`.

Not on `database/sql` at all? Record it yourself in one line, and the entry is
treated identically everywhere else:

```go
started := time.Now()
cursor, err := collection.Find(ctx, filter)
observe.RecordQuery(ctx, "mongo", "users.find", args, time.Since(started), err)
```

## Read it three ways

**A dashboard**, at `/observe`. Server-rendered Go with no build step. Click a
request to see everything it did, or an entry to see its payload — a panic's
stack or a dump's value. It tails live over SSE, so it's current rather than
seconds stale.

**A terminal.**

```bash
lemmego run observe:last
lemmego run observe:last --request <id>
```

**An AI agent**, over MCP — the half a dashboard can't be:

```go
&mcp.Provider{Options: []mcp.Option{
    mcp.WithTools(observemcp.Tools()),
}},
```

Provider order doesn't matter here; the tools resolve the recorder when a call
arrives.

| Tool | Answers |
|---|---|
| `observe-requests` | recent requests, with timings |
| `observe-request` | one request, in full, in order |
| `observe-slow-queries` | the slowest statements |
| `observe-repeated-queries` | N+1 candidates, by request |
| `observe-errors` | error-level entries of every kind |
| `observe-tagged` | everything carrying a set of tags, across requests |

## What a request records

Each request entry holds the method, path, query string, status, response
size, client IP and headers, with credentials withheld. It is tagged
`method:POST`, `status:422` and `status:4xx`. On the Requests panel the
**method** and **status** dropdowns filter on those tags, and the tags box
takes any of them, so `method:POST,status:5xx` is every failed write.

**The body**, when it is JSON or a form, is recorded too. Any key that names
a secret (`password`, `token`, `secret` and the like) is withheld at any
depth, as in a header. Other bodies, multipart uploads among them, are not
read. A body longer than 64 KiB is noted rather than recorded, because a
cut-off body cannot be parsed to find its secrets.

**A failed request keeps its response** as well, the 4xx or 5xx it answered,
since an error's message is usually the only thing that says why it failed.
JSON is redacted as a request body is and plain text is kept; an HTML error
page is noted rather than recorded. A successful response is never kept.

The request view shows all of it: the response first, then the query string,
the body and the headers.

Which requests keep their bodies depends on the profile. Development records
every request's; production records a failed request's only, so the bodies
somebody reads are there and the rest are not stored:

```bash
OBSERVE_RECORD_BODIES=failed   # production's default
OBSERVE_RECORD_BODIES=true     # every request's
OBSERVE_RECORD_BODIES=false    # none
```

A sampled-out request that succeeded is not recorded at all, and a
sampled-out 4xx is not either: sampling keeps errors, and a 4xx is a warning.
Leave `OBSERVE_SAMPLE` at 1 while you are chasing a client error.

**Some paths are better left out.** The dashboard's own requests are, by
default: otherwise reading it would fill it with the requests that reading
it makes. Add more with `OBSERVE_IGNORE_PATHS`, comma separated, where a
trailing `*` matches everything under a path:

```bash
OBSERVE_IGNORE_PATHS=/readyz,/build/*,/_inertia/devtools/*
OBSERVE_RECORD_DASHBOARD=true   # to see the dashboard's own requests after all
```

An ignored request is recorded nowhere, and neither are its queries or log
lines.

## Configuration

The provider reads its configuration, `observeprovider.Config`, from
`OBSERVE_*` once, before anything starts. A value that cannot be read stops
the boot with every other configuration problem.

| Env variable | Field | Default |
|---|---|---|
| `OBSERVE_ENABLED` | `Enabled` | `false` |
| `OBSERVE_ROUTE_PREFIX` | `RoutePrefix` | `/observe` |
| `OBSERVE_PROFILE` | `Profile` | `development` (or `production`) |
| `OBSERVE_SAMPLE` | `Sample` | the profile's rate: `1` in development, `0.1` in production |
| `OBSERVE_RETENTION` | `Retention` | `168` hours — hours, or a duration |
| `OBSERVE_EXPORT_URL`, `OBSERVE_EXPORT_TOKEN` | `Export.URL`, `Export.Token` | empty |
| `OBSERVE_RELEASE` | `Release` | empty |
| `OBSERVE_IGNORE_PATHS` | `IgnorePaths` | empty |
| `OBSERVE_RECORD_BODIES` | `RecordBodies` | `all` in development, `failed` in production |
| `OBSERVE_RECORD_DASHBOARD` | `RecordDashboard` | `false` |
| `OBSERVE_MAX_BODY_BYTES` | `MaxBodyBytes` | `65536` |

To decide something in code, give the provider a `Configure` hook. It runs
after the environment is read, so it has the last word:

```go
&observeprovider.Provider{
    Configure: func(cfg *observeprovider.Config, c *app.ConfigContext) {
        cfg.IgnorePaths = append(cfg.IgnorePaths, "/readyz")
    },
}
```

What the environment cannot say stays on the provider: `Store`,
`DashboardAuth`, `Sampler`, `Sinks` and `Options`.

## Wire the rest of the watchers

Requests and queries come from the provider and the driver wrapper. Everything
else attaches to something your application already has — one line each, but a
watcher you don't wire records nothing and says nothing about it.
`observe:last` prints which are active.

| Watcher | Wire it |
|---|---|
| `exception` | `observehttp.Recover()` **in place of** your recoverer |
| `slog` | `observeslog.Handler()` in the logger provider's `Extra` |
| `cache` | `observecache.Watch(cache, rec)` |
| `job` | `observejob.Watch(rec)` |
| `mail` | `Transport: observemail.Watch(transport, rec)` |
| `notification` | `EventSink: observenotify.Sink()` on notify's provider |
| `httpclient` | `&http.Client{Transport: observe.WrapTransport(nil)}` |
| `authz` | `observeauthz.Watch(registry, rec)` |
| `view` | `observeview.Watch(rec)` |
| `event` | `observeevents.Watch(a, rec, "launch.published")` |
| `schedule` | `observeschedule.Watch(sched, rec)` |
| `dump` | `observe.Dump(ctx, "label", value)` where you want it |

`rec` is your application's recorder. Read it in a provider of your own,
registered after the observe provider and the things it watches:

```go
func (p *watchers) Provide(a *app.ProviderContext) error {
    rec, _ := app.Lookup[*observe.Recorder](a)
    observecache.Watch(cache.FromApp(a), rec)
    return nil
}
```

From code holding only a context — a request's, a job's — use
`observe.RecorderFor(ctx)`, which returns the recorder of the application
`ctx` belongs to.

{{< callout type="warning" >}}
Attach watchers from a provider, not inside `LoadProviders`. The recorder does
not exist until the observe provider has run, and `LoadProviders` builds its
whole slice first — so a watcher constructed inside that slice gets nil and
silently records nothing. A nil recorder records nothing rather than
panicking. `observe.Default()` is the process-wide recorder; in a test
binary, where several applications share the process, it belongs to
whichever booted first, so prefer the application's own.
{{< /callout >}}

`observehttp.Recover()` **replaces** your recovering middleware rather than
joining it. A panic unwinds outward, so whichever recoverer sits nearest the
handler catches it and the other never fires:

```go
// bootstrap/http_middleware.go
func LoadHTTPMiddlewares() []app.HTTPMiddleware {
    return []app.HTTPMiddleware{
        observehttp.Recover(), // was middleware.Recoverer()
        middleware.RequestLogger(),
    }
}
```

You get the stack back. It answers 500 the way chi's does and still logs at
error level.

## Leaving it on in production

```bash
OBSERVE_PROFILE=production
```

One variable rather than five you'd have to remember together:

| | development | production |
|---|---|---|
| bound parameters | recorded | not recorded |
| statements | as written | normalised to shapes |
| log records | all | info and above |
| sample rate | everything | a tenth |

Anything you set explicitly in code wins over the profile.

Tune the rate on its own with `OBSERVE_SAMPLE`, between 0 and 1:

```bash
OBSERVE_SAMPLE=0.1
```

It samples **requests, not entries**. Keeping a tenth of the queries of every
request gives you a tenth of a story about all of them; keeping every query of
a tenth of requests gives you the whole story about some — and the whole story
is the one you can debug. The decision is a hash of the request id, so every
entry of one request agrees, including entries recorded minutes later by a
worker that inherited the id.

Failures are never dropped by the rate. A sampled-out request that broke is
the one you most need, so anything that failed, plus exceptions and dumps, is
kept regardless.

{{< callout type="info" >}}
`OBSERVE_PROFILE=production` stops recording bound parameters, but that isn't
a privacy control by itself: a value written into the statement *text* is part
of the statement. An ORM binds its values, so this is rare — hand-written SQL
that interpolates doesn't. Normalising statements to shapes is what removes
those, and the profile turns on both.
{{< /callout >}}

Whatever the profile, a statement's entry has a size limit. A bulk insert binding
thousands of values is recorded as its first 8KB, its first 100 bound
parameters (each up to 512 bytes) and a count of the ones left out, not as
megabytes no column holds.

## Choosing a store

| Store | Use it when |
|---|---|
| `store/sqlstore` | almost always — every process can read it |
| `store/memory` | tests, and a single process with no database |

The memory store answers the wrong process: `lemmego run mcp:serve` boots a
second one and a worker is a third, so entries recorded by your web process
aren't in the memory of the process your agent is asking. The answer reads as
"this application makes no queries" rather than "you're looking in the wrong
place". The provider warns you when it falls back to it.

## Safety

- It's off unless `OBSERVE_ENABLED` says otherwise.
- `DashboardAuth` nil means **no access**, not no authentication — the
  dashboard answers 401 to everything until you give it a predicate.
- Set `OBSERVE_SAMPLE` before using this under real traffic.
- Request bodies are recorded for every request in development and for a
  failed request only in production. A body carries personal data a header
  rarely does, so think before setting `OBSERVE_RECORD_BODIES=true` there.
- The live tail sits behind the same guard as everything else.
- Pausing is a `POST`, so your CSRF middleware applies to it.

## Writing your own store

`storetest` is exported, so a store of your own can prove itself against the
same contract both built-in stores pass:

```go
func TestMyStoreSatisfiesTheContract(t *testing.T) {
    storetest.Run(t, func(*testing.T) observe.Store { return NewMyStore() })
}
```

## Next steps

- [Logging](/docs/logging) — the channels and rotation behind the log watcher.
- [AI agents (MCP)](/docs/mcp) — the tools that read this recorder from an
  agent.
- [Error handling](/docs/http/error-handling) — the errors it records against a
  request.
