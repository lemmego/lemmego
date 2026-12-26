## When to use this skill

When writing a query, a relationship or an association write with the Lemmego
ORM. The ORM is standalone and built directly on `database/sql`; `gpaorm` is
the adapter that exposes it through GPA.

## The connection comes from the context

In application code, start queries with `orm.Model[T]()` and pass the request's
`c` (or a job's or command's `ctx`) to the terminal. The query runs on the
connection, replica or transaction that context carries; the ORM connector puts
the default connection into every request, job, command, scheduled job and
apptest context at boot, at no per-request cost:

    posts, err := orm.Model[models.Post]().Where(orm.Eq("published", true)).Latest().Paginate(c, c.Page(), 15)
    post, err  := orm.FromRoute[models.Post](c, "id")   // malformed or missing key -> ErrNotFound -> 404

It is the same `*orm.Query[T]` as `db.Model[T]()`; only where it runs
differs. `db.Model[T]()` keeps its own connection and ignores the context.
`orm.Raw[T](sql, args...)`, `orm.Exec(ctx, sql, args...)` and
`orm.Relation[P, C](&parent, "Name")` resolve the same way.

- **No connection in the context** (`context.Background()`, a goroutine of your
  own) fails with `orm.ErrNoConnection`. Never pass `context.Background()` to a
  query; pass `c`, or `orm.WithConnection(ctx, db)`.
- **Switching:** `orm.UseConnection(c, conn)` for the rest of the request (a
  middleware), `orm.WithConnection(ctx, conn)` for a block, `.On(conn)` for one
  query. Switching drops the old connection's replica and transaction.
- **Replica:** `orm.UseReplica(c, r)` / `orm.WithReplica(ctx, r)`. Reads that
  take no lock go there; writes, `ForUpdate`/`ForShare`, `Raw` and `Exec` go
  to the primary; inside a transaction everything runs in it.
- **`SQL()` of an unbound query is empty** and the `…SQL` methods return
  `ErrNoConnection`: the dialect decides the SQL. Use `.On(db).SQL()`.
- Subqueries built with `orm.Model` inside another query are rendered with
  that query's connection, transaction and tenant when it runs.

Repositories still hold the queries worth a name, and take the context too,
so they need no handle: `lemmego gen repo Post` scaffolds one once, into
`internal/repos/post/` (`post.Post().Find(c, id)`); it is never overwritten.

## Transactions need no tx parameter

    err := orm.Transaction(c, func(ctx context.Context) error {
        if _, err := orm.Model[models.Order]().Create(ctx, &order); err != nil {
            return err
        }
        return repos.Stock().Decrement(ctx, order.SKU)   // joins the transaction
    })

Every query made with **the `ctx` the function receives** joins it. Called
with the request's `c`, it also switches `c` to the transaction while the
function runs, so a query made with the captured `c` joins too; `c` is put
back before the commit or rollback (error and panic included). Called with
any other context (`a.Ctx()`, a job's ctx, a derived context), only the `ctx`
the function receives joins. It commits on nil and rolls back on an error or
a panic. A nested `orm.Transaction` is a
**savepoint**: an inner error undoes only the inner work, the outer
transaction still commits, and observers and `AfterCommit` callbacks from the
rolled-back savepoint are dropped. `orm.TxFrom(ctx)` returns the `*orm.Tx`
(for `AfterCommit`). A transaction ctx — and `c` while the function runs —
belongs to one goroutine.

`db.Transaction(ctx, func(tx *orm.Tx) error)` still works; code inside it that
takes only a context needs `orm.WithTx(ctx, tx)` to join it (`orm.UseTx(c, tx)`
for the rest of a request, returning a restore func). Tenancy's `Scoped` does
this, so `orm.Model[T]()` with `c` inside a tenant request runs in the tenant
transaction, tenant-scoped models filtered and stamped.

## Query entry points are generic methods on the handle

Go allows methods to declare their own type parameters, so the entry points are
receiver-oriented:

    users, err := db.Model[User]().
        Where(orm.Eq("active", true)).
        With("Posts.Comments").
        OrderBy(orm.Desc("created_at")).
        Limit(20).
        All(ctx)

`db.Model[T]()`, `tx.Model[T]()`, `db.Raw[T]()`, `tx.Raw[T]()` — and, with
no handle, `orm.Model[T]()` and `orm.Raw[T]()`. `Latest()` / `Oldest()` order
by `created_at` (or a named column).

Generic methods carry the cases where the *result* type changes:

    emails, err := db.Model[User]().Pluck[string](ctx, "email_address")
    total, err  := db.Model[Order]().Sum[int64](ctx, "cents")
    rows, err   := db.Model[User]().Join[Post](on).Select("users.email_address", "posts.title").As[UserPostRow]().All(ctx)

`As[R]()` returns an `*orm.Projection[R]`, not a `Query[R]` — a helper that
builds a projection returns `*orm.Projection[R]`. It has `Where`, `Select`,
`SelectExpr`, `OrderBy`, `Latest`, `Oldest`, `GroupBy`, `Having`, `Limit`,
`Offset`, `ForUpdate`, `ForShare`, `All`, `First`, `Paginate`, `Count`,
`Exists` and `SQL`; put anything else (a join, `With`, `Distinct`, a
subquery use) on the query before `As`. A projection cannot be passed where a
`*orm.Query` is taken (`InQuery`, `Sub`, `FromSub`).

A self-join needs aliases: `Alias("c")` on the query, `JoinAs[U]("p", on)` or
`JoinTableAs(table, "p", on)` on the join; the tenant filter follows the
alias. Over a join, `As[R]` needs its columns named: with no `Select` it reads every
field of `R` from the base table, so a field from the joined table fails as an
unknown column.

**The consequence to know:** a generic method can never satisfy an interface.
`DB` and `Tx` are therefore concrete types with duplicated entry points and
**no shared `Querier` interface**. Do not try to write a function that accepts
"either a DB or a Tx" through an interface — it cannot exist. Pass the concrete
type, or take `*orm.Tx` and have the caller open the transaction.

Every builder method returns a copy, so a partially built query can be shared
and branched without aliasing.

One model can serve several tables of one shape: `db.Model[Rule]().Table("page_rules")`
reads and writes `page_rules` in every terminal — `Create`, `CreateBatch`,
the upserts, `Update`, `Delete`, the reads and the bulk writes. Do not
declare a model per table. `With` still loads relations from the related
model's own table.

## Relationships are declared in tags, naming the field

    type User struct {
        ID    int    `orm:"primaryKey;autoIncrement"`
        Posts []Post `orm:"hasMany:UserID"`
    }

`hasOne`, `hasMany`, `belongsTo`, `many2many`. `With` eager-loads at one query
per relation level using batched `WHERE fk IN (...)` lookups rather than joins;
a many-to-many costs two per level.

**`With` appends only the soft-delete predicate** — no `ORDER BY`, no `LIMIT`,
no pivot columns. If you need an ordered or limited relation, load it yourself.

## Association writes take the handle as the receiver

    db.Relation[User, Post](&user, "Posts").Add(ctx, &post)
    db.Relation[Article, Tag](&article, "Tags").Sync(ctx, &goTag, &sqlTag)

Models stay plain structs and never hold a connection, because a model holding
one cannot be safely serialised, copied between goroutines, or built in a test.

## Soft deletes and timestamps

A **nullable** `DeletedAt` (`*time.Time` or `sql.NullTime`), or any nullable
timestamp tagged `orm:"softDelete"`, makes a model soft-deletable. Reads,
counts, pagination and bulk mutations exclude trashed rows unless
`WithTrashed()` or `OnlyTrashed()`.

A join to a soft-deletable model excludes its trashed rows too, in the join's
`ON` — so a `LeftJoin` keeps the base row with `NULL`s. To match them, as for
a comment by a since-deleted user, use `LeftJoinWithTrashed[User](on)` (or
`JoinWithTrashed`, `JoinAsWithTrashed`, `LeftJoinAsWithTrashed`), not
`JoinTableAs("users", …)`: the query's `WithTrashed()` does not reach joins.

**The filter is the table's model's, never a result shape's.** `As[R]` keeps
the source model's and takes none from `R`, `Raw[T]` applies none, and
`FromSub` adds none for its row type — put `WithTrashed` on the subquery. A
`DeletedAt` on a projection is a column, always read.

**A bare `time.Time` is rejected at metadata time**, deliberately: its zero
value writes a real timestamp, so `IS NULL` would match nothing and silently
hide the whole table.

`CreatedAt` and `UpdatedAt` of a time type are maintained automatically, in
UTC. `CreatedAt` is only filled when unset, so explicit and hook-assigned
values survive. UTC matters because a naive column stores no offset.

## A statement can have a time budget

    db.Model[Event]().Where(f).MaxExecutionTime(2 * time.Second).All(ctx)

Enforced on the server: MySQL's hint (SELECT only — a budgeted UpdateAll is
refused), MariaDB's SET STATEMENT, PostgreSQL's statement_timeout in a
transaction, else the context deadline. The error matches
`orm.ErrStatementTimeout`.

## String arguments are column names only

`Eq`/`Gt`/…, `Select`, `GroupBy`, `Asc`/`Desc`, `Pluck`, `Sum`… and
`UpdateAll` keys take a column (`email`, `users.email`) and quote it;
anything else is `ErrInvalidIdentifier`. Write expressions explicitly:
`orm.RawPredicate("COUNT(*) > ?", 5)` in `Having`, `SelectExpr(orm.Expr(…))`,
`GroupByExpr(orm.Expr(…))`, `orm.RawOrdering(…)`. `Select("a AS b")`,
`Select("*")` and `Select("users.*")` are fine; a star is `Select`'s alone.

## Raw SQL: `?` on every database

Write `?` placeholders in `Raw`, `Exec`, `RawPredicate`, `Expr`,
`RawOrdering` whatever the database; the ORM numbers them for PostgreSQL
(`$1`, `$2`) just before sending. Never write `$1` for portability's sake.

    orm.Raw[Stat]("SELECT user_id, COUNT(*) AS total FROM posts WHERE published = ? GROUP BY user_id", true).All(c)
    orm.Exec(c, "UPDATE posts SET published = ? WHERE id IN (?)", false, orm.InList(ids))
    orm.Raw[Doc]("SELECT id FROM docs WHERE data ?? 'key' AND owner_id = ?", owner)   // jsonb ? is ??

- A `?` inside `'…'`, `"…"`, `` `…` ``, `$$…$$`, `E'…'` or a comment is text.
- A literal `?` — PostgreSQL's jsonb `?`, `?|`, `?&` — is written `??`, `??|`,
  `??&`. A single one is a placeholder and the statement fails.
- `?` count ≠ argument count → `orm.ErrArgumentCount`, before the driver.
  `$1` and `?` mixed → `orm.ErrMixedPlaceholders`. `$1`-only SQL is sent as is.
- `orm.InList(slice)` is the only way to expand `IN (?)`; a bare slice is one
  value (a Postgres array, for `= ANY(?)`). Empty list → `IN (NULL)`, no rows;
  under `NOT IN` → `orm.ErrEmptyNotIn`, so guard with `if len(ids) > 0`.
- `orm.Verbatim(sql)` sends a statement untouched. `db.Rebind(dialect, sql,
  args...)` applies the same rules to SQL run on a `db.Connection`'s pool.

## Subqueries compose

    db.Model[User]().Where(orm.InQuery("id", db.Model[Order]().Select("user_id")))
    db.Model[User]().Where(orm.ExistsQuery(db.Model[Order]().Where(orm.ColEq("orders.user_id", "users.id"))))
    db.Model[User]().SelectExpr(orm.Sub(countQuery).As("orders"))
    db.Model[Row]().FromSub("t", grouped)

`InQuery`/`NotInQuery`/`ExistsQuery`/`NotExistsQuery` are predicates, `Sub`
is a value for `SelectExpr` or `UpdateAll`, `FromSub` a derived table.
Placeholders are numbered for you. MySQL's LIMIT-in-IN and own-table
restrictions are rewritten; an `ExistsQuery` of the table being updated is
refused there.

## Upsert many rows with UpsertBatch

    q.UpsertBatch(ctx, rows, []string{"day", "page"}, map[string]orm.SQLExpr{"views": orm.Inserted("views")})

`orm.Inserted` is the proposed row's value in each dialect's spelling — not
`VALUES()` on MySQL, which is deprecated. Duplicate conflict keys in one
batch are collapsed, last wins, because Postgres refuses them.

`orm.Added("hits")` accumulates — the stored value plus the proposed one —
for counters and roll-ups. A batch repeating a conflict key is refused with
`orm.ErrDuplicateConflictKeys` whenever an assignment reads the stored row
(`Added`, or an `Expr` naming a column), since collapsing would drop all but
one row's contribution: sum the rows per key before the call.

A bare column in an upsert expression is the stored row's on every database:
write `orm.Expr("consecutive_failures + 1")`, not
`integration_health.consecutive_failures + 1` — the ORM adds the table on
Postgres and MySQL, where both rows are in scope. `orm.Inserted("col")` is
the incoming value, and is an `Expr` argument written in place rather than
bound, so the two combine:
`orm.Expr("GREATEST(last_seen, ?)", orm.Inserted("last_seen"))`,
`orm.Expr("COALESCE(?, message)", orm.Inserted("message"))`. SQLite has no
`GREATEST`/`LEAST`; its two-argument `MAX`/`MIN` are the same thing.

## Copy rows with InsertSelect

    orm.InsertSelect(ctx, tx.Model[Archive](), []string{"order_id", "total"},
        tx.Model[Order]().Select("id", "total").Where(orm.Lt("created_at", cutoff)),
        orm.OnConflictDoNothing("order_id"))

One INSERT … SELECT; the source selects one value per column. No hooks or
automatic timestamps run, so select a timestamp as a value if one is needed.

## Bulk writes take a limit

`UpdateAll` and `DeleteAll` honour `Limit` and `OrderBy` — natively on MySQL,
by primary key elsewhere — and refuse a `GroupBy` or `Offset` rather than
dropping it. A join is compiled per dialect (`UPDATE … JOIN` on MySQL,
`UPDATE … FROM`/`DELETE … USING` on PostgreSQL, rowid on a SQLite delete);
PostgreSQL and SQLite updates take inner joins only, and MySQL cannot limit a
joined write. To clear a large set without one long statement, use
`DeleteInBatches(ctx, 5000)`, which deletes a batch per statement until one
comes back short.

## Row locks need a transaction

    tx.Model[Job]().Where(orm.Eq("status", "queued")).Limit(3).ForUpdate().SkipLocked().All(ctx)
    tx.Model[Seat]().Where(orm.Eq("event_id", id)).ForUpdate().Count(ctx)

`ForUpdate`, `ForShare`, `ForUpdateOf(tables...)`, with `SkipLocked` or
`NoWait`, on every reading terminal including the aggregates. On the
connection rather than a `*orm.Tx` (or an `orm.Transaction` ctx) it returns `ErrLockOutsideTransaction`,
because the lock would end with the statement. SQLite and libSQL return
`ErrUnsupported`; a PostgreSQL `LeftJoin` must name its tables with
`ForUpdateOf`; MariaDB needs `DB_DRIVER=mariadb`.

## Atomic increment is UpdateAll with orm.Expr

    db.Model[Article]().Where(orm.Eq("id", id)).
        UpdateAll(ctx, map[string]any{"views": orm.Expr("views + ?", 1)})

An `orm.Expr` value is written into the `SET` as SQL with its own arguments,
so `col = col + 1` needs no read first and no raw SQL.

## Two things the ORM does not do

Do not spend time looking for these; write raw SQL and move on:

- **Keyset pagination.** `Paginate` is offset-based, so a cursor is
  hand-rolled raw SQL at the call site.
- **Ordered eager loading** — see `With` above.

## Naming

Table names use snake_case plus pluralisation, matching `/cli` and
`/migration`, so `Category` resolves to `categories` and agrees with a
generated migration. `TableName() string` overrides. An `orm:` tag is preferred
with `db:"..."` honoured as a fallback, so CLI-generated models map without
edits.

## Field descriptors

    go run lemmego.org/orm/cmd/ormgen ./internal/models

That generates typed field descriptors, so `UserFields.Active.Eq(true)`
replaces `orm.Eq("active", true)` and a renamed column is a compile error.
`UpdateSet(ctx, UserFields.Active.Set(false))` is the typed `UpdateAll`. Both
produce a `Predicate`, so there is one `Where` signature.

## A missing row is a 404

`Find` and `First` return `orm.ErrNotFound` when nothing matches. A handler can
return it as it is or wrapped with `%w`: the framework answers it as
`app.ErrNotFound`, through the application's 404 handler. Check for it with
`errors.Is` only when not-found means something else in that handler.

## Prepared statements are kept per pool

A query with arguments runs on a statement prepared once per connection and
kept. On MySQL, MariaDB, SQLite and libSQL the ORM keeps them, at most
`DB_STATEMENT_CACHE_SIZE` (64) per pool; behind a pooler that does not keep
prepared statements set `DB_STATEMENT_CACHE=false`. On Postgres pgx keeps them
itself and those two variables are refused — set on a Postgres connection,
`config:check` and the boot fail; behind PgBouncer in transaction mode before
1.21, or with `max_prepared_statements = 0`, add `default_query_exec_mode=exec`
to `DB_PARAMS` instead. A table altered by another process can fail a
transaction once on Postgres ("cached plan must not change result type") —
outside a transaction the query is run again.

## Check first

`search-docs` section `orm`, and `module-api` on `orm` for signatures.
`orm/ARCHITECTURE.md` and the README are the authoritative specs.
