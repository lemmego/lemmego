---
title: Queries
type: docs
prev: docs/orm/
next: docs/orm/raw-sql
weight: 51
sidebar:
  open: true
---

Reading rows back out is most of what you do with a database, so this is the
page you will return to.

Every query starts the same way — name the model, describe what you want, then
ask for it:

```go
users, err := db.Model[User]().Where(orm.Eq("active", true)).All(ctx)
```

In a handler, a job or a command you can leave `db` out: `orm.Model[User]()`
builds the same query, and runs it on the connection the context you pass
carries — `c` in a handler. See
[Connections and transactions](/docs/orm/connections).

Nothing touches the database until that last call. `Model` and `Where` only
build up a description; `All` is what sends the SQL and waits for rows. That
matters because it is what lets you assemble a query in pieces, across
several `if` statements, and run it once at the end.

## Building a query

`Model[T]` starts a query. Every builder method returns a copy, so a partially built query can be shared and branched without aliasing:

```go
base := db.Model[User]().Where(orm.Eq("active", true))

recent := base.OrderBy(orm.Desc("created_at")).Limit(10)
count, _ := base.Count(ctx)     // base is unchanged
```

| Category | Methods |
|---|---|
| Filter | `Where`, `Having`, `GroupBy`, `Distinct`, `Scope` |
| Shape | `Select`, `OrderBy`, `Limit`, `Offset`, `Table` |
| Join | `Join[U]`, `LeftJoin[U]`, `JoinWithTrashed[U]`, `LeftJoinWithTrashed[U]`, `JoinTable`, `LeftJoinTable` |
| Read | `All`, `First`, `Find`, `Count`, `Exists`, `Paginate` |
| Typed read | `Pluck[V]`, `As[R]`, `Sum[V]`, `Avg[V]`, `Min[V]`, `Max[V]` |
| Relations | `With`, and `db.Relation[P, C]` |

`SELECT` names its columns explicitly rather than using `*`, so a column present in the table but absent from the struct is simply not read.

## Predicates

There are two ways to build a predicate, and they produce byte-identical SQL.

### String constructors

No code generation required:

```go
orm.Eq("active", true)        orm.Ne("role", "admin")
orm.Gt("age", 18)             orm.Gte("age", 18)
orm.Lt("age", 65)             orm.Lte("age", 65)
orm.Like("email", "%@ex.com") orm.NotLike("email", "%@spam.com")
orm.In("id", 1, 2, 3)         orm.NotIn("id", 4, 5)
orm.IsNull("deleted_at")      orm.IsNotNull("verified_at")
orm.Between("age", 18, 65)
```

`In` and `NotIn` take their values one by one, or as a single slice you
already have:

```go
ids := []string{"a1", "b2", "c3"}
db.Model[User]().Where(orm.In("id", ids)).All(ctx) // one placeholder per id
```

A lone slice is spread into its elements. The exception is a `[]byte`, which
stays one value, because it is a binary column's value rather than a list. An
empty list is fine too: `In` with no values matches no rows, and `NotIn`
matches every row.

Combine them with `orm.And`, `orm.Or` and `orm.Not`:

```go
db.Model[User]().Where(
    orm.Or(orm.Eq("role", "admin"), orm.Eq("role", "owner")).
        And(orm.Eq("active", true)),
).All(ctx)
```

`orm.RawPredicate` takes literal SQL when the builder cannot express something. Its `?` placeholders are numbered for your database where they stand, so it composes with built predicates even on PostgreSQL; a `?` inside a string or a comment is left alone, and a literal `?` — PostgreSQL's jsonb operator — is written `??` (see [Raw SQL](/docs/orm/raw-sql)):

```go
.Where(orm.RawPredicate(`"score" > (SELECT AVG(score) FROM "users")`))
```

### Column names and expressions

Wherever the builder takes a string — the column of a predicate, `Select`, `GroupBy`, `Asc` and `Desc`, `Pluck`, `Sum` and the other aggregates, and the keys of `UpdateAll` — that string must be a column name: `email`, or `users.email`. It is quoted, never pasted into the SQL, so a sort column taken from a request cannot change the statement. Anything else returns an error matching `orm.ErrInvalidIdentifier`, which names the method to use instead. `Select` also takes a column renamed with `AS` — `Select("users.email AS contact")` — and a star: `Select("*")` for every column, or `Select("users.*")` for every column of one table (`"u.*"` for an alias), with the table quoted. The star is `Select`'s alone, and only on its own or after a table name. A read maps every column it gets, so `Select("*")` needs a field for each column the table has.

When you do want an expression, say so:

| For | Use |
| --- | --- |
| a condition | `orm.RawPredicate("lower(email) = ?", email)` |
| a column of the result | `SelectExpr(orm.Expr("lower(email) AS email"))` |
| a grouping | `GroupByExpr(orm.Expr("date(created_at)"))` |
| an ordering | `orm.RawOrdering("lower(name) ASC")`, or with a value: `orm.RawOrdering("(slug = ?) DESC", slug)` |
| an aggregate over an expression | `SelectExpr(orm.Expr("SUM(price * qty) AS total"))` with `As` |
| a `Having` on an aggregate | `Having(orm.RawPredicate("COUNT(*) > ?", 5))` |

`orm.RawOrdering` binds arguments as a predicate does. Its `?` are numbered for your database in statement order — after the `WHERE`'s and before the `LIMIT`'s, which is what PostgreSQL's `$1`, `$2` need — in a page, a subquery or a limited bulk write alike. An ordering on PostgreSQL's jsonb `?` operator writes it `??`: `orm.RawOrdering("(meta ?? 'pinned') DESC")`. Here a value puts the current board first:

```go
boards, err := db.Model[Board]().
    Where(orm.Eq("public", true)).
    OrderBy(orm.RawOrdering("(slug = ?) DESC", current), orm.Asc("name")).
    Limit(20).
    All(ctx)
// … WHERE "public" = $1 ORDER BY (slug = $2) DESC, "name" ASC LIMIT $3
```

### Typed field descriptors

The same query, checked at compile time:

```go
db.Model[User]().
    Where(UserFields.Active.Eq(true)).
    Where(UserFields.Age.Gte(18)).
    OrderBy(UserFields.CreatedAt.Desc()).
    All(ctx)
```

A descriptor knows its column *and* its Go type, so comparing a `bool` column against a string will not compile. See [Field descriptors](/docs/orm/field-descriptors) for generating them.

Both forms produce an `orm.Predicate`, so there is one `Where` signature and one SQL compiler. Mix them freely.

## Reading

```go
users, err := db.Model[User]().All(ctx)              // []User
user,  err := db.Model[User]().First(ctx)            // *User, or orm.ErrNotFound (a 404 if a handler returns it)
user,  err := db.Model[User]().Find(ctx, 42)         // by primary key
count, err := db.Model[User]().Count(ctx)
exists, err := db.Model[User]().Exists(ctx)
```

`Find` takes one value per key column, so a composite key is addressed as `Find(ctx, studentID, courseID)`.

## Results that change type

`Query[T]` is not locked to returning `[]T`. These are generic methods, so the result type changes mid-chain:

```go
// A single column
emails, err := db.Model[User]().Pluck[string](ctx, "email_address")

// Aggregates
total, err := db.Model[Order]().Where(orm.Eq("paid", true)).Sum[int64](ctx, "cents")
newest, err := db.Model[User]().Max[time.Time](ctx, "created_at")

// Project into a DTO, keeping the source table and predicates
type UserEmail struct {
    Email string `orm:"column:email_address"`
}
rows, err := db.Model[User]().Where(orm.Eq("active", true)).As[UserEmail]().All(ctx)

// A join, read into a row type of its own
report, err := db.Model[User]().
    Join[Post](orm.ColEq("posts.user_id", "users.id")).
    Select("users.email_address", "posts.title").
    As[UserPostRow]().
    All(ctx)
```

`As` returns an `*orm.Projection[R]`: the query, with its table, predicates, joins, ordering, lock and its model's tenant and soft-delete filters, read into `R`. It has the methods a read goes on to need — `Where`, `Select`, `SelectExpr`, `OrderBy`, `Latest`, `Oldest`, `GroupBy`, `Having`, `Limit`, `Offset`, `ForUpdate` and `ForShare` to narrow it, and `All`, `First`, `Paginate`, `Count`, `Exists` and `SQL` to read it — so a helper can build the projection and its callers finish it:

```go
func postRows(db *orm.DB) *orm.Projection[PostRow] {
    return db.Model[Post]().Alias("p").
        JoinAs[User]("u", orm.ColEq("u.id", "p.user_id")).
        Select("p.id", "p.title", "u.name AS author").
        As[PostRow]()
}

rows, err := postRows(db).Where(orm.Eq("p.published", true)).OrderBy(orm.Desc("p.id")).Limit(20).All(ctx)
```

Anything else — a join, `With`, `Distinct`, `WithTrashed` — goes on the query before `As`. A projection is not a `*orm.Query[R]`, and that is the point: Go compiles every method of a generic type again for each type it is used with, so an application with hundreds of report rows would compile hundreds of copies of `Query`; a `Projection` costs a fraction of that. It cannot be passed where a query is taken — `orm.InQuery`, `orm.Sub`, `FromSub` — so build those from the query itself.

Over a join, name the columns `As` reads. With no `Select`, every field of the row type is read from the query's own table — `"users"."title"` — since a field does not say which table it lives in, and one that lives in the joined table fails as an unknown column. `Select("posts.title")`, or `SelectExpr(orm.Expr("posts.title AS title"))` for a renamed or computed column, says where it comes from.

An aggregate over no rows is `NULL`, and reads back as the zero value rather than failing.

When a query joins a table to itself — a category and its parent, say — each side needs a name of its own. Give the query's table one with `Alias`, and the joined one with `JoinAs` or `LeftJoinAs` (`JoinTableAs` and `LeftJoinTableAs` when you join by table name):

```go
rows, err := db.Model[Category]().Alias("c").
    LeftJoinAs[Category]("parent", orm.ColEq("parent.id", "c.parent_id")).
    SelectExpr(orm.Expr("c.name AS name"), orm.Expr("parent.name AS parent_name")).
    As[CategoryRow]().
    All(ctx)
```

Once you alias the table, use the alias everywhere in the query; the ORM's own tenant and soft-delete filters use it too. `Alias` is for reading — `UpdateAll` and `DeleteAll` return an error if you give them one.

### Joining a soft-deletable model

A join to a [soft-deletable](/docs/orm/writes#soft-deletes) model leaves its trashed rows out, as reading the model does. The ORM adds the joined model's `deleted_at IS NULL` to the join's `ON` condition, named by its table or its alias:

```sql
LEFT JOIN "users" ON ("users"."id" = "comments"."user_id") AND ("users"."deleted_at" IS NULL)
```

It goes in the `ON` rather than the `WHERE` so that a `LeftJoin` stays a left join. A comment whose author is trashed is still returned, with `NULL` for the author's columns, exactly like a comment with no author at all; in the `WHERE`, the same condition would drop the comment and make the join an inner one. A `Join` drops it, since an inner join keeps only the rows that match.

To match trashed rows as well — a comment shown with the name its author had before the account was deleted — use the `WithTrashed` form of the join:

```go
rows, err := db.Model[Comment]().
    LeftJoinWithTrashed[User](orm.ColEq("users.id", "comments.user_id")).
    SelectExpr(orm.Expr("comments.body AS body"), orm.Expr("users.name AS author")).
    As[CommentRow]().
    All(ctx)
```

`JoinWithTrashed`, `LeftJoinWithTrashed`, `JoinAsWithTrashed` and `LeftJoinAsWithTrashed` mirror `Join`, `LeftJoin`, `JoinAs` and `LeftJoinAs`. The query's own `WithTrashed()` is about the query's model and leaves its joins as they are, so `db.Model[Comment]().WithTrashed().LeftJoin[User](on)` returns trashed comments and still hides trashed users. `JoinTable` and `JoinTableAs` name no model, so they add no filter.

## Time budgets

A search over a big table, or a report someone can filter freely, can run far longer than the request waiting for it. Give the statement a budget and the database stops it when the time is up:

```go
rows, err := db.Model[Event]().Where(filter).MaxExecutionTime(2 * time.Second).All(ctx)
if errors.Is(err, orm.ErrStatementTimeout) {
    // tell the person to narrow the search
}
```

The database does the stopping wherever it can. MySQL takes a hint on a `SELECT` — it has none for an `UPDATE` or `DELETE`, so a budget on `UpdateAll` or `DeleteAll`, or on a raw query that does not begin with `SELECT`, returns an error there. MariaDB stops any statement. PostgreSQL uses `statement_timeout` for the one statement inside a transaction, and outside one the driver cancels the statement on the server when the deadline passes. SQLite is interrupted when the deadline passes.

The budget bounds how long your code waits, not only how long the database works. Inside a PostgreSQL transaction the server stops at the budget, but a large result may already have sent rows that would take seconds to read, so the statement also has a deadline 100ms past the budget. Whichever stops it, you get `orm.ErrStatementTimeout`, and the transaction can only be rolled back: return the error from `Transaction`'s function and it rolls back for you.

The budget covers every read — `All`, `First`, `Find`, `Pluck`, `Exists`, `Paginate`, `Count` and the other aggregates — and `UpdateAll` and `DeleteAll`. Raw queries take one too: `db.Raw[Row](sql).MaxExecutionTime(d)`.

## Subqueries

Sometimes the rows you want depend on another table — users who have placed an order, or the number of orders each one has. You can put one query inside another instead of writing the SQL by hand:

```go
// Users who have a paid order
paying := db.Model[Order]().Select("user_id").Where(orm.Eq("paid", true))
users, err := db.Model[User]().Where(orm.InQuery("id", paying)).All(ctx)

// Users who have never ordered
none, err := db.Model[User]().
    Where(orm.NotExistsQuery(db.Model[Order]().Where(orm.ColEq("orders.user_id", "users.id")))).
    All(ctx)
```

`InQuery` and `NotInQuery` compare a column with the values the inner query selects, so the inner query must select one column — name it, since `Select("*")` or `Select("orders.*")` there is refused before the query runs. `ExistsQuery` and `NotExistsQuery` ask whether it returns any row; compare a column of each table with `ColEq` to tie the inner query to the outer row.

`Sub` turns a query into a single value, for a column of the result or for a bulk update; like `InQuery`, it needs one named column:

```go
orders := db.Model[Order]().SelectExpr(orm.Expr("COUNT(*)")).Where(orm.ColEq("orders.user_id", "users.id"))

rows, err := db.Model[User]().Select("id").SelectExpr(orm.Sub(orders).As("orders")).As[UserOrders]().All(ctx)

_, err = db.Model[User]().Where(orm.Eq("active", true)).
    UpdateAll(ctx, map[string]any{"order_count": orm.Sub(orders)})
```

A column can also be compared with a subquery's single value — `Eq`, `Ne`, `Gt`, `Gte`, `Lt` and `Lte` take `orm.Sub(q)`, or any `orm.Expr`, as their value — in a `Where` or in a join's condition:

```go
// Each user's most recent order
latest := db.Model[Order]().SelectExpr(orm.Expr("MAX(created_at)")).Where(orm.ColEq("orders.user_id", "users.id"))
rows, err := db.Model[User]().
    JoinTable("orders", orm.And(orm.ColEq("orders.user_id", "users.id"), orm.Eq("orders.created_at", orm.Sub(latest)))).
    All(ctx)
```

An `orm.Expr` there is written in parentheses, as a subquery is, so it is compared whole: `orm.Ne("done", orm.Expr("active AND note IS NULL"))` is `"done" <> (active AND note IS NULL)`, not `("done" <> active) AND note IS NULL`.

`FromSub` reads from a query's results as if they were a table — useful when you want to filter on a total:

```go
totals := db.Model[Order]().Select("user_id").SelectExpr(orm.Expr("SUM(cents) AS cents")).GroupBy("user_id")
big, err := db.Model[UserTotal]().FromSub("totals", totals).Where(orm.Gt("cents", 10000)).All(ctx)
```

The outer query's type is the shape of the derived table's rows, not a model of a table, so it adds no [soft-delete](/docs/orm/writes#soft-deletes) filter even when it has a `DeletedAt`: the subquery's model decides whether trashed rows are in the derived table, and `WithTrashed` belongs on the subquery.

The inner query's arguments are numbered together with the outer query's, so you write `?` as usual. On MySQL and MariaDB, a `Limit` inside `InQuery`, and a subquery that reads the table an `UpdateAll` or `DeleteAll` changes — under `InQuery` or compared with `Eq` and the rest — are rewritten so the server accepts them. An `ExistsQuery` of the table being changed cannot be, and returns an error there; use `InQuery` on its key instead.

## Pagination

```go
page, err := db.Model[Post]().
    Where(orm.Eq("published", true)).
    OrderBy(orm.Desc("created_at")).
    Paginate(ctx, 2, 20)

page.Items       // []Post
page.Total       // rows in the whole result set
page.TotalPages
page.HasNext()
page.HasPrev()
```

In a handler, `c.Page()` reads `?page` (1 when it is missing or malformed) and
`Latest()` is `OrderBy(orm.Desc("created_at"))`:

```go
page, err := orm.Model[Post]().Where(orm.Eq("published", true)).Latest().Paginate(c, c.Page(), 20)
```

`Total` counts the whole result set, ignoring any limit or offset already on the query. Aggregates drop `ORDER BY`, which is meaningless for a count and which PostgreSQL rejects outright.

On a large table, counting every row can take longer than fetching the page. If your page only needs "previous" and "next" links, use `SimplePaginate`, which skips the count:

```go
page, err := db.Model[Post]().OrderBy(orm.Desc("created_at")).SimplePaginate(ctx, 2, 20)

page.Items     // []Post
page.HasNext() // there is at least one more row
page.HasPrev()
```

It asks for one row more than the page holds, so it knows whether another page follows without counting.

Both pages encode as JSON with snake_case keys, ready to return from a handler: `items`, `page`, `per_page`, then `total` and `total_pages` for `Paginate` or `has_more` for `SimplePaginate`.

`Count`, and with it `Total`, counts the rows the query returns, so a grouped or distinct query is counted by its groups or distinct rows:

```go
authors, err := db.Model[Post]().GroupBy("user_id").Count(ctx)           // users who have posted
posters, err := db.Model[Post]().Select("user_id").Distinct().Count(ctx) // the same, by DISTINCT
```

Both are counted as a derived table, `SELECT COUNT(*) FROM (SELECT … GROUP BY …)`, on every database.

The other aggregates work the same way. On a grouped query, `Sum`, `Min` and `Max` cover the rows of the groups the query keeps, after `Having`:

```go
// Revenue from customers with more than one order
revenue, err := db.Model[Order]().
    GroupBy("customer_id").
    Having(orm.RawPredicate("COUNT(*) > ?", 1)).
    Sum[int64](ctx, "cents")
```

`Avg` on a grouped query returns an error instead, because the average of each group's average is not the average of the rows. If you want an average per group, select it with `SelectExpr(orm.Expr("AVG(cents) AS average"))` and read it through `As`. On a `Distinct` query, `Sum` and `Avg` count each distinct value of the column once.

## Scopes

A scope names a filter so it can be reused and composed:

```go
func Published() orm.Scope[Post] {
    return func(q *orm.Query[Post]) *orm.Query[Post] {
        return q.Where(orm.Eq("published", true))
    }
}

func InCategory(id uint64) orm.Scope[Post] {
    return func(q *orm.Query[Post]) *orm.Query[Post] {
        return q.Where(orm.Eq("category_id", id))
    }
}

posts, err := db.Model[Post]().Scope(Published(), InCategory(3)).All(ctx)
```

## Raw SQL

When the builder can't say it, write the statement yourself. Placeholders are
`?` on every database:

```go
type MonthlyReport struct {
    Month string `orm:"column:month"`
    Total int64  `orm:"column:total"`
}

rows, err := db.Raw[MonthlyReport](
    `SELECT strftime('%Y-%m', created_at) AS month, COUNT(*) AS total
     FROM posts WHERE published = ? GROUP BY month`, true,
).All(ctx)
```

Raw queries tolerate columns the destination does not declare — hand-written SQL routinely returns more than the struct models. Model queries do not, so a mistyped `Select` is reported rather than silently dropped. [Raw SQL](/docs/orm/raw-sql) covers placeholders, `IN` lists and PostgreSQL's jsonb operators.

## Next steps

- [Raw SQL](/docs/orm/raw-sql) — placeholders, `IN` lists and literal `?` in
  statements you write yourself.
- [Writes and transactions](/docs/orm/writes) — creating, updating and rolling
  back.
- [Relationships](/docs/orm/relationships) — loading the rows hanging off the
  ones you found.
- [Field descriptors](/docs/orm/field-descriptors) — replacing column strings
  with checked identifiers.
