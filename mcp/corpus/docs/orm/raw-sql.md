---
title: Raw SQL
type: docs
prev: docs/orm/queries
next: docs/orm/writes
weight: 52
sidebar:
  open: true
---

Sometimes the query builder can't say what you mean: a report with a window
function, a recursive CTE, a vendor-specific operator. That's what raw SQL is
for. You write the statement yourself, and the ORM still binds your values,
numbers the placeholders for your database and scans the rows into a struct.

A **placeholder** is a `?` in the SQL where a value goes. You pass the value
separately, so it never becomes part of the SQL text and can't change what the
statement does.

## Run a query

`Raw[T]` runs a `SELECT` and scans each row into a `T`. Columns match fields by
name, as in model queries:

```go
type PostStat struct {
    UserID int64 `orm:"column:user_id"`
    Total  int64 `orm:"column:total"`
}

stats, err := orm.Raw[PostStat](
    "SELECT user_id, COUNT(*) AS total FROM posts WHERE published = ? GROUP BY user_id", true,
).All(c)
```

`First` returns the first row, or `orm.ErrNotFound`. A row may carry columns
your struct doesn't declare; they are dropped, because hand-written SQL
routinely returns more than the struct models.

`orm.Raw` runs on the connection or transaction your context carries — see
[Connections and transactions](/docs/orm/connections). On a handle you hold,
`db.Raw[T]` and `tx.Raw[T]` do the same.

## Run a statement

`Exec` runs anything that returns no rows — an `UPDATE`, a `DELETE`, DDL:

```go
res, err := orm.Exec(c, "UPDATE posts SET published = ? WHERE user_id = ?", false, userID)
n, _ := res.RowsAffected()
```

`db.Exec` and `tx.Exec` do the same on a handle.

## Placeholders are `?` on every database

Write `?` whatever database you run on. PostgreSQL numbers its parameters —
`$1`, `$2` — so the ORM rewrites each `?` for it just before the statement is
sent; MySQL, MariaDB and SQLite get `?` as written. The same statement runs on
all of them:

```go
orm.Raw[PostStat]("SELECT … WHERE published = ? AND created_at > ?", true, since)
// PostgreSQL receives: … WHERE published = $1 AND created_at > $2
```

Only a `?` in the SQL itself is a placeholder. One inside a string, a quoted
name or a comment is left alone:

```go
orm.Exec(c, "UPDATE posts SET title = ? WHERE title = 'Why?' -- or is it?", "Because")
// PostgreSQL receives: UPDATE posts SET title = $1 WHERE title = 'Why?' -- or is it?
```

What counts as a string, a name or a comment follows your database:

| Database | Left alone |
| --- | --- |
| all | `'…'` strings (`''` inside one), `"…"`, `-- …` and `/* … */` comments |
| PostgreSQL | `E'…'` strings with backslash escapes, `$$…$$` and `$tag$…$tag$` dollar quotes, nested `/* /* */ */` comments |
| MySQL, MariaDB | `'…'` and `"…"` with backslash escapes (`'it\'s'`), `` `…` `` names, `# …` comments; `-- ` needs a space after it |
| SQLite | `` `…` `` and `[…]` names |

MySQL's executable comments, `/*! … */`, are SQL to MySQL, so a `?` inside one
is a placeholder.

### A literal `?` is written `??`

PostgreSQL's jsonb operators are spelled with a question mark: `?` (does the
key exist), `?|` (any of these keys) and `?&` (all of them). Write them doubled,
and they reach the server as one:

```go
docs, err := orm.Raw[Doc]("SELECT id FROM docs WHERE data ?? 'key' AND owner_id = ?", ownerID).All(c)
// PostgreSQL receives: SELECT id FROM docs WHERE data ? 'key' AND owner_id = $1

orm.Raw[Doc]("SELECT id FROM docs WHERE data ??| ARRAY['a', 'b']")
orm.Raw[Doc]("SELECT id FROM docs WHERE data ??& ARRAY[?, ?]", "a", "b")
```

A single `?` there would be read as a placeholder, and the statement fails
with `orm.ErrArgumentCount` before it reaches the database. Its message
reminds you to double the mark.

### The count is checked first

If the number of `?` and the number of values you pass differ, the statement
isn't sent. You get `orm.ErrArgumentCount`, naming both numbers:

```go
_, err := orm.Exec(c, "DELETE FROM posts WHERE id = ? AND user_id = ?", id)
// orm: the placeholders and the arguments differ in number: 2 placeholders, 1 argument
```

### Statements written with `$1`

A statement you wrote with PostgreSQL's own `$1`, `$2` and no bare `?` is sent
exactly as you wrote it (a `??` apart), so SQL written for PostgreSQL before
keeps working. Mixing the two in one statement is refused with
`orm.ErrMixedPlaceholders`: pick one. On SQLite, `?1` and `$1` are left alone
the same way.

### Sending SQL untouched

When you need the database to see your text exactly — no rewriting, nothing
counted — wrap it in `orm.Verbatim`:

```go
orm.Exec(c, orm.Verbatim("SELECT data ? 'key' FROM docs WHERE id = $1"), id)
```

## Lists for `IN`

An `IN` list needs one placeholder per value. Pass the slice through
`orm.InList`, write a single `?`, and the ORM writes the rest:

```go
_, err := orm.Exec(c, "UPDATE posts SET published = ? WHERE id IN (?)", false, orm.InList(ids))
// with three ids, PostgreSQL receives: … WHERE id IN ($2, $3, $4)
```

Each value is bound on its own. `InList` works in `Raw`, `Exec` and every
fragment below, and takes a slice of any type.

An empty list matches no row: `IN (?)` is written `IN (NULL)`. Under `NOT IN`
that would match no row either, which is almost never what you meant, so the
statement is refused with `orm.ErrEmptyNotIn`. Leave the condition out when
the list is empty:

```go
q := orm.Model[Post]()
if len(hidden) > 0 {
    q = q.Where(orm.RawPredicate("id NOT IN (?)", orm.InList(hidden)))
}
```

A slice passed without `InList` is one value. On PostgreSQL that binds an
array, which is what `= ANY(?)` wants:

```go
orm.Raw[Post]("SELECT * FROM posts WHERE id = ANY(?)", ids) // PostgreSQL only
```

## A built query inside your SQL

Sometimes the builder can write most of a query but not the statement around
it — a `LEFT JOIN` to a derived table, a `UNION`, two sums in one round trip.
Keep the builder for the inner query and pass it to `Raw` or `Exec` with
`orm.Sub`. Its `SELECT` is written in place of the `?`, so write the
parentheses yourself:

```go
submissions := orm.Model[Submission]().Select("id", "survey_id").Where(orm.Gte("score", 3))

rows, err := orm.Raw[SurveyRow](`SELECT s.id, s.title, COUNT(x.id) AS responses
    FROM surveys s
    LEFT JOIN (?) x ON x.survey_id = s.id
    WHERE s.tenant_id = ?
    GROUP BY s.id, s.title`, orm.Sub(submissions), tenantID).All(c)
// PostgreSQL: … LEFT JOIN (SELECT "id", "survey_id" FROM "submissions" WHERE "score" >= $1) x … WHERE s.tenant_id = $2
```

You don't render anything yourself. The query is rendered when the statement
runs, on the same connection or transaction, so:

- a query built with `orm.Model[T]()` needs no `.On(conn)`;
- inside a transaction it reads what the transaction wrote;
- a tenant-scoped model is filtered by the statement's tenant, and fails with
  `orm.ErrNoTenant` when there is none;
- its arguments are bound where it stands, and PostgreSQL's `$1, $2, …` run on
  through it, whatever comes before or after.

| Where | Write |
| --- | --- |
| a derived table | `FROM (?) t`, `JOIN (?) x ON …` |
| a list of values | `id IN (?)` |
| a compound | `? UNION ?` — no parentheses, which SQLite does not take there |

A query read into a row type of its own (`.As[R]()`) goes in with
`orm.SubProjection(p)`. An alias belongs in your SQL, not on the query:
`orm.Sub(q).As("x")` is refused here.

To see a query's SQL as it would run with a context, use `orm.SQLOf`. Prefer
`orm.Sub` for putting a query inside a statement: it numbers placeholders for
you.

```go
sql, args, err := orm.SQLOf(c, submissions)
```

## Fragments in a built query

When most of a query fits the builder and one piece doesn't, keep the builder
and hand it just that piece. The same rules apply to every fragment —
`?` numbered where it stands in the statement, `??` for a literal `?`,
`InList` for a list, the count checked before anything is sent:

| For | Use |
| --- | --- |
| a condition | `orm.RawPredicate("lower(email) = ?", email)` |
| a column of the result | `SelectExpr(orm.Expr("lower(email) AS email"))` |
| a grouping | `GroupByExpr(orm.Expr("date(created_at)"))` |
| an ordering | `orm.RawOrdering("(slug = ?) DESC", slug)` |
| a `Having` | `Having(orm.RawPredicate("COUNT(*) > ?", 5))` |

```go
boards, err := orm.Model[Board]().
    Where(orm.Eq("public", true), orm.RawPredicate("tags ?? ?", "featured")).
    OrderBy(orm.RawOrdering("(slug = ?) DESC", current), orm.Asc("name")).
    Limit(20).
    All(c)
// PostgreSQL: … WHERE "public" = $1 AND tags ? $2 ORDER BY (slug = $3) DESC, "name" ASC LIMIT $4
```

## SQL outside the ORM

If your code runs SQL on the pool directly — a `db.Connection`'s `*sql.DB` —
`db.Rebind` applies the same rules for that connection's dialect, and
`db.InList` spreads a list:

```go
query, args, err := db.Rebind(conn.Dialect(), "DELETE FROM jobs WHERE id IN (?)", db.InList(ids))
if err != nil {
    return err
}
_, err = conn.SQLDB().ExecContext(ctx, query, args...)
```

GORM and Bun rewrite `?` themselves, so code using them needs neither.

## Next steps

- [Queries](/docs/orm/queries) — the builder, which covers most of what you
  would otherwise write by hand.
- [Connections and transactions](/docs/orm/connections) — which connection a
  raw statement runs on.
