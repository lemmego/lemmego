---
title: Audit Log
type: docs
prev: docs/security/webhooks
next: docs/security/api-keys
weight: 107
sidebar:
  open: true
---

Sooner or later somebody asks "who deleted this board?" or "when did our plan
change, and who changed it?". An **audit log** answers them: a list of
entries, each saying who did what to which record, and when. An entry is
written once and never changed, so the log can be trusted as a history.

`lemmego.org/audit` keeps that list in your own database. A middleware
records every successful change made in your admin area without you adding a
line to each handler, you can record anything else by hand, and a scheduled
job deletes entries once they are old enough.

## Install

```shell
go get lemmego.org/audit
```

There is no provider to register. You create a table, open a store over your
database connection, and add the middleware.

## What an entry holds

| Field | What it is |
|---|---|
| `Scope` | Which log the entry belongs to — usually the tenant's id, so each customer sees only their own. Empty is a scope too |
| `Actor` | Who did it: a `Kind` (`"user"`, `"api_key"`, `"system"`), an `ID` and the `Name` they had then |
| `Action` | What happened, as dotted words: `boards.delete`, `settings.branding.update` |
| `Subject` | What it was done to: a `Type`, an `ID` and the `Label` it had then |
| `Changes` | The fields that changed, each with its `From` and `To` value |
| `Metadata` | Anything else worth keeping, as a map |
| `IP`, `UserAgent` | Where the request came from |
| `At` | When it happened |
| `ID` | Assigned by the store, increasing; used for paging |

The actor's name and the subject's label are stored as they were at the time,
so the log still reads "Priya deleted *Roadmap*" after Priya has left and the
board is gone.

## Create the table

Entries live in a table called `audit_logs`. Create it in a
[migration](/docs/migrations/writing-migrations) from the statements
`sqlstore.SchemaStatements` gives you for your database:

```go
package migrations

import (
    "database/sql"
    "errors"

    "lemmego.org/audit/sqlstore"
    "lemmego.org/db"
    "lemmego.org/migration"
)

func init() {
    migration.GetMigrator().AddMigration(&migration.Migration{
        Version: "20261216130000",
        Up:      mig_20261216130000_create_audit_logs_up,
        Down:    mig_20261216130000_create_audit_logs_down,
    })
}

func mig_20261216130000_create_audit_logs_up(tx *sql.Tx) error {
    statements := sqlstore.SchemaStatements(db.Postgres, sqlstore.DefaultTable)
    if statements == nil {
        return errors.New("audit_logs: unsupported dialect or table name")
    }
    for _, statement := range statements {
        if _, err := tx.Exec(statement); err != nil {
            return err
        }
    }
    return nil
}

func mig_20261216130000_create_audit_logs_down(tx *sql.Tx) error {
    _, err := tx.Exec("DROP TABLE " + sqlstore.DefaultTable)
    return err
}
```

Pass `db.MySQL`, `db.Postgres` or `db.SQLite` to match your database. The
statements create the table and four indexes: by scope, by actor, by subject,
and by time for pruning. Any other dialect, or a table name that isn't a plain
identifier of at most 48 characters, gets `nil`.

If you want the table under another name, pass that name here and
`sqlstore.WithTable("your_name")` when you open the store.

## Open the store

A **store** is where entries are written and read. `sqlstore.New` opens one
over the database connection your application already has, so it shares the
connection pool and knows the dialect:

```go
package auditlog

import (
    "errors"

    "lemmego.org/app"
    "lemmego.org/audit"
    "lemmego.org/audit/sqlstore"
    "lemmego.org/db"
)

// Store is the audit log over the application's connection.
func Store(a app.App) (audit.Store, error) {
    conn, ok := db.Resolve(a)
    if !ok {
        return nil, errors.New("audit log: no database connection")
    }
    return sqlstore.New(conn)
}
```

The middleware and the prune job both take a function of this shape rather
than a store, so each application booted in your tests finds its own
database.

If you have a `*sql.DB` but no registered connection, use
`sqlstore.NewWithPool(pool, db.Postgres)`.

## Record every change in your admin

Add `audit.Middleware` to your application's middleware in
`bootstrap/middleware.go`, and it records each successful `POST`, `PUT`,
`PATCH` or `DELETE` under the paths you name:

```go
import (
    "regexp"

    "lemmego.org/app"
    "lemmego.org/audit"
    "lemmego.org/auth"
    "lemmego.org/ratelimit"
    "lemmego.org/tenancy/provider"

    "example.com/myapp/internal/models"
    "example.com/myapp/internal/services/auditlog"
)

var AuditTrail = audit.Middleware(audit.MiddlewareOptions{
    StoreFor: auditlog.Store,
    Paths:    []string{"/admin/", "/api/v1/admin/"},
    Skip:     regexp.MustCompile(`mark-read|typing|preview|search`),
    Scope: func(c app.Context) (string, bool) {
        tenant, ok := provider.Selected(c.RequestContext())
        return tenant.ID, ok
    },
    Actor: func(c app.Context) audit.Actor {
        if user, ok := auth.UserAs[*models.User](c); ok && user != nil {
            return audit.Actor{Kind: "user", ID: user.GetID(), Name: user.Name}
        }
        return audit.Actor{Kind: "system"}
    },
    IP: ratelimit.ClientIP,
})

func LoadMiddlewares() []app.Handler {
    return []app.Handler{
        // ... your existing middleware
        AuditTrail,
    }
}
```

That's all a new admin route needs. Each one is recorded from the moment it
exists, named after its route, so nobody has to remember to add a call.

The middleware runs the handler first and records afterwards, so by the time
it calls `Actor`, the route's authentication has run and the signed-in user is
available. A request is recorded only if it:

- uses `POST`, `PUT`, `PATCH` or `DELETE` — a page view is not a change
- has a path starting with one of `Paths` (every path, when `Paths` is empty)
- matched a route whose pattern `Skip` does not match
- got a handler that returned no error and set no `4xx` or `5xx` status
- has a scope, when `Scope` is set — returning `false` skips the request

A refused, failed or skipped request leaves nothing behind.

### How actions are named

The action is the route's path words, after any `/api/v1` and `/admin`
prefix, with parameters dropped and hyphens turned into underscores. A path
that ends in a parameter, or has none, takes a verb from the method — `POST`
is `create`, `PUT` and `PATCH` are `update`, `DELETE` is `delete`. A path
that ends in a word after a parameter uses that word as the verb:

| Route | Action | Subject |
|---|---|---|
| `POST /admin/boards` | `boards.create` | — |
| `PATCH /admin/boards/{board}` | `boards.update` | `board` with the `{board}` value |
| `DELETE /admin/boards/{board}` | `boards.delete` | `board` with the `{board}` value |
| `POST /admin/conversations/{conversation}/close` | `conversations.close` | `conversation` |
| `PUT /api/v1/admin/settings/branding` | `settings.branding.update` | — |
| `POST /admin/api-keys` | `api_keys.create` | — |

`audit.ActionName(method, pattern)` gives you the same name, for a test or
for recording by hand in step with the middleware.

The **subject** is the route's last parameter. Its type is the parameter's
own name, so `/admin/categories/{category}` records a `category`. When the
name says nothing about the record — `{id}`, `{slug}`, `{uuid}`, `{ulid}`
or `{key}` — the type is the path word before it, made singular:
`/admin/feedback/{slug}` is a `feedback` and `/admin/statuses/{id}` a
`status`. Its label is the `name`, `title` or `label` field the request
sent, if any.

### What goes into the entry's metadata

The entry's `Metadata` keeps the matched route and the fields the request
sent, from a JSON or form body up to 16 KiB:

```json
{
  "route": "PATCH /admin/boards/{board}",
  "fields": { "name": "Roadmap", "is_private": true }
}
```

Fields whose names match `audit.DefaultRedact` — anything containing
`password`, `secret`, `token`, `api_key`, `card`, `cvc` or `otp` — are left
out, as is any field starting with `_`, such as a CSRF token. A larger body or
a file upload is recorded without its fields. The handler still receives the
whole body.

### Middleware options

| Option | Default | Effect |
|---|---|---|
| `StoreFor` | required | The store to write to, for this application |
| `Scope` | everything in the empty scope | The request's scope; `false` skips it |
| `Actor` | `{Kind: "system"}` | Who made the request |
| `Paths` | every path | Path prefixes to record |
| `Skip` | nothing skipped | Route patterns not worth recording, such as marking a message read |
| `Redact` | `audit.DefaultRedact` | Field names to leave out |
| `MaxBody` | `audit.DefaultMaxBody` (16 KiB) | The largest body whose fields are kept |
| `IP` | the connection's address | The client's address |

Behind a load balancer, the connection's address is the load balancer's.
`ratelimit.ClientIP`, used above, reads `X-Forwarded-For` once you call
`ratelimit.TrustProxy(true)` — do that only when your proxy overwrites the
header. See [Rate limiting](/docs/ratelimit).

`Scope` reads `provider.Selected` because this middleware is registered for
the whole application, outside the route group where the tenant is
authorised. That's safe here: the entry is written only after the handler
succeeded, and the handler ran behind your authorisation. See
[Multi-tenancy](/docs/tenancy) for the difference.

## Record by hand

Some actions don't come through your admin routes: a job that closes stale
tickets, a command run from the terminal, a request made with an API key.
Others deserve more than the fields that were sent — you want the value
before the change, too. Record those with `Append`, and let `audit.Diff` find
what changed. Here `board`, `boards.Save`, `tenant` and `user` stand for your
own model, repository and the request's tenant and user:

```go
before := map[string]any{"name": board.Name, "is_private": board.IsPrivate}

board.Name, board.IsPrivate = input.Name, input.IsPrivate
if err := boards.Save(ctx, board); err != nil {
    return err
}

after := map[string]any{"name": board.Name, "is_private": board.IsPrivate}

store, err := auditlog.Store(c.App())
if err != nil {
    return err
}
err = store.Append(ctx, &audit.Entry{
    Scope:     tenant.ID,
    Actor:     audit.Actor{Kind: "user", ID: user.GetID(), Name: user.Name},
    Action:    "boards.update",
    Subject:   audit.Subject{Type: "board", ID: board.ID, Label: board.Name},
    Changes:   audit.Diff(before, after), // only the fields whose values differ
    IP:        ratelimit.ClientIP(c),
    UserAgent: c.Request().UserAgent(),
})
```

`Diff` compares values by their JSON form, so `1` and `1.0` count as the
same. A key only in `before` is recorded as changed to `nil`, and a non-nil
key only in `after` as changed from `nil`.

`Append` sets the entry's `ID`, and its `At` to now when you leave it zero. An
entry with no `Action` is refused with `audit.ErrNoAction`. Name actions as
dotted `resource.verb` words, as the middleware does, so filtering by prefix
finds them alongside the recorded ones.

`Append` writes through the connection pool, not through any transaction you
have open. Call it after the change commits, so the log never records
something that was rolled back.

## List entries

`List` returns entries from one scope, newest first. Every other field of
`audit.Query` narrows the list, and an empty field doesn't filter:

```go
entries, err := store.List(ctx, audit.Query{
    Scope:        tenant.ID,
    ActorID:      "42",       // what one teammate did
    ActionPrefix: "boards",   // boards.create, boards.delete, ...
    SubjectType:  "board",
    SubjectID:    board.ID,   // the history of one board
    Limit:        50,
})
```

`ActionPrefix` matches an action exactly or by whole dotted words: `boards`
matches `boards` and `boards.delete`, not `boardsets.create`.

### Page through the log

A log grows without end, so you show it a page at a time. Pass the `ID` of
the last entry you showed as `Before` to get the next page. Ask for one entry
more than you show, and you'll know whether there is a next page:

```go
import (
    "strconv"

    "lemmego.org/app"
    "lemmego.org/audit"
    "lemmego.org/tenancy/provider"
)

const pageSize = 50

func AuditLogIndex(c app.Context) error {
    tenant, ok := provider.Current(c.RequestContext())
    if !ok {
        return c.NotFound()
    }
    query := audit.Query{
        Scope:        tenant.ID,
        ActorID:      c.Query("actor"),
        ActionPrefix: c.Query("action"),
        Limit:        pageSize + 1,
    }
    if before, err := strconv.ParseInt(c.Query("before"), 10, 64); err == nil && before > 0 {
        query.Before = before
    }
    store, err := auditlog.Store(c.App())
    if err != nil {
        return err
    }
    entries, err := store.List(c.RequestContext(), query)
    if err != nil {
        return err
    }
    var next int64
    if len(entries) > pageSize {
        entries = entries[:pageSize]
        next = entries[len(entries)-1].ID
    }
    return c.JSON(app.M{"entries": entries, "next_cursor": next})
}
```

A `next_cursor` of `0` means there are no more pages. Paging by id costs the
same deep in the log as on the first page. `Limit` is 50 when you leave it
zero, and never more than 200.

This handler reads `provider.Current`, the tenant the signed-in user has been
authorised for, because it shows the log to that user. Protect the route so
only the people who should see the whole log can open it — see
[Authorization](/docs/authz).

## Keep entries for a limited time

An audit log you never trim grows forever, and you may have a policy, or a
customer contract, that says how long to keep one. `audit.PruneJob` deletes
every entry older than its `Retention`, across all scopes. Run it daily from
the [queue's scheduler](/docs/queue#scheduling-recurring-jobs):

```go
import (
    "time"

    "lemmego.org/app"
    "lemmego.org/audit"
    "lemmego.org/tasker/queue"
    "lemmego.org/tasker/scheduler"
)

&queue.Provider{
    Schedule: func(a app.App) []scheduler.ScheduledJob {
        return []scheduler.ScheduledJob{
            {
                ID:       "audit-log-prune",
                Schedule: "15 4 * * *", // 04:15 every day
                Job: &audit.PruneJob{
                    App:       a,
                    StoreFor:  auditlog.Store,
                    Retention: 365 * 24 * time.Hour,
                },
            },
        }
    },
},
```

You don't need to register the job with `queue.RegisterJob`: a scheduled job
is registered for you, and the worker receives a copy of the value in this
list, `App` and `StoreFor` included. A `PruneJob` with no `StoreFor` or no
`Retention` fails rather than deleting anything. Each run that removes
entries logs how many.

The scheduler only queues the job, so a worker must be running for it to
happen. See [Queue & background jobs](/docs/queue).

## Test with an in-memory store

`audit.NewMemoryStore()` keeps entries in memory and behaves like the SQL
store. Hand it to the middleware in a test, make a request, and read back
what was recorded:

```go
store := audit.NewMemoryStore()
trail := audit.Middleware(audit.MiddlewareOptions{
    StoreFor: func(app.App) (audit.Store, error) { return store, nil },
})

// ... send a request through trail to an admin route ...

entries, _ := store.List(context.Background(), audit.Query{})
// entries[0].Action == "boards.delete"
```

## Behaviour and limits

- **Recording never fails a request.** If the store can't be reached, the
  request still succeeds and the middleware logs a warning, `audit: record`,
  with the route and the error. Watch for it: a missing table shows up here
  and nowhere else.
- **Entries can't be edited or deleted one at a time.** The store has
  `Append`, `List` and `Prune`, nothing else.
- **The middleware records what was sent, not what was there before.** For a
  before-and-after record, use `Append` with `Diff`.
- **Only successful changes are recorded.** A refused attempt — a `403`, a
  failed validation — leaves no entry. Record failed sign-ins or denied
  actions by hand if you need them.
- **The subject type comes from the route.** Name your parameters after
  the record — `{board}`, not `{id}` — and the type reads exactly as you'd
  expect. A generic parameter falls back to the path word before it, made
  singular by the common English endings.
- **Long values are cut to fit their columns**: 64 characters for ids, scope
  and types, 128 for the action, 255 for names and labels, 512 for the user
  agent.

## Next steps

- [Multi-tenancy](/docs/tenancy) — the tenant you scope the log to.
- [Queue & background jobs](/docs/queue) — the worker and scheduler the
  prune job runs on.
- [Webhooks](/docs/security/webhooks) — telling your users' systems about the
  same changes.
