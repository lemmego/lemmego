## When to use this skill

When writing a query, a relationship or an association write with the Lemmego
ORM. The ORM is standalone and built directly on `database/sql`; `gpaorm` is
the adapter that exposes it through GPA.

## Query entry points are generic methods on the handle

Go allows methods to declare their own type parameters, so the entry points are
receiver-oriented:

    users, err := db.Model[User]().
        Where(orm.Eq("active", true)).
        With("Posts.Comments").
        OrderBy(orm.Desc("created_at")).
        Limit(20).
        All(ctx)

`db.Model[T]()`, `tx.Model[T]()`, `db.Raw[T]()`, `tx.Raw[T]()`.

Generic methods carry the cases where the *result* type changes:

    emails, err := db.Model[User]().Pluck[string](ctx, "email_address")
    total, err  := db.Model[Order]().Sum[int64](ctx, "cents")
    rows, err   := db.Model[User]().Join[Post](on).Select("users.email_address", "posts.title").As[UserPostRow]().All(ctx)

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
connection rather than a `*orm.Tx` it returns `ErrLockOutsideTransaction`,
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
