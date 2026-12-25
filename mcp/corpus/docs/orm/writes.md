---
title: Writes and Transactions
type: docs
prev: docs/orm/raw-sql
next: docs/orm/connections
weight: 52
sidebar:
  open: true
---

Reading is the common case; this page is the other direction — putting rows
into your database and changing the ones already there.

Four things happen here: **create** a row, **update** one, **upsert** (insert
it, or update it if it already exists), and **delete**. The last of those has
a twist worth reading about below, because deleting a row is often not what
you want.

## Creating and updating

```go
user := &User{Email: "ada@example.com"}
_, err := db.Model[User]().Create(ctx, user)
// user.ID is now populated

_, err = db.Model[User]().CreateBatch(ctx, []*User{a, b, c})

user.Email = "ada@lovelace.example"
_, err = db.Model[User]().Update(ctx, user)
```

A generated key is written back onto the entity after insert, using `RETURNING` where the dialect supports it and `LastInsertId` where it does not.

Code that handles models of many types without naming them — a seeder, an
importer, [test factories](/docs/testing#factories) — inserts with
`orm.Create(ctx, entity)`, which takes a pointer to any model held as `any`
and does what `orm.Model[T]().Create` does: the hooks run, the timestamps
and the tenant are stamped, and the generated key is written back, on the
transaction or connection `ctx` carries.

### One model, several tables

When several tables share one shape — a rule table per kind of rule, say — one model serves them all. `Table(name)` points the query at a table, and every read and write honours it: `Create`, `CreateBatch`, `CreateIf`, `Upsert`, `UpsertExpr`, `UpsertBatch`, `InsertIgnore`, `Update`, `Delete`, `Restore`, `UpdateAll`, `DeleteAll`, an `InsertSelect` target, and every read, locking reads included:

```go
rules := db.Model[Rule]().Table("page_rules")
_, err := rules.Create(ctx, &Rule{Name: "pricing", Pattern: "/pricing*"})
found, err := rules.Where(orm.Eq("name", "pricing")).First(ctx)
found.Pattern = "/pricing/*"
_, err = rules.Update(ctx, found)
```

`Table` renames the query's own rows and nothing they relate to. `With` loads each relation from the related model's own table — and a many-to-many relation through its declared pivot — matching on the keys of the rows the query read, whichever table they came from. A query reading from `FromSub` is read-only: an entity write on one returns an error, as `UpdateAll` and `DeleteAll` do.

### Bulk writes

```go
_, err := db.Model[User]().
    Where(orm.Lt("last_seen", cutoff)).
    UpdateAll(ctx, map[string]any{"active": false})

_, err = db.Model[Session]().Where(orm.Lt("expires_at", now)).DeleteAll(ctx)
```

Both **refuse to run without a predicate**, returning `orm.ErrUnsafeMutation`. An unfiltered `UPDATE` is almost always a mistake, so it has to be an explicit opt-in rather than a silent table rewrite.

Both honour `Limit` and `OrderBy`, so a large clean-up can be taken a piece at a time:

```go
// The 5,000 oldest sessions, and no more.
_, err := db.Model[Session]().
    Where(orm.Lt("expires_at", now)).
    OrderBy(orm.Asc("id")).
    Limit(5000).
    DeleteAll(ctx)

// Every expired session, 5,000 to a statement.
deleted, err := db.Model[Session]().Where(orm.Lt("expires_at", now)).DeleteInBatches(ctx, 5000)
```

Every expression reads the row as it was before the statement, on every database: in `{"n": orm.Expr("n + 1"), "status": orm.Expr("CASE WHEN n = 0 …")}` the `CASE` sees the old `n`. MySQL and MariaDB assign left to right, so there the ORM writes an assignment that reads another assigned column before it; two assignments that read each other — a swap — cannot be ordered that way and return an error on MySQL, where PostgreSQL and SQLite swap them. Split a swap into two statements, or go through a column that is not assigned. `UpdateSet` follows the same rule, so the order of its assignments never changes the result.

A value given as `orm.Expr` is written into the `SET` as SQL, with its own bound arguments, so an atomic increment needs no read first:

```go
_, err := db.Model[Article]().
    Where(orm.Eq("id", id)).
    UpdateAll(ctx, map[string]any{"views": orm.Expr("views + ?", 1)})
```

MySQL and MariaDB take `ORDER BY` and `LIMIT` on an `UPDATE` or `DELETE` themselves. PostgreSQL, SQLite and libSQL do not, so there the statement picks its rows by primary key — `WHERE id IN (SELECT id … ORDER BY … LIMIT 5000)` — and a model without a primary key cannot be limited. A `GroupBy`, `Having` or `Offset` on a bulk write is refused with an error rather than ignored.

A join narrows a bulk write to the rows that match it, and the joined table's columns can be used in the new values:

```go
_, err := db.Model[Order]().
    Join[Customer](orm.ColEq("customers.id", "orders.customer_id")).
    Where(orm.Eq("customers.region", "eu")).
    UpdateAll(ctx, map[string]any{"currency": orm.Expr("customers.currency")})
```

Each database spells this differently, and the ORM writes the right form for yours: `UPDATE … JOIN` and `DELETE … FROM … JOIN` on MySQL and MariaDB, `UPDATE … FROM` and `DELETE … USING` on PostgreSQL, and `UPDATE … FROM` with a delete by `rowid` on SQLite. A few combinations cannot be expressed and return an error instead: a `LeftJoin` on PostgreSQL, and in a SQLite update, and `OrderBy` or `Limit` on a joined write in MySQL. Set only the columns of the table you are updating.

`DeleteInBatches(ctx, size)` repeats `DeleteAll` with `Limit(size)` until a batch deletes fewer than `size` rows, and returns how many it deleted. Every batch is a statement of its own: on the connection each one commits as it goes, so no single statement holds locks on the whole set, and it stops between batches when `ctx` is cancelled. A soft-deletable model is soft-deleted, a batch at a time.

### Without a model

A bulk write needs no struct for the table it changes. Give `Model` an empty struct and name the table:

```go
deleted, err := db.Model[struct{}]().Table("sessions").
    Where(orm.Lt("last_seen_at", cutoff)).
    DeleteInBatches(ctx, 5000)
```

`Count`, `Exists`, `Pluck`, the aggregates, `UpdateAll`, `DeleteAll` and `DeleteInBatches` work on it. Anything that reads a row into the struct or writes one from it — `All`, `First`, `Paginate`, `Create` — returns an error saying so; reproject with `As[Row]()` to read. An empty struct has no tenant key and no soft-delete column, so neither filter is added: a tenant's rows are narrowed by your own `Where`. With a `Limit`, PostgreSQL, SQLite and libSQL pick the rows by the row's own address instead of a primary key — `(tableoid, ctid)` and `rowid` — and MySQL limits natively.

## Copying rows with a query

When the rows you want to insert already exist in another table — an archive, a snapshot, a fan-out to every member — you can copy them in one statement instead of reading them into Go first:

```go
_, err := orm.InsertSelect(ctx, tx.Model[Archive](), []string{"order_id", "total", "archived_at"},
    tx.Model[Order]().
        Select("id", "total").
        SelectExpr(orm.Expr("?", time.Now().UTC())).
        Where(orm.Lt("created_at", cutoff)),
    orm.OnConflictDoNothing("order_id"),
)
```

The query must select one value for each column you name, in the same order, so name them: a `Select("*")` source is refused, since the ORM cannot count what it expands to. Add `orm.OnConflictDoNothing(columns...)` to skip a row that collides with one already stored, or `orm.OnConflictUpdate(columns, update...)` to overwrite the named columns of the stored row instead.

On MySQL and MariaDB an `InsertSelect` with a conflict clause reads its rows from a derived table, and names each selected value after the column it fills there, so any number of `orm.Expr("?", …)` values can sit side by side.

Because the rows never pass through Go, no hooks run and `CreatedAt` is not filled in — select a timestamp as a value, as above, if the table needs one. Build both queries from the same handle or transaction.

## Upserts

```go
// Insert, or update the named columns when the row already exists
_, err := db.Model[User]().Upsert(ctx, user, []string{"email"}, "name", "updated_at")

// Insert, or leave the existing row alone
_, err = db.Model[User]().InsertIgnore(ctx, user, "email")
```

With no update columns named, every mapped column except the conflict columns and the generated key is overwritten.

The three databases spell this differently and the dialect hides it: `ON CONFLICT (...) DO UPDATE` on PostgreSQL and SQLite, `ON DUPLICATE KEY UPDATE` on MySQL. Two MySQL differences are worth knowing — it keys the conflict off *any* unique index rather than the columns you name, and it has no `DO NOTHING`, so `InsertIgnore` compiles to the conventional self-assignment no-op.

An upsert does not write a generated key back: the statement may update an existing row rather than insert one, so there is no new key to report.

To upsert many rows at once — a day's page views, say — use `UpsertBatch`. `orm.Inserted("views")` stands for the value the incoming row brought:

```go
_, err := db.Model[PageView]().UpsertBatch(ctx, views, []string{"day", "page"},
    map[string]orm.SQLExpr{
        "views":      orm.Inserted("views"),
        "updated_at": orm.Expr("?", time.Now().UTC()),
    })
```

Each database names the incoming row differently — `EXCLUDED.views` on PostgreSQL and SQLite, a row alias on MySQL, `VALUES(views)` on MariaDB — and `Inserted` writes the right one for yours. If two rows in one batch have the same conflict values, the last one is kept and the others dropped before the statement is sent, since PostgreSQL refuses to change one row twice in a statement — unless an assignment reads the stored row, when the batch is refused instead; see [Adding to what is stored](#adding-to-what-is-stored). With no assignments, a row that already exists is left as it is.

An assignment can be any `orm.Expr`, and a column named in it bare means the row already stored — so a counter of failures in a row is one statement, whatever the database:

```go
_, err := db.Model[IntegrationHealth]().UpsertExpr(ctx, health, []string{"integration_id"},
    map[string]orm.SQLExpr{
        "consecutive_failures": orm.Expr("consecutive_failures + 1"),
        "last_error":           orm.Inserted("last_error"),
    })
```

PostgreSQL and MySQL have both rows in scope there and would find `consecutive_failures` ambiguous, so the ORM writes it with its table — `"integration_health"."consecutive_failures" + 1` — on those two; SQLite reads it that way already. `orm.Inserted`, a name already qualified (`EXCLUDED.views`, `integration_health.views`), a string, and anything inside a parenthesised `SELECT` are left as written. The same goes for `UpsertBatch`'s assignments and for the `WHERE` of `UpsertExprWhere`.

### Adding to what is stored

A roll-up adds each incoming row's count to the stored one rather than replacing it. `orm.Added("hits")` is that assignment — the stored column plus the incoming value — for any number of rows in one statement:

```go
_, err := db.Model[PageHits]().UpsertBatch(ctx, rows, []string{"day", "page"},
    map[string]orm.SQLExpr{"hits": orm.Added("hits")})
```

It is written `"page_hits"."hits" + EXCLUDED."hits"` on PostgreSQL, `"hits" + EXCLUDED."hits"` on SQLite, `` `page_hits`.`hits` + `orm_new`.`hits` `` on MySQL and `` `page_hits`.`hits` + VALUES(`hits`) `` on MariaDB, and `UpsertExpr` takes it too. A stored `NULL` stays `NULL`, as SQL's `+` does, so give a counter column a default of `0`.

**Combine the rows that share a key before the call.** A batch collapses repeated conflict values into the last row, which is right when every assignment overwrites — it is what applying the rows one by one would leave. When an assignment reads the stored row it is not: two rows adding 1 and 2 to one key must add 3, and the collapsed batch would add 2. The ORM cannot merge them for you, since only you know that `hits` sums where another column keeps its last value. So when any assignment reads the stored row — `orm.Added`, or an expression naming one of the model's columns, such as `orm.Expr("hits + ?", 1)` — a batch with a repeated key is refused before anything is written, with an error that matches `orm.ErrDuplicateConflictKeys` and names the two rows' positions:

```go
totals := map[[2]string]*PageHits{}
for _, hit := range incoming {
    key := [2]string{hit.Day, hit.Page}
    if row, ok := totals[key]; ok {
        row.Hits += hit.Hits
        continue
    }
    row := *hit
    totals[key] = &row
}
rows := make([]*PageHits, 0, len(totals))
for _, row := range totals {
    rows = append(rows, row)
}
_, err := db.Model[PageHits]().UpsertBatch(ctx, rows, []string{"day", "page"},
    map[string]orm.SQLExpr{"hits": orm.Added("hits")})
```

Batches whose assignments only overwrite — `orm.Inserted`, a constant, or none — still collapse, the last row winning.

### Combining the incoming value with the stored one

`orm.Inserted` can stand in for a `?` in an `orm.Expr`, so one assignment reads both rows. Tracking an error by its fingerprint keeps a running count, the first and last time it was seen, and the latest message unless a report carries none:

```go
_, err := db.Model[ErrorGroup]().UpsertBatch(ctx, groups, []string{"fingerprint"},
    map[string]orm.SQLExpr{
        "count":      orm.Expr("count + ?", orm.Inserted("count")),
        "first_seen": orm.Expr("LEAST(first_seen, ?)", orm.Inserted("first_seen")),
        "last_seen":  orm.Expr("GREATEST(last_seen, ?)", orm.Inserted("last_seen")),
        "message":    orm.Expr("COALESCE(?, message)", orm.Inserted("message")),
    })
```

The bare columns are the stored row, as above, and `Inserted` is written in place rather than bound — `GREATEST(last_seen, ?)` becomes `GREATEST("error_groups"."last_seen", EXCLUDED."last_seen")` on PostgreSQL, `` GREATEST(`error_groups`.`last_seen`, `orm_new`.`last_seen`) `` on MySQL, `` GREATEST(`error_groups`.`last_seen`, VALUES(`last_seen`)) `` on MariaDB and `GREATEST(last_seen, EXCLUDED."last_seen")` on SQLite. SQLite has no `GREATEST` or `LEAST`; its `MAX` and `MIN` with two arguments do the same. Ordinary arguments can sit beside it and are bound as usual — `orm.Expr("score * ? + ? * ?", 2, orm.Inserted("score"), 3)` — and `orm.Added` works as an argument too, `orm.Expr("LEAST(?, ?)", orm.Added("count"), 1000)` capping a counter. `UpsertExpr` takes the same assignments. Any other expression as an argument is refused with an error, since it cannot be bound as a value; write it into the SQL instead.

These assignments read the stored row, so a batch repeating a fingerprint is refused as described above — combine the rows first. One that only reads the incoming row, such as `orm.Expr("COALESCE(?, 'unknown')", orm.Inserted("message"))`, overwrites, and its batches still collapse.

## Soft deletes

A model is soft-deletable when it has a nullable timestamp named `DeletedAt`, or any nullable timestamp tagged `orm:"softDelete"`:

```go
type Post struct {
    ID        int        `orm:"primaryKey;autoIncrement"`
    Title     string
    DeletedAt *time.Time            // or sql.NullTime
}
```

The column **must** be `*time.Time` or `sql.NullTime`. A bare `time.Time` is rejected at metadata time, because its zero value still writes a real timestamp and `deleted_at IS NULL` would then match no row at all — the failure mode would be an empty table rather than an error.

Reads exclude trashed rows by default, and so do `Count`, `Exists`, `Paginate`, `UpdateAll` and `DeleteAll`:

```go
db.Model[Post]().All(ctx)                 // visible rows only
db.Model[Post]().WithTrashed().All(ctx)   // everything
db.Model[Post]().OnlyTrashed().All(ctx)   // just the trashed

db.Model[Post]().Delete(ctx, &post)       // marks deleted_at
db.Model[Post]().Restore(ctx, &post)      // clears it
db.Model[Post]().ForceDelete(ctx, &post)  // really removes the row
```

`DeleteAll` soft-deletes. `ForceDeleteAll` removes rows, but still honours the default scope — combine it with `WithTrashed()` to purge everything.

Soft-deleted rows are also excluded from [relationships](/docs/orm/relationships) and from [joins](/docs/orm/queries#joining-a-soft-deletable-model), so "deleted" does not depend on how you reach the row. A joined write narrows to the joined model's visible rows the same way; `JoinWithTrashed` includes the trashed ones.

The filter belongs to the model whose table a query reads, never to a type that only shapes a result. `As[R]` keeps the source model's filter and takes none from `R`, `Raw[T]` applies none, and `FromSub` adds none for its row type — which rows a derived table holds, trashed or not, is its subquery's to say. A `DeletedAt` on such a type is a column like any other and is always read:

```go
type PostRow struct {
    ID        int
    Title     string
    DeletedAt *time.Time // read, not filtered on
}

everything := db.Model[Post]().WithTrashed().Select("id", "title", "deleted_at")
rows, err := db.Model[PostRow]().FromSub("t", everything).All(ctx) // trashed posts included, with their deleted_at
```

## Automatic timestamps

Fields named `CreatedAt` and `UpdatedAt` of a time type are maintained automatically, as is any field tagged `autoCreateTime` or `autoUpdateTime`. `CreatedAt` is only filled when unset, so a value you assign yourself — or one a `BeforeCreate` hook sets — survives. `UpdatedAt` is always refreshed on update.

Stamps are taken in **UTC**. A naive column stores no offset, so writing local time and reading it back returns a value shifted by the machine's zone offset.

The type check is deliberate: a model carrying its own `CreatedAt int64` keeps full manual control rather than having the ORM overwrite it.

## Hooks

Implement any of these on a model and the ORM calls them:

```go
func (u *User) BeforeCreate(ctx context.Context) error {
    hashed, err := utils.Bcrypt(u.Password)
    if err != nil {
        return err
    }
    u.Password = hashed
    return nil
}
```

`utils.Bcrypt` hashes at the cost `BCRYPT_ROUNDS` sets, 10 by default; see
[Hashing passwords](/docs/security/authentication#hashing-passwords).

A hook receives the context the query was made with. Make the query with a
request's context (`c`), a job's or a command's, and the hook
can read the application's configuration from it:

```go
func (u *User) BeforeCreate(ctx context.Context) error {
    // Your own settings, from internal/configs; app.ConfigFrom(ctx) is the
    // framework's app.Config.
    u.IsTester = configs.From(ctx).TestMode
    return nil
}
```

`configs.From` and `app.ConfigFrom` panic on a context that carries no
application, such as `context.Background()`, so a hook run from the wrong
context fails at once rather than taking a default. If the hook can be called
without one, use `app.LookupFrom[*configs.Settings](ctx)`, which reports
absence instead.

`BeforeCreate`, `AfterCreate`, `BeforeUpdate`, `AfterUpdate`, `BeforeDelete`, `AfterDelete`. The order is:

```
BeforeCreate / BeforeUpdate / BeforeDelete
SQL statement
AfterCreate / AfterUpdate / AfterDelete
transaction commit
AfterCommit callbacks
```

An after-statement hook error is returned to the caller, and rolls back when inside `DB.Transaction`. After-commit callbacks run only once the commit has succeeded and cannot roll it back.

## Observing every write

Hooks are per model and per operation. When something needs to see *all* of
them — keeping a search index fed, invalidating a cache — register an observer
on the handle:

```go
db.Observe(func(ctx context.Context, c orm.Change) {
    switch m := c.Entity.(type) {
    case *Post:
        if c.Op == orm.ChangeDelete {
            unindex(ctx, m)
            return
        }
        reindex(ctx, m)
    }
})
```

`Change` carries `Op` (`ChangeCreate`, `ChangeUpdate`, `ChangeDelete`),
`Entity` as the pointer the caller passed, and `Table` after any `Table()`
override. A soft delete is `ChangeDelete`, not `ChangeUpdate`: it is an
`UPDATE` statement, but what it means to a search index or a feed is that the
row is gone.

**Inside a transaction it fires after the commit**, and that is the whole
point of it. A change raised through `db.Model[T]()` fires immediately; one
raised through `tx.Model[T]()` is held until the commit succeeds and discarded
by a rollback. Nothing the caller writes makes the difference — the handle
does. GORM's callbacks and Bun's query hooks both fire *inside* the
transaction, which means announcing a row before anything else can see it, and
announcing rows that a rollback then removes.

Observers are additive and cannot be removed, so registration is a boot-time
act. Two things an observer must not be:

- **The place a counter is incremented.** Two concurrent observers both read 41
  and both write 42, and the lost vote is silent and permanent. That is what a
  database trigger or `SET c = c + 1` is for.
- **Slow.** An observer runs on the goroutine that did the write, so anything
  expensive is paid by the request. Hand off to a queue.

A panicking observer does not take the write down; each runs under `recover()`.

`UpdateAll` and `DeleteAll` observe nothing, deliberately: there is no entity
to report and the matched set is unknown without a `RETURNING` or a pre-`SELECT`
that would change the statement's cost and lock footprint. A reindex after a
bulk write is yours to trigger.

## Transactions

In application code, `orm.Transaction(c, func(ctx context.Context) error {…})`
needs no `tx` parameter: every `orm.Model[T]()` query made with its `ctx` joins
it, and a nested one is a savepoint. See
[Connections and transactions](/docs/orm/connections#transactions).

With a handle, `db.Transaction` passes the transaction to your function:

```go
err := db.Transaction(ctx, func(tx *orm.Tx) error {
    if _, err := tx.Model[User]().Create(ctx, user); err != nil {
        return err
    }
    if _, err := tx.Model[Post]().Create(ctx, post); err != nil {
        return err   // rolls back
    }
    return tx.AfterCommit(func(context.Context) error {
        return mailer.Send(user.Email)
    })
})
```

It commits when the callback returns nil, rolls back on error, and recovers from a panic by rolling back before re-panicking.

A transaction is **not** bound to one entity type, so a single unit of work spans as many models as it needs.

`DB.Begin` (and `DB.BeginTx` for isolation levels) returns a `*Tx` the caller must finish itself, for code that has to hand the handle around.

### Savepoints

```go
err := db.Transaction(ctx, func(tx *orm.Tx) error {
    if _, err := tx.Model[Order]().Create(ctx, order); err != nil {
        return err
    }
    if err := tx.Savepoint(ctx, "after_order"); err != nil {
        return err
    }
    if _, err := tx.Model[Shipment]().Create(ctx, shipment); err != nil {
        return tx.RollbackTo(ctx, "after_order")   // keep the order
    }
    return tx.ReleaseSavepoint(ctx, "after_order")
})
```

Savepoint names cannot be bound as parameters, so they are validated as plain identifiers; anything else returns `orm.ErrInvalidIdentifier`.

### Locking rows

A read inside a transaction can lock the rows it returns until the
transaction ends — to claim work no other worker has, or to count what is
taken before adding to it:

```go
err := db.Transaction(ctx, func(tx *orm.Tx) error {
    // The next three jobs nobody else holds.
    jobs, err := tx.Model[Job]().
        Where(orm.Eq("status", "queued")).
        OrderBy(orm.Asc("id")).
        Limit(3).
        ForUpdate().SkipLocked().
        All(ctx)
    if err != nil {
        return err
    }

    // The seats already sold, held until this sale commits.
    sold, err := tx.Model[Seat]().Where(orm.Eq("event_id", eventID)).ForUpdate().Count(ctx)
    // ...
})
```

`ForUpdate()` locks the rows exclusively. `ForShare()` lets other
transactions read and share-lock them but not change them. `SkipLocked()`
leaves out rows another transaction holds, and `NoWait()` fails at once
instead of waiting; both modify a lock, in either order, and are refused
without one. `ForUpdateOf("orders")` and `ForShareOf(...)` lock only the named
tables' rows in a joined query.

Every reading terminal takes a lock: `All`, `First`, `Find`, `Pluck`,
`Exists`, `Paginate`, `Count` and the other aggregates. An aggregate locks its
rows in a derived table, `SELECT COUNT(*) FROM (SELECT 1 … FOR UPDATE)`,
because PostgreSQL refuses `FOR UPDATE` beside an aggregate.

A locking read **refuses to run outside a transaction** and returns
`orm.ErrLockOutsideTransaction`. On the connection, every statement is its own
transaction, so the lock would be released before your code could act on what
it read.

| | PostgreSQL | MySQL 8 | MariaDB | SQLite, libSQL |
| --- | --- | --- | --- | --- |
| `ForUpdate` | `FOR UPDATE` | `FOR UPDATE` | `FOR UPDATE` | refused |
| `ForShare` | `FOR SHARE` | `FOR SHARE` | `LOCK IN SHARE MODE` | refused |
| `NoWait` | `NOWAIT` | `NOWAIT` | `NOWAIT`, 10.3 and later | — |
| `SkipLocked` | `SKIP LOCKED` | `SKIP LOCKED` | `SKIP LOCKED`, 10.6 and later | — |
| `ForUpdateOf` | `OF "orders"` | ``OF `orders` `` | refused | — |

PostgreSQL cannot lock the nullable side of an outer join, so a `LeftJoin`
that locks must name its tables with `ForUpdateOf` or `ForShareOf`; the ORM
tells you before the statement is sent. For MariaDB, set `DB_DRIVER=mariadb`:
the connector then uses `orm.MariaDB()`, MySQL's SQL with MariaDB's locking
clause. The connector asks the server at boot, and refuses to start on a
MariaDB server with `DB_DRIVER=mysql`, or a MySQL one with `mariadb`. SQLite
has no row locks — a write locks the whole database — so a lock there returns
`orm.ErrUnsupported` rather than being quietly dropped.

## Errors

Driver errors are normalised into typed constraint errors:

```go
if orm.IsUniqueViolation(err) {
    return c.ValidationError(shared.ValidationErrors{"email": {"Already taken"}})
}

var constraint *orm.ConstraintError
if errors.As(err, &constraint) {
    log.Println(constraint.Kind, constraint.Table, constraint.Columns)
}
```

`IsUniqueViolation`, `IsForeignKeyViolation`, `IsNotNullViolation`, `IsCheckViolation`. The original driver error stays reachable through `errors.As`.

Sentinels: `ErrNotFound`, `ErrClosed`, `ErrUnsafeMutation`, `ErrUnsupported`, `ErrNoRowsAffected`, `ErrConstraint`, `ErrInvalidIdentifier`.

## Query logging

```go
db := orm.Open(sqlDB, orm.Postgres(), orm.WithSlogLogger(slog.Default()))

// or handle the events yourself
db = orm.Open(sqlDB, orm.Postgres(), orm.WithLogger(
    func(ctx context.Context, e orm.QueryEvent) {
        if e.Duration > 100*time.Millisecond {
            log.Printf("slow: %s", e)
        }
    }))
```

Every statement is reported, including the extra queries eager loading issues — usually the ones worth seeing. `QueryEvent` carries the SQL, bound arguments, duration, error, and rows affected; the last is `-1` for a read, since rows are counted as they are scanned.

The logger is called synchronously on the query path, so hand off to a channel if the work is expensive. With no logger installed nothing is wrapped.

## Next steps

- [Relationships](/docs/orm/relationships) — writing through an association.
- [Migrations](/docs/migrations/) — creating the tables these writes expect.
- [Request debugging](/docs/observe/) — seeing the statements a write actually
  ran.
