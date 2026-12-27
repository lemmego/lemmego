# Lemmego ORM

An independent SQL persistence module built directly on `database/sql`.

**It stands alone.** Its only dependencies are `database/sql`, two small
naming libraries (`go-pluralize`, `strcase`) — shared with the CLI and
migration modules so that table names agree — and `lemmego.org/ctxkey`, a
leaf package declaring the one context key type a request answers in constant
time. Nothing here needs GPA, a connector, or the framework:

```go
db := orm.Open(sqlDB, orm.Postgres())
```

is the whole setup. Two optional modules build on it, and neither is required:
[`gpaorm`](https://lemmego.org/gpa/adapters/orm) exposes it through the GPA contracts, and
[`ormconnector`](https://lemmego.org/connectors/orm) wires it into the application lifecycle. The
dependency direction is one-way — they import the ORM, never the reverse.

## Quick start

```go
type User struct {
    ID        int       `orm:"primaryKey;autoIncrement"`
    Email     string    `orm:"column:email_address"`
    CreatedAt time.Time
    Posts     []Post    `orm:"hasMany:UserID"`
}

sqlDB, _ := sql.Open("sqlite3", "app.db")
db := orm.Open(sqlDB, orm.SQLite())

users, err := db.Model[User]().
    Where(orm.Eq("active", true)).
    With("Posts").
    OrderBy(orm.Desc("created_at")).
    Limit(20).
    All(ctx)
```

## The connection in the context

`orm.Model[T]()` is the same `*Query[T]` bound to no connection: each terminal
method runs it on the transaction, replica or connection the context it is
given carries. `db.Model[T]()` keeps its own connection and ignores the
context.

```go
ctx := orm.WithConnection(context.Background(), db) // ormconnector does this for every app context
posts, err := orm.Model[Post]().Where(orm.Eq("published", true)).Latest().All(ctx)

err = orm.Transaction(ctx, func(ctx context.Context) error {
    _, err := orm.Model[Post]().Create(ctx, &post) // joins the transaction
    return err
})
```

| Need | Use |
|---|---|
| A query with no handle | `orm.Model[T]()`, `orm.Raw[T](sql, args...)`, `orm.Exec(ctx, sql, args...)`, `orm.Relation[P, C](&p, "Name")` |
| Switch for a request / a block / a query | `orm.UseConnection(c, conn)` / `orm.WithConnection(ctx, conn)` / `.On(conn)` |
| A read replica | `orm.UseReplica(c, r)`, `orm.WithReplica(ctx, r)` — reads without a lock go there; writes, locking reads, `Raw` and `Exec` go to the primary; a transaction takes everything |
| A transaction with no tx parameter | `orm.Transaction(ctx, fn)`; called with a request's `c`, `c` joins it too while `fn` runs; nested, a savepoint (an inner failure undoes only the inner work; its observed changes and `AfterCommit` callbacks are dropped) |
| An explicit transaction in a context | `orm.WithTx(ctx, tx)`, `orm.UseTx(c, tx)`, and `orm.TxFrom(ctx)` back |
| A record named by a route | `orm.FromRoute[T](c, "id")` — the key read as its own type; malformed or missing is `ErrNotFound` |
| A default for every context | `p.SetContextValue(orm.ContextEntry(db))` in a provider (ormconnector does it) |

A context with no connection fails with `ErrNoConnection`; a context kept past
its transaction with `ErrClosed`. The `…SQL` methods of an unbound query return
`ErrNoConnection` and `SQL()` is empty — the dialect decides the SQL; bind with
`.On(db)` first. A subquery built with `orm.Model` is rendered with the
connection of the query it is part of when that runs. Inside an ambient
transaction the stale-statement retry does not run, as inside an explicit one,
and a statement budget uses the transaction's setting.

## Queries

`Model[T]` and `Raw[T]` are generic methods on both `DB` and `Tx`, so a
transaction is a drop-in replacement for the connection:

```go
db.Model[User]()                    tx.Model[User]()
db.Raw[Report](query, args...)      tx.Raw[Report](query, args...)
```

Builder methods return copies, so a partially built query can be shared and
branched without aliasing.

### Raw SQL

Hand-written SQL — `Raw`, `Exec`, `RawPredicate`, `Expr`, `RawOrdering` — uses
`?` placeholders on every database. On PostgreSQL each `?` is numbered (`$1`,
`$2`, …) just before the statement is sent, by `lemmego.org/db/sqlbind`; a `?`
inside a string, a quoted name or a comment is left alone, and `??` is a
literal `?` for the jsonb operators (`??`, `??|`, `??&`):

```go
rows, err := db.Raw[Stat]("SELECT user_id, COUNT(*) AS total FROM posts WHERE published = ? GROUP BY user_id", true).All(ctx)
_, err = db.Exec(ctx, "UPDATE posts SET published = ? WHERE id IN (?)", false, orm.InList(ids))
docs, err := db.Raw[Doc]("SELECT id FROM docs WHERE data ?? 'key' AND owner_id = ?", owner).All(ctx)
```

| Rule | Behaviour |
|---|---|
| `?` and arguments differ in number | `ErrArgumentCount`, before the driver |
| `$1…` and no bare `?` | sent as written (`??` apart) |
| `$1` and `?` in one statement | `ErrMixedPlaceholders` |
| `orm.InList(values)` | its `?` becomes one placeholder per value; empty is `NULL`, and under `NOT IN` is `ErrEmptyNotIn` |
| a bare slice argument | one value — a PostgreSQL array, for `= ANY(?)` |
| `orm.Verbatim(sql)` | sent exactly as written |
| `orm.Sub(q)`, `orm.SubProjection(p)` | the query's `SELECT` in place of its `?` — write the parentheses, `IN (?)`, `JOIN (?) x` — rendered on the statement's connection or transaction, with its tenant; its arguments bound where it stands, `$N` numbered on through it |

`orm.SQLOf(ctx, q)` renders an `orm.Model[T]()` query for the context's
connection, as `SQL()` renders one already bound with `.On(conn)`.

Each statement's rewrite is remembered by its text (up to 4096 per dialect),
so a repeated statement costs one map read and no allocation.

`DB.Transaction` is the normal way to run a transaction: it commits, rolls back
and recovers from panics. `DB.Begin` (and `DB.BeginTx` for isolation levels)
returns a `*Tx` the caller must finish itself, for code that has to hand the
handle around.

| Category | Methods |
|---|---|
| Filter | `Where`, `Having`, `GroupBy`, `Distinct`, `Scope` |
| Shape | `Select`, `OrderBy`, `Latest`, `Oldest`, `Limit`, `Offset`, `Table` |
| Join | `Join[U]`, `LeftJoin[U]`, `JoinWithTrashed[U]`, `LeftJoinWithTrashed[U]`, `JoinTable`, `LeftJoinTable` |
| Read | `All`, `First`, `Find`, `Count`, `Exists`, `Paginate` |
| Lock | `ForUpdate`, `ForShare`, `ForUpdateOf`, `ForShareOf`, `SkipLocked`, `NoWait` |
| Transaction | `DB.Transaction`, `DB.Begin`, `DB.BeginTx`, `orm.Transaction` |
| Typed read | `Pluck[V]`, `As[R]`, `Sum[V]`, `Avg[V]`, `Min[V]`, `Max[V]` |
| Write | `Create`, `CreateBatch`, `Update`, `Delete`, `UpdateAll`, `DeleteAll`, `DeleteInBatches` |
| Upsert | `Upsert`, `InsertIgnore` |
| Soft delete | `WithTrashed`, `OnlyTrashed`, `Restore`, `ForceDelete`, `ForceDeleteAll` |
| Relations | `With`, and `db.Relation[P, C]` |

### Column names and expressions

Every string argument — a predicate's column, `Select`, `GroupBy`,
`Asc`/`Desc`, `Pluck`, the aggregates, `UpdateAll`'s keys — is a column name,
`email` or `users.email`, and is quoted. Anything else is refused with
`ErrInvalidIdentifier`, so a sort column read from a request cannot change
the statement. An expression is written deliberately: `orm.RawPredicate`,
`SelectExpr(orm.Expr(…))`, `GroupByExpr(orm.Expr(…))`, `orm.RawOrdering`.
`Select("users.email AS contact")` takes a column and a name, and
`Select("*")` or `Select("users.*")` — `"f.*"` for an alias — every column, or
every column of one table; a star is `Select`'s alone. A read maps every
column it gets, so a star needs a field for each column the table has.

`orm.RawOrdering` binds arguments as a predicate does, with `?` numbered for
the dialect in statement order — after the `WHERE`'s, before the `LIMIT`'s —
in a page, a subquery or a limited bulk write alike. A literal `?` (jsonb) is
written `??`:

```go
db.Model[Board]().Where(orm.Eq("public", true)).
    OrderBy(orm.RawOrdering("(slug = ?) DESC", current), orm.Asc("name")).
    Limit(20).All(ctx)
// … WHERE "public" = $1 ORDER BY (slug = $2) DESC, "name" ASC LIMIT $3
```

### Predicates

Two ways to build the same `Predicate`, producing byte-identical SQL:

```go
// String constructors — no code generation needed.
orm.Eq / Ne / Gt / Gte / Lt / Lte / In / NotIn / Like / NotLike
orm.IsNull / IsNotNull / Between / And / Or / Not / RawPredicate
orm.ColEq / ColNe / ColGt / ColGte / ColLt / ColLte

// Typed descriptors — compile-time column and value checking.
var UserFields = struct {
    ID     orm.Field[User, int]
    Active orm.Field[User, bool]
}{
    ID:     orm.NewField[User, int]("id"),
    Active: orm.NewField[User, bool]("active"),
}

db.Model[User]().Where(UserFields.Active.Eq(true))
```

Column predicates compare columns rather than binding a column name as a
value. They are useful for joins and correlated conditions:

```go
db.Model[User]().Join[Post](orm.ColEq("posts.user_id", "users.id"))
```

For projections and assignments that need a SQL function or alias, `Expr`
holds a trusted SQL fragment and its bound values separately. Do not
interpolate request data into its SQL string:

```go
db.Model[User]().SelectExpr(
    orm.Expr(`users.id AS user_id`),
    orm.Expr(`lower(users.email) AS normalized_email`),
)
```

Descriptors are ordinary Go values, so they can be hand-written. `cmd/ormgen`
generates them:

```bash
go run lemmego.org/orm/cmd/ormgen ./internal/models
```

An application using [`ormconnector`](https://lemmego.org/connectors/orm) gets the same generator
as an `orm:fields` CLI command. The generator logic lives in the importable
`ormgen` package, so `go/ast` is not pulled in by importing the ORM itself.

or, more usually, from a directive in the models package:

```go
//go:generate go run lemmego.org/orm/cmd/ormgen .
```

It writes `orm_fields.go` containing a `<Model>Fields` value and a
`<Model>Table` constant per model. By default it generates for exported structs
carrying an `orm` or `db` tag; `-type Name,Other` selects specific types and
`-all` includes every exported struct.

The generator uses the ORM's own naming and tag rules, so a generated
descriptor always resolves to the same column the runtime does. It honours
embedded structs, `orm:"-"`, the `db` tag fallback, and a literal
`TableName()` override, and it skips relation fields.

A descriptor sets its column too. `Set(v)` takes the column's type and
`SetExpr(e)` an expression, and `UpdateSet` applies them as `UpdateAll` does,
so a wrong type or another model's field does not compile:

```go
db.Model[User]().Where(UserFields.LastSeen.Lt(cutoff)).
    UpdateSet(ctx, UserFields.Active.Set(false), UserFields.Logins.SetExpr(orm.Expr("logins + ?", 1)))
```

### Result-type changes

`Query[T]` is not locked to returning `[]T`:

```go
emails, err := db.Model[User]().Pluck[string](ctx, "email_address")
total, err  := db.Model[Order]().Where(...).Sum[int64](ctx, "cents")

rows, err := db.Model[User]().
    Join[Post](orm.ColEq("posts.user_id", "users.id")).
    Select("users.email_address", "posts.title").
    As[UserPostRow]().
    All(ctx)
```

**A table joined twice, or to itself, needs aliases.** `Alias` names the
query's table and `JoinAs[U]`, `LeftJoinAs[U]`, `JoinTableAs` and
`LeftJoinTableAs` name a joined one; the tenant and soft-delete filters then
qualify by the alias too. `Alias` is for reads — `UpdateAll` and `DeleteAll`
refuse it.

```go
rows, err := db.Model[Category]().Alias("c").
    LeftJoinAs[Category]("parent", orm.ColEq("parent.id", "c.parent_id")).
    SelectExpr(orm.Expr("c.name AS name"), orm.Expr("parent.name AS parent_name")).
    As[CategoryRow]().All(ctx)
```

**`As` returns an `*orm.Projection[R]`,** not a `Query[R]`: the query read
into `R`, with the methods a read goes on to need — `Where`, `Select`,
`SelectExpr`, `OrderBy`, `Latest`, `Oldest`, `GroupBy`, `Having`, `Limit`,
`Offset`, `ForUpdate`, `ForShare`, then `All`, `First`, `Paginate`, `Count`,
`Exists` and `SQL`. A helper that builds a projection returns
`*orm.Projection[R]`. Go compiles every method of a generic type again for
each type it is used with, so a row type costs a fraction of a model this
way rather than a whole copy of `Query`.

**Over a join, name the columns.** With no `Select`, `As[R]` reads every
field of `R` from the query's own table — `"users"."title"` — because a field
does not say which table it comes from; a field that lives in the joined table
then fails as an unknown column. `Select("posts.title")`, or
`SelectExpr(orm.Expr("posts.title AS title"))`, says where it is.

### One model, several tables

`Table(name)` points a query at another table of the same shape, and every
terminal honours it: the reads — `All`, `First`, `Find`, `Count`, `Exists`,
`Pluck`, the aggregates, `Paginate` and locking reads — and the writes —
`Create`, `CreateBatch`, `CreateIf`, `Upsert`, `UpsertExpr`, `UpsertBatch`,
`InsertIgnore`, `Update`, `Delete`, `Restore`, `UpdateAll`, `DeleteAll` and an
`InsertSelect` target. Seven rule tables with one shape need one model:

```go
rules := db.Model[Rule]().Table("page_rules")
_, err := rules.Create(ctx, &Rule{Name: "pricing"})
found, err := rules.Where(orm.Eq("name", "pricing")).First(ctx)
```

`Table` names the query's own rows and nothing they relate to: `With`
loads each relation from the related model's table (and a many-to-many's
pivot), matched on the keys the rows were read with. A `FromSub` query is
read-only, so an entity write on one is refused.

## Relationships

`hasOne`, `hasMany` and `belongsTo` are declared in struct tags. The tag names
the *field* holding the foreign key, not the column:

```go
type User struct {
    ID    int    `orm:"primaryKey;autoIncrement"`
    Posts []Post `orm:"hasMany:UserID"`   // UserID lives on Post
}

type Post struct {
    ID       int       `orm:"primaryKey;autoIncrement"`
    UserID   int
    Author   *User     `orm:"belongsTo:UserID"`   // UserID lives on Post
    Comments []Comment `orm:"hasMany:PostID"`
}
```

`With` eager-loads, including nested paths, at a cost of one query per
relation level regardless of row count:

```go
users, err := db.Model[User]().With("Posts.Comments").All(ctx)
```

Association writes take the database handle as the receiver, keeping models
free of any connection:

```go
db.Relation[User, Post](&user, "Posts").Add(ctx, &post)     // insert or relink
db.Relation[User, Post](&user, "Posts").Remove(ctx, &post)  // clears the FK, never deletes
db.Relation[User, Post](&user, "Posts").Load(ctx)
db.Relation[User, Post](&user, "Posts").Query().Where(...)  // further filtering
```

### Many-to-many

Declare the join table; the pivot columns default to the conventional
`<singular model>_id` on each side and can be overridden with
`joinForeignKey:` and `joinTargetKey:`.

```go
type Article struct {
    ID   int   `orm:"primaryKey;autoIncrement"`
    Tags []Tag `orm:"many2many:article_tags"`   // article_id, tag_id
}
```

Eager loading costs one pivot query plus one target query per level. The
association methods are Attach, Detach, Sync and Toggle, with key-based
variants for when the related rows are known by identifier rather than loaded:

```go
tags := db.Relation[Article, Tag](&article, "Tags")

tags.Attach(ctx, &go, &sql)   // idempotent: existing links are not duplicated
tags.Detach(ctx, &sql)        // Detach(ctx) with no arguments clears everything
tags.Sync(ctx, &go, &orm)     // make the set exactly this
tags.Toggle(ctx, &go)         // flip membership

tags.AttachKeys(ctx, 1, 2)    // and DetachKeys / SyncKeys / ToggleKeys
```

`Add` and `Remove` delegate to `Attach` and `Detach` on a many-to-many, so the
handle behaves sensibly whichever verb you reach for.

## Soft deletes

A model is soft-deletable when it has a nullable timestamp named `DeletedAt`,
or any nullable timestamp tagged `orm:"softDelete"`:

```go
type Article struct {
    ID        int        `orm:"primaryKey;autoIncrement"`
    DeletedAt *time.Time            // or sql.NullTime
}
```

The column must be `*time.Time` or `sql.NullTime`. A bare `time.Time` is
rejected, because its zero value still writes a real timestamp and
`deleted_at IS NULL` would then match nothing — quietly hiding every row.

Reads exclude trashed rows by default, and so do `Count`, `Exists`,
`Paginate`, `UpdateAll` and `DeleteAll`:

```go
db.Model[Article]().All(ctx)                  // visible rows only
db.Model[Article]().WithTrashed().All(ctx)    // everything
db.Model[Article]().OnlyTrashed().All(ctx)    // just the trashed

db.Model[Article]().Delete(ctx, &article)       // marks deleted_at
db.Model[Article]().Restore(ctx, &article)      // clears it
db.Model[Article]().ForceDelete(ctx, &article)  // really removes the row
```

`DeleteAll` soft-deletes. `ForceDeleteAll` removes rows, but still honours the
default scope — combine it with `WithTrashed()` to purge everything.

The soft-delete column is resolved once from the model and carried through
`As[R]`, so a projection cannot accidentally read trashed rows.

It is the filter of the model whose table the query reads, and never of a
row type that only shapes a result. `As[R]` keeps the source model's and
takes none from `R`; `Raw[T]` applies none; and `FromSub` adds none for its
`T`, which is the shape of a derived table's rows — which rows that table
holds, trashed or not, is its subquery's to say. A `DeletedAt` on such a type
is a column like any other, always read:

```go
type AuthorRow struct {
    ID        int
    Name      string
    DeletedAt *time.Time // read, not filtered on
}

everyone := db.Model[Author]().WithTrashed().Select("id", "name", "deleted_at")
rows, err := db.Model[AuthorRow]().FromSub("t", everyone).All(ctx) // trashed authors included
```

**A joined model's trashed rows do not match either.** `Join[U]`,
`LeftJoin[U]`, `JoinAs[U]` and `LeftJoinAs[U]` on a soft-deletable `U` add
`U`'s `deleted_at IS NULL` to the join's `ON`, named by its table or alias.
In the `ON`, not the `WHERE`, so a left join stays one: a row whose joined
row is trashed is kept, with `NULL`s for `U`'s columns, as a row with nothing
to join is. `JoinWithTrashed[U]`, `LeftJoinWithTrashed[U]`,
`JoinAsWithTrashed[U]` and `LeftJoinAsWithTrashed[U]` match trashed rows as
well — a comment shown with the name of an author whose account was deleted:

```go
rows, err := db.Model[Comment]().
    LeftJoinWithTrashed[User](orm.ColEq("users.id", "comments.user_id")).
    SelectExpr(orm.Expr("comments.body AS body"), orm.Expr("users.name AS author")).
    As[CommentRow]().All(ctx)
```

`WithTrashed()` is the query's own model's and leaves its joins alone.
`JoinTable` names no model, so it adds no filter.

## Automatic timestamps

Fields named `CreatedAt` and `UpdatedAt` of a time type are maintained
automatically, as is any field tagged `autoCreateTime` or `autoUpdateTime`.
`CreatedAt` is only filled when unset, so an explicitly assigned value (or one
set by a `BeforeCreate` hook) survives; `UpdatedAt` is always refreshed on
update.

The type check is deliberate: a model carrying its own `CreatedAt int64` keeps
full manual control rather than having the ORM overwrite it.

Stamps are taken in **UTC**. A naive column (Postgres `TIMESTAMP`, MySQL
`DATETIME`) stores no offset, so writing local time and reading it back returns
a value shifted by the machine's zone offset. Normalising to UTC makes the
round trip exact whether or not the column is timezone-aware. Values you assign
yourself are stored as given.

## Pagination and scopes

```go
page, err := db.Model[Article]().OrderBy(orm.Desc("created_at")).Paginate(ctx, 2, 20)
// page.Items, page.Total, page.TotalPages, page.HasNext(), page.HasPrev()
```

`SimplePaginate(ctx, page, perPage)` skips the count: it reads `perPage + 1`
rows, keeps `perPage`, and reports `HasMore` — enough for "previous / next"
links, at the cost of one query where `Paginate` makes two. Both encode as JSON
with snake_case keys: `items`, `page`, `per_page`, then `total` and
`total_pages`, or `has_more`.

`Total` counts the whole result set, ignoring any limit or offset already on
the query. Aggregates drop `ORDER BY`: it is meaningless for a count, and
Postgres rejects `SELECT COUNT(*) ... ORDER BY id` outright.

`Count`, and so `Total`, counts the rows the query returns. A grouped or
`Distinct` query is counted as a derived table —
`SELECT COUNT(*) FROM (SELECT 1 … GROUP BY …) AS "orm_rows"` — so
`GroupBy("user_id").Count` is the number of groups and
`Select("user_id").Distinct().Count` the number of distinct values.

The other aggregates follow the same rule. Over a grouped query, `Sum`, `Min`
and `Max` cover the rows of the groups the query keeps — `HAVING` included —
and `Avg` returns an error, because the average of the groups' averages is
not the average of their rows: select `AVG` per group with `SelectExpr` and
`As`, or divide a `Sum` by a `Count`. Over a `Distinct` query, `Sum` and `Avg`
count each distinct value of the column once; `Min` and `Max` are unchanged.

Scopes name a reusable filter and compose:

```go
func Popular() orm.Scope[Article] {
    return func(q *orm.Query[Article]) *orm.Query[Article] {
        return q.Where(orm.Gte("views", 1000))
    }
}

db.Model[Article]().Scope(Popular(), Recent()).All(ctx)
```

## Upserts

`Upsert` inserts, or updates the named columns when a row with the same
conflict columns already exists. With no update columns named, every mapped
column except the conflict columns and the generated key is overwritten.

```go
db.Model[User]().Upsert(ctx, &user, []string{"email"}, "name", "updated_at")
db.Model[User]().InsertIgnore(ctx, &user, "email")   // insert, or leave it alone
```

The three databases spell this differently and the dialect hides the
difference: `ON CONFLICT (...) DO UPDATE` on Postgres and SQLite,
`ON DUPLICATE KEY UPDATE` on MySQL. Two MySQL differences are worth knowing:
it keys the conflict off *any* unique index rather than the columns you name,
and it has no `DO NOTHING`, so `InsertIgnore` compiles to the conventional
self-assignment no-op.

A generated key is not written back by an upsert: the statement may update an
existing row rather than insert one, so there is no new key to report.

For a conditional update that must remain atomic under concurrent delivery,
use `UpsertExprWhere`. Assignments may be trusted SQL expressions with bound
arguments, and the predicate is evaluated by the database against the existing
and excluded rows:

```go
db.Model[Subscription]().UpsertExprWhere(ctx, &subscription,
    []string{"subscription_id"},
    map[string]orm.SQLExpr{
        "status": orm.Expr("EXCLUDED.status"),
        "event_at": orm.Expr("EXCLUDED.event_at"),
    },
    orm.ColGte("excluded.event_at", "subscriptions.event_at"),
)
```

Conditional conflict updates are supported by Postgres and SQLite. MySQL's
duplicate-key syntax has no equivalent conflict `WHERE`, so it returns an
error. `InsertIgnoreReturning` is available on dialects with `RETURNING` and
reports inserted versus already-present rows without relying on
`RowsAffected` semantics.

`UpsertBatch` upserts many rows in one statement. `orm.Inserted("col")` is
the value the incoming row proposed — `EXCLUDED.col` on Postgres and SQLite,
the row alias's column on MySQL (whose `VALUES(col)` is deprecated from
8.0.20), and `VALUES(col)` on MariaDB, which has no row alias:

```go
_, err := db.Model[PageView]().UpsertBatch(ctx, views, []string{"day", "page"},
    map[string]orm.SQLExpr{
        "views":      orm.Inserted("views"),
        "updated_at": orm.Expr("?", time.Now().UTC()),
    })
```

Postgres refuses a statement that touches one row twice, so rows with the
same conflict values are collapsed first, the last one winning — what every
database reaches by applying them in order anyway. With no assignments a
conflicting row is left alone. `Inserted` works in `UpsertExpr` too.

A column named bare in an assignment, or in `UpsertExprWhere`'s predicate,
is the stored row's, on every database:

```go
db.Model[IntegrationHealth]().UpsertExpr(ctx, &health, []string{"integration_id"},
    map[string]orm.SQLExpr{
        "consecutive_failures": orm.Expr("consecutive_failures + 1"),
        "last_error":           orm.Inserted("last_error"),
    })
```

Postgres, and MySQL beside its row alias, have the stored and the proposed
row in scope and call a bare `consecutive_failures` ambiguous, so there the
ORM writes it with the query's table —
`"integration_health"."consecutive_failures" + 1`. SQLite reads it as the
stored row already and is left alone. A name already qualified
(`EXCLUDED.x`, `integration_health.x`), `orm.Inserted`, a function's name,
a literal, a type after `AS` or `::`, and anything inside a parenthesised
`SELECT` are not rewritten.

`orm.Inserted` (and `orm.Added`) can be an argument to `orm.Expr`, written in
place of its `?` rather than bound, so one assignment reads both rows:

```go
map[string]orm.SQLExpr{
    "count":     orm.Expr("count + ?", orm.Inserted("count")),
    "last_seen": orm.Expr("GREATEST(last_seen, ?)", orm.Inserted("last_seen")),
    "message":   orm.Expr("COALESCE(?, message)", orm.Inserted("message")),
}
```

`GREATEST(last_seen, ?)` is written `GREATEST("error_groups"."last_seen",
EXCLUDED."last_seen")` on Postgres, ``GREATEST(`error_groups`.`last_seen`,
`orm_new`.`last_seen`)`` on MySQL, with ``VALUES(`last_seen`)`` on MariaDB and
`EXCLUDED."last_seen"` beside the bare column on SQLite (which spells
`GREATEST` and `LEAST` as two-argument `MAX` and `MIN`). Ordinary arguments
in the same expression are bound and numbered around it. Any other
expression as an argument is refused, since it would be bound as a value.

## Conditional inserts

`CreateIf` builds one `INSERT ... SELECT ... WHERE EXISTS (...)` statement
from the target entity and a guard query. Use it when authorization and a write
must be atomic, rather than splitting them into a racy read-then-create check:

```go
guard := tx.Model[ClientAccountUser]().
    Join[ClientAccountSite](orm.And(
        orm.ColEq("client_account_sites.workspace_id", "client_account_users.workspace_id"),
        orm.ColEq("client_account_sites.account_id", "client_account_users.account_id"),
    )).
    Where(orm.Eq("client_account_users.user_id", userID),
        orm.Eq("client_account_sites.site_id", siteID))

_, err := orm.CreateIf(ctx, tx.Model[ClientIncident](), &incident, guard)
```

`InsertSelect` is the general form: the rows come from a query rather than
an entity, and are copied in one statement without passing through Go.

```go
_, err := orm.InsertSelect(ctx, tx.Model[Archive](), []string{"order_id", "total", "archived_at"},
    tx.Model[Order]().Select("id", "total").SelectExpr(orm.Expr("?", time.Now().UTC())).
        Where(orm.Lt("created_at", cutoff)),
    orm.OnConflictDoNothing("order_id"))
```

The source must select one value per named column, in order. An optional
`OnConflictDoNothing(columns...)` or `OnConflictUpdate(columns, update...)`
handles a row that collides with a stored one, rendered per dialect as an
upsert is; on MySQL the source is read from a derived table, so a source
reading the same table does not make `ON DUPLICATE KEY UPDATE` ambiguous.
Nothing runs per row in Go — no hooks, no automatic timestamps, no
observation — and both queries must come from the same handle or
transaction. `InsertSelectSQL` renders it without running it.

## Time budgets

`MaxExecutionTime(d)` stops a statement that runs too long, on the server
where the database allows it, and the error it returns matches
`orm.ErrStatementTimeout`:

```go
rows, err := db.Model[Event]().Where(filter).MaxExecutionTime(2 * time.Second).All(ctx)
if errors.Is(err, orm.ErrStatementTimeout) { ... }
```

| | How |
| --- | --- |
| MySQL | `SELECT /*+ MAX_EXECUTION_TIME(ms) */` — reads only; a budgeted `UpdateAll` or `DeleteAll` is refused |
| MariaDB | `SET STATEMENT max_statement_time=s FOR …`, any statement |
| PostgreSQL | in a transaction, `statement_timeout` set for the statement and put back; outside one, the context deadline, which cancels it on the server |
| SQLite, libSQL | the context deadline, which interrupts it |

It covers the reads and `UpdateAll`/`DeleteAll`, and `RawQuery` has it too.

## Subqueries

A query can be used inside another. The inner query is compiled into the
outer statement, its arguments numbered with the outer ones:

```go
// Users who have a paid order
paying := db.Model[Order]().Select("user_id").Where(orm.Eq("paid", true))
users, err := db.Model[User]().Where(orm.InQuery("id", paying)).All(ctx)

// Users with no order at all, correlated through a column comparison
none, err := db.Model[User]().
    Where(orm.NotExistsQuery(db.Model[Order]().Where(orm.ColEq("orders.user_id", "users.id")))).
    All(ctx)

// A count per user as a column, and as an update
orders := db.Model[Order]().SelectExpr(orm.Expr("COUNT(*)")).Where(orm.ColEq("orders.user_id", "users.id"))
rows, err := db.Model[User]().Select("id").SelectExpr(orm.Sub(orders).As("orders")).As[UserOrders]().All(ctx)
_, err = db.Model[User]().Where(orm.Eq("active", true)).UpdateAll(ctx, map[string]any{"order_count": orm.Sub(orders)})

// A column compared to a subquery — Eq, Ne, Gt, Gte, Lt, Lte — in a
// Where or a join's condition
latest, err := db.Model[Order]().
    Where(orm.Eq("created_at", orm.Sub(db.Model[Order]().SelectExpr(orm.Expr("MAX(created_at)"))))).
    All(ctx)

// A derived table
totals := db.Model[Order]().Select("user_id").SelectExpr(orm.Expr("SUM(cents) AS cents")).GroupBy("user_id")
big, err := db.Model[UserTotal]().FromSub("totals", totals).Where(orm.Gt("cents", 10000)).All(ctx)
```

`InQuery`, `NotInQuery` and `Sub` need a query that selects one column, and
say so if it does not. `FromSub` is for reads; `UpdateAll` and `DeleteAll`
on it are refused. It adds no soft-delete filter of its own: the subquery's
model decides whether trashed rows are in the derived table.

A comparison's `orm.Expr` is written in parentheses, as a subquery is, so it
is compared whole: `orm.Ne("done", orm.Expr("active AND note IS NULL"))` is
`"done" <> (active AND note IS NULL)`, not `("done" <> active) AND note IS NULL`.

MySQL and MariaDB refuse two shapes, and the ORM rewrites both: a `LIMIT`
inside `IN` (error 1235), and a subquery that reads the table an `UPDATE` or
`DELETE` changes (error 1093) — under `IN` or compared with `Eq` and the
rest. Both are read from a derived table,
`IN (SELECT * FROM (SELECT …) AS orm_sub)`, which the server materialises
first. An `EXISTS` cannot be rewritten that way and stay correlated, so an
`ExistsQuery` of the table being changed is refused on MySQL — select its key
with `InQuery` instead.

## Transactions and savepoints

```go
err := db.Transaction(ctx, func(tx *orm.Tx) error {
    if _, err := tx.Model[User]().Create(ctx, &user); err != nil {
        return err
    }
    if err := tx.Savepoint(ctx, "after_user"); err != nil {
        return err
    }
    if _, err := tx.Model[Post]().Create(ctx, &post); err != nil {
        return tx.RollbackTo(ctx, "after_user")   // keep the user, drop the post
    }
    return tx.ReleaseSavepoint(ctx, "after_user")
})
```

A transaction is not bound to one entity type, so a single unit of work spans
as many models as it needs. `AfterCommit` registers callbacks that run only
once the commit succeeds and cannot roll it back.

When an external API requires `*sql.Tx`, wrap its transaction to keep using
typed queries. If the transaction becomes tenant-scoped after a tenant row is
created, bind it at that point:

```go
sqlTx, err := sqlDB.BeginTx(ctx, nil)
if err != nil { return err }
tx := db.WrapTx(sqlTx)
defer tx.Rollback()

// Create the tenant using the unbound transaction first.
if err := tx.BindTenant(ctx, workspaceID); err != nil { return err }
// Tenant-scoped model queries now use the same transaction and binding.
```

Every registered callback runs, and their errors are joined rather than the
first one returned — stopping at the first would silently skip work that was
registered precisely because it has to happen after the commit. A failure
there is wrapped in `ErrAfterCommit`, so a caller can tell it from a commit
failure:

```go
if err := tx.CommitContext(ctx); err != nil {
    if errors.Is(err, orm.ErrAfterCommit) {
        // The transaction committed. Repair or report the callback —
        // never replay the unit of work, which would apply it twice.
    }
}
```

A transaction is one connection, which runs one statement at a time. A
statement started on it while another of its statements is still running —
from another goroutine handed the transaction's context — is refused with
`ErrConcurrentTx` before anything is sent, rather than interleaving with the
first on the wire and racing on the changes and callbacks the commit reads.
Run such work one statement after another, or give each goroutine a
transaction or the connection of its own. The check is an atomic flag per
statement: no measurable cost (`BenchmarkTxReadFind`, `BenchmarkTxExecRaw`).

Savepoint names are written into the SQL text rather than bound as parameters,
so they are validated as plain identifiers; anything else returns
`ErrInvalidIdentifier`. `CheckIdentifier` is exported for callers that build
names themselves.

## Row locks

A read inside a transaction can lock the rows it returns until the
transaction ends:

```go
err := db.Transaction(ctx, func(tx *orm.Tx) error {
    // Claim the next three jobs no other worker holds.
    jobs, err := tx.Model[Job]().
        Where(orm.Eq("status", "queued")).
        OrderBy(orm.Asc("id")).
        Limit(3).
        ForUpdate().SkipLocked().
        All(ctx)
    if err != nil {
        return err
    }

    // Count, and hold, the seats already taken before selling another.
    taken, err := tx.Model[Seat]().Where(orm.Eq("event_id", id)).ForUpdate().Count(ctx)
    ...
})
```

`ForUpdate()` locks exclusively and `ForShare()` lets other transactions read
and share-lock the rows but not change them. `SkipLocked()` leaves out rows
someone else holds, and `NoWait()` fails at once rather than waiting; either
modifies a lock and is refused without one. `ForUpdateOf(tables...)` and
`ForShareOf(tables...)` lock only the named tables' rows in a joined query.

The clause follows `LIMIT` and `OFFSET`, and every reading terminal takes it:
`All`, `First`, `Find`, `Pluck`, `Exists`, `Paginate`, `Count` and the other
aggregates. An aggregate locks its rows in a derived table —
`SELECT COUNT(*) FROM (SELECT 1 … FOR UPDATE)` — because PostgreSQL refuses
`FOR UPDATE` beside an aggregate.

A locking read **refuses to run outside a transaction**, with
`ErrLockOutsideTransaction`: there every statement is its own transaction and
the lock is gone before the caller can act on what it read.

| | PostgreSQL | MySQL 8 | MariaDB | SQLite, libSQL |
| --- | --- | --- | --- | --- |
| `ForUpdate` | `FOR UPDATE` | `FOR UPDATE` | `FOR UPDATE` | `ErrUnsupported` |
| `ForShare` | `FOR SHARE` | `FOR SHARE` | `LOCK IN SHARE MODE` | `ErrUnsupported` |
| `NoWait` | `NOWAIT` | `NOWAIT` | `NOWAIT` (10.3+) | — |
| `SkipLocked` | `SKIP LOCKED` | `SKIP LOCKED` | `SKIP LOCKED` (10.6+) | — |
| `…Of(tables)` | `OF "t"` | ``OF `t` `` | `ErrUnsupported` | — |

PostgreSQL cannot lock the nullable side of an outer join, so a `LeftJoin`
with a lock must name its tables with `ForUpdateOf` or `ForShareOf`; the ORM
says so before the statement is sent. MariaDB is `orm.MariaDB()`, which the
connector picks for `DB_DRIVER=mariadb`: it is MySQL's SQL with MariaDB's
locking clause, and reports its `Name()` as `mysql`. SQLite has no row locks —
a write locks the whole database — so a lock there is refused rather than
quietly dropped.

## Multi-tenancy

A model joins one tenant's rows by tagging exactly one field:

```go
type Invoice struct {
    TenantID uint64 `db:"tenant_id" orm:"tenantKey"`
    ID       uint64 `db:"id" orm:"primaryKey;autoIncrement"`
    Total    int64  `db:"total_cents"`
}
```

The binding rides on the **handle**, not the context, because a `Query[T]`
carries no context — the context arrives at execution, after the predicates
have been decided. So a tenant-scoped model is read and written through a
tenant transaction:

```go
err := db.TenantTx(ctx, tenantID, func(tx *orm.Tx) error {
    invoices, err := tx.Model[Invoice]().All(ctx)   // filtered
    _, err = tx.Model[Invoice]().Create(ctx, &Invoice{Total: 500}) // stamped
    return err
})
```

**It fails closed.** `db.Model[Invoice]()` on an unbound handle sets the error
at construction, so every terminal method reports it rather than one of them
quietly returning every tenant's rows. An insert naming a different tenant is
`ErrTenantMismatch`, not a silently-filtered write.

The predicate reaches reads, counts, pagination, bulk mutations,
single-row writes, soft deletes and eager loads. Two things it does not reach,
on purpose: **`Raw` SQL**, because there is nowhere to inject a predicate into
a hand-written statement, and **many-to-many pivot reads**, because a pivot is
a bare table with no model and therefore no declared tenant column — guessing
the name is the naming convention the metadata parser refuses.

Which is why this layer is the one that gives you a good error message rather
than the one that makes the guarantee.

### Telling the database too

The guarantee wants the database enforcing the same value, which on PostgreSQL
means row-level security reading a transaction-local setting. This package
does not know what that setting is called or whether a policy reads it — but
it does know what statement the dialect needs:

```go
db := orm.Open(sqlDB, orm.Postgres(),
    orm.WithTenantEnter(orm.SetTenantSetting("acme.tenant_id")))
```

`SetTenantSetting` runs once as each tenant transaction opens, before any
statement in it, and asks the dialect for the SQL. On PostgreSQL that is
`set_config(name, value, true)` — **transaction-local**, so it resets at
commit or rollback and cannot reach the next user of a pooled connection,
which is what makes the arrangement safe behind a pooler in transaction mode.
A session-level `SET` would leak the tenant, and would look perfect in
development under one connection and one user.

`TenantEnterDialect` is **optional and type-asserted**: PostgreSQL implements
it, MySQL and SQLite do not, and their not implementing it is an answer rather
than a gap. Ask before you promise:

```go
if _, ok := orm.TenantEnterStatement(db.Dialect()); !ok {
    return fmt.Errorf("this database cannot enforce tenant isolation: %s",
        db.Dialect().Name())
}
```

Without that check, an application that asked for two isolation layers gets
one and nothing says so. `SetTenantSetting` itself returns
`ErrTenantSettingUnsupported` naming the dialect the first time a tenant
transaction opens, and rolls it back rather than running statements against a
transaction the database does not consider scoped.

`WithTenantEnter` remains the escape hatch for a database whose binding this
package has never heard of.

## Observing writes

`db.Observe` registers a process-wide observer, called after a successful
write. It is how a search index, a cache or a feed stays in step with the
database without every call site remembering to tell it.

```go
db.Observe(func(ctx context.Context, change orm.Change) {
    post, ok := change.Entity.(*Post)
    if !ok {
        return
    }
    switch change.Op {
    case orm.ChangeDelete:
        _ = search.Forget(ctx, engine, post)
    default:
        _ = search.Sync(ctx, engine, post)
    }
})
```

**Inside a transaction it fires after the commit**, and that is the whole
value. GORM's callbacks and Bun's query hooks both fire *inside* the
transaction: a change announced there is announced before the row is visible
to anything else, so a subscriber that refetches finds nothing — and if the
transaction then rolls back, something has been told about a row that does not
exist. A change raised through `db.Model[T]()` fires immediately; one raised
through `tx.Model[T]()` is held until `CommitContext` succeeds and discarded
by `Rollback`. Nothing the caller writes makes the difference; the handle
does.

`Observe` is a method on `*DB` and not a package-level registry, which is not
stylistic: a global registry fires for every handle in the process and cannot
be cleaned up between test cases, so one case's observer satisfies the next
case's assertion.

What an observer must not be:

- **The place a counter is incremented.** Two concurrent observers both read
  41 and both write 42, and the lost vote is silent and permanent. That is
  what a database trigger or `SET c = c + 1` is for.
- **Somewhere to do slow work.** An observer on `*DB` runs on the goroutine
  that did the write, so anything expensive is paid by the request. Hand off
  to a queue.

A panicking observer does not take the write down — each runs under
`recover()` — and the panic is logged rather than swallowed.

A soft delete is reported as `ChangeDelete` even though the statement is an
`UPDATE`: what it means downstream is that the row is gone, and an observer
told "updated" would reindex a row it should remove. `Restore` is reported as
`ChangeUpdate`.

**`UpdateAll` and `DeleteAll` observe nothing.** There is no entity to
announce, and the matched set is unknown without a `RETURNING` or a prior
`SELECT` that changes the statement's cost and its lock footprint. A loud
nothing beats a surprise query, so the limitation is pinned by a test: a bulk
mutation is reconciled by a reimport, not by this.

## Query logging

Install a logger and every statement the ORM runs is reported — including the
extra queries eager loading issues, which are usually the ones you want to see:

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

`QueryEvent` carries the SQL, bound arguments, duration, error, and rows
affected — the last is `-1` for a read, since rows are counted as they are
scanned, long after the statement returns.

The logger is called synchronously on the query path, so hand off to a channel
if the work is expensive. With no logger installed nothing is wrapped and the
uninstrumented path costs nothing.

## Mapping

- Tags: `orm:"column:name"`, `primaryKey`, `autoIncrement`, `default`, `-`, and the
  relation forms above. A `db:"..."` tag is honoured as a fallback, with
  modifiers such as `,omitempty` stripped, so CLI-generated models map without
  edits.
- Table names are `strcase.ToSnake` plus `go-pluralize`, matching `/cli` and
  `/migration`. Implement `TableName() string` to override.
- Fields that cannot round-trip through one column (nested structs, slices of
  structs) are skipped rather than mapped.
- `SELECT` names its columns explicitly, so a column present in the table but
  absent from the struct is simply not read.
- `sql.Scanner` and `driver.Valuer` are honoured. `NULL` read into a
  non-pointer field yields the zero value instead of failing the scan.
- Raw queries tolerate columns the destination does not declare; model queries
  do not, so a mistyped `Select` is reported rather than silently dropped.

## Writes, hooks and errors

Generated keys are written back onto the entity after insert, via `RETURNING`
where the dialect supports it and `LastInsertId` where it does not.

`UpdateAll` and `DeleteAll` refuse to run without a predicate, returning
`ErrUnsafeMutation`. They honour `Limit` and `OrderBy` — change the first n
rows in that order — natively on MySQL and MariaDB, and on PostgreSQL, SQLite
and libSQL as `WHERE id IN (SELECT id … ORDER BY … LIMIT n)`, which needs a
primary key. A `GroupBy`, `Having` or `Offset` on either is refused rather
than dropped.

A join narrows a bulk write, and its columns can be read in the values:

```go
_, err := db.Model[Order]().
    Join[Customer](orm.ColEq("customers.id", "orders.customer_id")).
    Where(orm.Eq("customers.region", "eu")).
    UpdateAll(ctx, map[string]any{"currency": orm.Expr("customers.currency")})
```

| | `UpdateAll` | `DeleteAll` |
| --- | --- | --- |
| MySQL, MariaDB | `UPDATE a JOIN b ON … SET …` | `DELETE a FROM a JOIN b ON …` |
| PostgreSQL | `UPDATE a SET … FROM b WHERE …` | `DELETE FROM a USING b WHERE …` |
| SQLite, libSQL | `UPDATE a SET … FROM b WHERE …` | `DELETE FROM a WHERE rowid IN (SELECT …)` |

PostgreSQL's `FROM` and `USING`, and SQLite's `UPDATE … FROM`, are inner
joins, so a `LeftJoin` there is refused; MySQL takes either, and a SQLite
delete takes either through its rowid subquery. MySQL cannot order or limit
a multi-table write, so a joined one with `OrderBy` or `Limit` is refused;
the others limit it through the key. Set only the target table's columns.

```go
// The 5,000 oldest, then stop.
_, err := db.Model[Event]().Where(orm.Lt("created_at", cutoff)).
    OrderBy(orm.Asc("id")).Limit(5000).DeleteAll(ctx)

// All of them, 5,000 per statement, so no one statement holds every lock.
deleted, err := db.Model[Event]().Where(orm.Lt("created_at", cutoff)).
    DeleteInBatches(ctx, 5000)
```

A value given as `orm.Expr` is written into the `SET` as SQL, with its own
bound arguments, rather than bound as a value — which is how an atomic
increment is written, with no read before the write:

```go
_, err := db.Model[Article]().Where(orm.Eq("id", id)).
    UpdateAll(ctx, map[string]any{"views": orm.Expr("views + ?", 1)})
```

`DeleteInBatches(ctx, size)` runs `DeleteAll` with `Limit(size)` until a
batch deletes fewer than `size` rows, and reports the total. Each batch is its
own statement — on the connection each commits as it goes — and it stops
between batches when `ctx` is done.

A bulk write needs no model at all. `Model[struct{}]().Table(name)` is a
table-only query: `Count`, `Exists`, `Pluck`, the aggregates, `UpdateAll`,
`DeleteAll` and `DeleteInBatches` work on it, and what reads a row into the
struct or writes one from it — `All`, `First`, `Paginate`, `Create` — is
refused, saying so. A struct with no fields has no tenant key and no
soft-delete column, so neither filter applies. A `Limit` on PostgreSQL,
SQLite and libSQL addresses rows through the key the struct does not
have, so there it uses the row's own address — `(tableoid, ctid)` and
`rowid` — and MySQL limits natively:

```go
_, err := db.Model[struct{}]().Table("sessions").
    Where(orm.Lt("last_seen_at", cutoff)).
    DeleteInBatches(ctx, 5000)
```

Lifecycle order:

```text
BeforeCreate/BeforeUpdate/BeforeDelete
SQL statement
AfterCreate/AfterUpdate/AfterDelete
transaction commit
AfterCommit callbacks
```

An after-statement hook error is returned to the caller, and rolls back when
inside `DB.Transaction`. After-commit callbacks run only once the commit has
succeeded and cannot roll back.

Driver errors are normalised into `*ConstraintError` carrying a kind, and the
table and columns where the driver reports them:

```go
if orm.IsUniqueViolation(err) { ... }

var constraint *orm.ConstraintError
if errors.As(err, &constraint) {
    log.Println(constraint.Kind, constraint.Table, constraint.Columns)
}
```

Sentinels: `ErrNotFound`, `ErrClosed`, `ErrUnsafeMutation`, `ErrUnsupported`,
`ErrNoRowsAffected`, `ErrConstraint`.

## GPA

The [`gpaorm`](https://lemmego.org/gpa/adapters/orm) module implements the GPA persistence contracts on
top of this ORM, so an application written against `gpa.Repository[T]` can run
on it. It is entirely optional: the ORM never imports GPA, and everything above
works without it.

Where the two overlap, the ORM owns the behaviour and the adapter delegates —
savepoints, for instance, are implemented on `orm.Tx` and `gpaorm` calls them,
rather than carrying a second copy of the SQL.

## Composite primary keys

A model may declare several `primaryKey` columns. `Update` and `Delete` then
address the row by all of them, and `Find` takes one value per column in
declaration order:

```go
type Enrollment struct {
    StudentID int `orm:"primaryKey"`
    CourseID  int `orm:"primaryKey"`
    Grade     string
}

enrollment, err := db.Model[Enrollment]().Find(ctx, studentID, courseID)
```

`ModelInfo.PrimaryKeys` holds them all; `ModelInfo.PrimaryKey` is the
single-key convenience and is nil for a composite key, so code cannot use it by
accident. Relations join on one column, so a composite-key model needs
`references:` to name which — otherwise eager loading reports the problem
rather than guessing.

## Not implemented yet

Subqueries through the GPA adapter, which reports them as unsupported rather
than ignoring them. Keyset pagination, and ordered or limited eager loading.

`Observe` does not report the *old* value of a changed row, so "what became
false" is not answerable from it. An observer that needs that reads the row
before the write.

## Verification

```bash
cd orm
go build ./... && go vet ./... && go test ./... && go test -race ./...
GOWORK=off go test ./...   # validate as a published module
```
