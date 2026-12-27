---
title: Connections and transactions
type: docs
prev: docs/orm/writes
next: docs/orm/relationships
weight: 54
sidebar:
  open: true
---

Every query has to run somewhere: on a database connection, or inside a
transaction on one. With `orm.Model[T]()` you don't pass that around. The
context you hand the query — a request's `c`, a job's `ctx` — carries it, and
the query runs there:

```go
posts, err := orm.Model[models.Post]().
    Where(orm.Eq("published", true)).
    Latest().
    Paginate(c, c.Page(), 15)
```

`orm.Model[T]()` returns the same `*orm.Query[T]` as `db.Model[T]()`, so
everything on the [Queries](/docs/orm/queries) and [Writes](/docs/orm/writes)
pages works on it. The only difference is where it runs: `db.Model[T]()` runs
on `db`, whatever the context says, and `orm.Model[T]()` runs on whatever the
context carries.

## The default connection

Don't worry about putting the connection into the context — the ORM connector
does it when your application boots. These contexts carry it:

- a request's `c`, `c.RequestContext()`, and every context derived from either;
- the context every queued job runs with;
- every console command's `cmd.Context()`, and every scheduled job;
- every event the application dispatches;
- `apptest`'s `a.Ctx()`, and each test's requests — so tests marked
  `t.Parallel()` each query their own scratch database.

A request pays nothing for this: no middleware runs, and nothing is
allocated. Looking the connection up from `c` takes a few nanoseconds, and a
`Find` through `orm.Model` allocates no more than one through `db.Model`.

`context.Background()` carries nothing. A query given a context with no
connection fails straight away with `orm.ErrNoConnection`:

```text
orm: no database connection in this context: pass the request context, or use orm.WithConnection / orm.UseConnection
```

Check for it with `errors.Is(err, orm.ErrNoConnection)`. If you see it in a
goroutine you started yourself, hand it a context the application made, or
`orm.WithConnection(ctx, db)`.

## Where repositories fit

A query you write once can stay in its handler, as above. When a query is
worth a name — it is used in several places, or it is more than a line or two
— put it in a repository. Repositories take the context too, so they need no
handle:

```bash
lemmego gen repo Post
```

writes `internal/repos/post/post_repo.go`, in a package of its own, with
`Find`, `Latest` and `Create` to start from:

```go
row, err := post.Post().Find(c, id)
```

The file is yours after that: `gen repo` never overwrites it. Each model's
repository gets a package because a package is compiled as one unit — with
every repository in one, an edit to any of them recompiles all of them and
everything that imports them. `--flat` writes into `internal/repos/` itself,
which is how projects generated before v0.8.2 have it; those files keep
working where they are.

## Loading the record a route names

`orm.FromRoute[T]` reads a route parameter as the model's primary key and
loads the row:

```go
r.Get("/posts/{id}", func(c app.Context) error {
    post, err := orm.FromRoute[models.Post](c, "id")
    if err != nil {
        return err
    }
    return c.JSON(post)
})
```

The parameter is read as the key's own type — decimal digits for an integer
key, the text as it is for a string key, and through `UnmarshalText` for a key
type that has one, such as a UUID. A parameter that cannot be a key, and a key
with no row, both return an error wrapping `orm.ErrNotFound`, which your
application answers with a 404. The model needs a single-column primary key.

## Switching connections

Sometimes a request, a block of code or one query belongs on another
database. Switch at the level you need:

```go
// The rest of the request — in a middleware, say, choosing each tenant's database.
func TenantDB(c app.Context) error {
    orm.UseConnection(c, tenants.DB(c))
    return c.Next()
}

// One block of work.
ctx := orm.WithConnection(c, reportsDB)
totals, err := orm.Model[models.Sale]().All(ctx)

// One query.
rows, err := orm.Model[models.Order]().On(analytics).All(c)
```

`UseConnection` changes `c` itself for the rest of the request, and every
context derived from it afterwards. It returns a function that puts back what
`c` carried before, if your middleware wants to. `WithConnection` returns a
new context and leaves `c` alone. `.On(conn)` binds the query to `conn`, as
`conn.Model[T]()` would; the context no longer matters to it.

Switching the connection drops a replica or transaction the context carried
for the old one: they belonged to the other database.

## Read replicas

If you run a read replica, put it in the context beside the connection.
Reads go to it; everything that writes or locks goes to the primary:

```go
func Replica(c app.Context) error {
    orm.UseReplica(c, replicaDB)   // or orm.WithReplica(ctx, replicaDB) for a block
    return c.Next()
}
```

| Goes to the replica | Goes to the primary |
|---|---|
| `All`, `First`, `Find`, `Count`, `Exists`, `Pluck`, `Sum`, `Avg`, `Min`, `Max`, `Paginate`, `SimplePaginate`, and the relations they load | every write, locking reads (`ForUpdate`, `ForShare`), `orm.Raw`, `orm.Exec` |

Inside a transaction, everything runs in the transaction. A replica lags its
primary, so a read that must see a write you just made belongs in a
transaction, or on the primary with `.On(primaryDB)`. `orm.Raw` stays on the
primary because hand-written SQL may write; send a read there yourself with
`orm.Raw[Row](sql).On(replicaDB)`.

## Transactions

A **transaction** groups writes so they all happen or none do. With
`orm.Transaction`, every query made with the `ctx` your function receives
joins it — you pass no transaction to anything:

```go
err := orm.Transaction(c, func(ctx context.Context) error {
    if _, err := orm.Model[models.Order]().Create(ctx, &order); err != nil {
        return err
    }
    _, err := orm.Model[models.Stock]().
        Where(orm.Eq("sku", order.SKU)).
        UpdateAll(ctx, map[string]any{"count": orm.Expr("count - ?", 1)})
    return err
})
```

It commits when your function returns `nil`, and rolls back when it returns
an error or panics (the panic carries on after the rollback).

Called with the request's `c`, as above, `orm.Transaction` also switches `c`
to the transaction while your function runs, so a query made with `c` inside
it — a helper that captured `c`, say — joins the transaction too. `c` carries
what it did before once the transaction has committed or rolled back,
including after an error or a panic, so nothing you run with `c` afterwards
reaches a finished transaction. A nested `orm.Transaction` leaves `c` on the
outer one.

Only `c` is switched. Called with any other context — `a.Ctx()` in a test, a
job's or a command's context, or one derived with `context.WithValue` — only
the `ctx` your function receives joins, and a query made with the outer
context runs on the connection, outside the transaction. Using the `ctx` the
function gives you is right in every case.

Repositories, `orm.Raw`, `orm.Exec` and `orm.Relation` all join it the same
way. To run something after the commit, such as sending an email, get the
transaction with `orm.TxFrom(ctx)` and call `AfterCommit`:

```go
tx, _ := orm.TxFrom(ctx)
return tx.AfterCommit(func(ctx context.Context) error { return sendReceipt(ctx, order) })
```

A transaction belongs to one goroutine. Don't hand its `ctx` — or `c`, while
the function runs — to goroutines that query at the same time.

### Nested transactions

Call `orm.Transaction` inside another and the inner one is a **savepoint**: a
point inside the outer transaction it can roll back to.

```go
err := orm.Transaction(c, func(ctx context.Context) error {
    if _, err := orm.Model[models.Order]().Create(ctx, &order); err != nil {
        return err
    }
    // A failed coupon must not lose the order.
    if err := orm.Transaction(ctx, func(ctx context.Context) error {
        return redeem(ctx, order.Coupon)
    }); err != nil {
        order.Coupon = ""
    }
    _, err := orm.Model[models.Order]().Update(ctx, &order)
    return err
})
```

- If the inner function returns an error or panics, only its own work is
  undone; the outer transaction stays open, to commit or roll back as a
  whole. This works on Postgres too, where an error otherwise aborts the
  whole transaction.
- If the inner function succeeds, its work is kept — and committed only when
  the outer transaction commits. If the outer one rolls back, the inner work
  goes with it.
- [Observers](/docs/orm/writes#observing-every-write) are never told about
  writes a savepoint rolled back, and `AfterCommit` callbacks registered
  inside it are dropped.

Postgres, MySQL, MariaDB, SQLite and libSQL all support savepoints.

### Explicit transactions

`db.Transaction(ctx, func(tx *orm.Tx) error {...})` and `db.Begin` keep
working, with `tx.Model[T]()` queries. Code inside that takes only a context
doesn't see `tx` unless you put it there:

```go
err := db.Transaction(ctx, func(tx *orm.Tx) error {
    return billing.Charge(orm.WithTx(ctx, tx), invoice)   // its orm.Model queries join tx
})
```

`orm.UseTx(c, tx)` does the same for the rest of a request, and returns the
function that puts back what `c` carried. The [tenancy](/docs/tenancy/)
middleware uses it: inside `Scoped`, `orm.Model[T]()` queries made with `c`
run in the request's tenant transaction, filtered by its tenant.

### Inside a transaction

- A [time budget](/docs/orm/queries#time-budgets) works inside a transaction
  too; on Postgres it is set for the one statement and put back after it.
- After a schema change, Postgres can refuse a statement prepared before it.
  Outside a transaction the ORM runs the statement again; inside one it
  returns the error, because Postgres has already aborted the transaction.
- A context kept after its transaction finished fails with `orm.ErrClosed`.
- A transaction runs one statement at a time, on one goroutine. A statement
  started while another of its statements is still running — from a goroutine
  you handed the transaction's context — fails with `orm.ErrConcurrentTx`
  before anything is sent. Run that work one statement after another, or give
  each goroutine its own transaction or the connection.

## Ordering and pages

`Latest()` orders newest first, by `created_at`, and `Oldest()` oldest first.
Name another column if your table has none:

```go
orm.Model[models.Event]().Latest("starts_at")
```

`c.Page()` reads `?page` as a page number for `Paginate` and
`SimplePaginate`. It is 1 when the parameter is missing, malformed, zero or
negative, so an edited link shows the first page rather than an error.

## Rendering SQL

A query built with `orm.Model` doesn't know its database until it runs, and
the database decides the SQL. So `SQL()` returns nothing and `InsertSQL` and
the other `…SQL` methods return `orm.ErrNoConnection`. Bind the query to see
its SQL:

```go
text, args := orm.Model[models.Post]().On(db).Where(orm.Eq("id", 1)).SQL()
```

Or render it for the connection a context carries, with the error `SQL()`
leaves out:

```go
text, args, err := orm.SQLOf(c, orm.Model[models.Post]().Where(orm.Eq("id", 1)))
```

To put a query inside hand-written SQL, pass it to `Raw` or `Exec` as
`orm.Sub(q)` rather than splicing this text — see [a built query inside your
SQL](/docs/orm/raw-sql#a-built-query-inside-your-sql).

A subquery built with `orm.Model` and used inside another query is rendered
with that query's connection when it runs, so it joins the same transaction
and is filtered by the same tenant.

## Next steps

- [Queries](/docs/orm/queries) — everything a query can do.
- [Writes](/docs/orm/writes) — creating, updating, upserts, hooks and locks.
- [Testing](/docs/testing) — each test's scratch database.
