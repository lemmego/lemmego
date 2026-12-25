---
title: ORM Overview
type: docs
prev: docs/frontend/mobile-contributions
next: docs/orm/queries
weight: 50
sidebar:
  open: true
---

Your data lives in a database, in tables of rows and columns. Your Go code
works in structs. Something has to carry values across that gap, and if you do
it yourself you write SQL as strings, scan each column into each field by
hand, and find your mistakes at runtime.

An **ORM** — object-relational mapper — does that carrying for you. You write
Go, and it writes the SQL:

```go
users, err := db.Model[User]().Where(orm.Eq("active", true)).All(ctx)
```

That becomes `SELECT * FROM users WHERE active = $1`, and the rows come back
as `[]User` with every field already filled in. Note what the `[T]` buys you:
you get `[]User`, not a bag of `any` you have to assert. Ask for a field that
does not exist and your build fails rather than your page.

The **Lemmego ORM** is the one `lemmego new` sets up by default, built
directly on Go's own `database/sql`.

It stands alone. Its only dependencies are `database/sql`, two small naming libraries shared with the CLI and migration modules so that table names agree, and `lemmego.org/app/ctxkey`, a leaf package that declares one type. Nothing about it requires the framework:

```go
sqlDB, _ := sql.Open("pgx", dsn)
db := orm.Open(sqlDB, orm.Postgres())
```

That is the whole setup.

In an application you rarely hold `db` at all. The connector puts the
connection into every request's, job's and command's context, and
`orm.Model[T]()` runs on whatever the context it is given carries:

```go
users, err := orm.Model[User]().Where(orm.Eq("active", true)).All(c)
```

[Connections and transactions](/docs/orm/connections) covers the default
connection, switching databases, read replicas and transactions that need no
`tx` parameter.

### Supported databases

PostgreSQL, MySQL and SQLite. Every feature documented in this section is exercised against all three on each test run.

## ORM or GPA?

Both ship with the framework, and they are not rivals.

| | Lemmego ORM | [GPA](/docs/database/) |
|---|---|---|
| Scope | SQL only | SQL, MongoDB, Redis, and more |
| API | Query builder with relationships | Uniform `Repository[T]` per backend |
| Relationships | `hasOne`, `hasMany`, `belongsTo`, many-to-many | Preload by name |
| Best for | A SQL application you want to write SQL-shaped code against | Code that must run across storage engines |

If you want both, [`gpaorm`](/docs/orm/gpa-adapter) implements the GPA contracts on top of the ORM, so code written against `gpa.Repository[T]` runs on it unchanged.

## Installation

A project scaffolded with `lemmego new` already has it. To add it by hand:

```bash
go get lemmego.org/orm
go get lemmego.org/connectors/orm   # wires it into the app lifecycle
```

Import the connector by its name, `ormconnector "lemmego.org/connectors/orm"`. Its package is `ormconnector`, not `orm`, and left unnamed, goimports takes the import for `orm` — the name `lemmego.org/orm` already has — and adds a second one beside it. The same goes for `gormconnector`, `bunconnector` and the GPA adapters `gpaorm`, `gpagorm`, `gpabun`, `gpamongo` and `gparedis`; `review-code` reports an unnamed one.

Register the connector in `bootstrap/providers.go`:

```go
func LoadProviders() []app.Provider {
    return []app.Provider{
        &fs.Provider{},
        &session.Provider{},
        &ormconnector.Provider{},
        // ...
    }
}
```

The connector reads the same `sql` configuration the other connectors read, opens the connection, and publishes `*orm.DB` to the service container:

```go
db := a.Services().MustGet[*orm.DB]()   // or ormconnector.Get(a)
```

It builds its DSN with the migration module's own `DataSource` and derives the ORM dialect from the same driver name, so the ORM and `lemmego migrate` always resolve the same database.

## Prepared statements

A query with arguments runs on a statement prepared once per pool connection
and kept, instead of one prepared, run and thrown away on every call. Over a
network that is a round trip or two saved per query: a repeated `Find` is
answered in one round trip instead of two or three. It is on by default and
needs nothing from you.

On PostgreSQL the driver does it. pgx prepares and caches every statement with
arguments on each connection — up to 512 per connection — so the ORM keeps no
cache of its own there, and `DB_STATEMENT_CACHE` and `DB_STATEMENT_CACHE_SIZE`
do not apply — set on a Postgres connection, either fails `config:check` and
the boot. A table altered under a cached statement by another process
makes PostgreSQL answer "cached plan must not change result type" before
anything has run; outside a transaction the ORM runs the statement again, on a
connection whose copy is then gone, and inside one the transaction fails once
with the server's error. Behind PgBouncer in transaction mode before 1.21, or
with `max_prepared_statements = 0`, add `default_query_exec_mode=exec` to
`DB_PARAMS` (or the URL) so pgx keeps no named statements.

On MySQL, MariaDB, SQLite and libSQL the ORM keeps the statements.

What is kept, and when the ORM steps aside:

- **Reads with arguments**, including `INSERT … RETURNING`. Writes through
  `Exec`, queries without arguments and text holding several statements run
  as they always did.
- **At most `DB_STATEMENT_CACHE_SIZE` statements** per pool, 64 by default,
  least recently used out first. A statement is kept the second time its text
  is seen, so SQL generated per call — an `IN` list of varying length — does
  not push out the statements that repeat.
- **Each is prepared on every connection that runs it**, so the server holds
  up to the cache size times `DB_MAX_OPEN_CONNS` of them. MySQL caps that
  across all its clients at `max_prepared_stmt_count`, 16382 by default; the
  default of 64 on a pool of 100 is 6400, room for two processes. Size the
  cache against that if you run more.
- **A schema change drops them.** Every migration run in the process, and DDL
  run through the ORM, clears the cache. A migration run by another process —
  a deploy — can leave a kept statement describing the old table; PostgreSQL
  then answers "cached plan must not change result type", and the ORM drops
  the statement and runs the query again. Inside a transaction it cannot run
  it again, because PostgreSQL has already aborted the transaction: that
  transaction fails once with the server's error, and the next one does not.
- **A transaction uses a kept statement but never prepares one**, since that
  would take a second connection from the pool while the transaction holds
  one.
- **A server that loses or refuses them turns the cache off** for the rest of
  the pool's life and runs the query as usual: a connection pooler that does
  not track prepared statements ("prepared statement … does not exist") or a
  MySQL server out of room for them.

Turn it off, or size it, with:

```bash
DB_STATEMENT_CACHE=false     # behind PgBouncer in transaction mode before 1.21,
                             # or with max_prepared_statements = 0
DB_STATEMENT_CACHE_SIZE=200  # the default is 64
```

PgBouncer 1.21 and later keeps prepared statements in transaction mode once
`max_prepared_statements` is above zero, and any pooler in session mode keeps
them; leave the cache on there. A MySQL DSN with
`interpolateParams=true` already asks for no server-side statements, so the
cache stays off for it. Opening the ORM yourself, `orm.WithStatementCache(n)`
sizes it and `orm.WithStatementCache(0)` turns it off; `db.StatementCache()`
reports it.

The statement logger and [observe](/docs/observe/) see every query as before:
each execution of a kept statement is recorded under the request that ran it.

## A first query

```go
type User struct {
    ID        int       `orm:"primaryKey;autoIncrement"`
    Email     string    `orm:"column:email_address"`
    Active    bool
    CreatedAt time.Time
    UpdatedAt time.Time
    Posts     []Post    `orm:"hasMany:UserID"`
}

users, err := db.Model[User]().
    Where(orm.Eq("active", true)).
    With("Posts").
    OrderBy(orm.Desc("created_at")).
    Limit(20).
    All(ctx)
```

`Model[T]` and `Raw[T]` are generic **methods**, available on both `*orm.DB` and `*orm.Tx`, so a transaction is a drop-in replacement for the connection.

## Conventions

- **Table names** come from the model name: snake_case, then pluralised. `Category` becomes `categories`. This is the same pipeline the CLI and migration modules use, so a model and a generated migration agree. Implement `TableName() string` to override.
- **Column names** default to the snake_case field name. `orm:"column:email_address"` overrides.
- **Primary keys** are declared with `orm:"primaryKey"`, and `autoIncrement` marks a generated key so it is written back to the entity after insert.
- A `db:"..."` tag is honoured as a fallback, so models generated before the ORM existed map without edits.
- **A relation field** holds values or pointers: `[]Post` or `[]*Post` for a
  to-many relation, `Post` or `*Post` for a single one. A loaded pointer
  points at the ORM's own copy of the row.
- Fields that cannot round-trip through a single column — nested structs, slices of structs — are skipped rather than mapped.

## Next steps

- [Queries](/docs/orm/queries) — predicates, projections, pagination, scopes
- [Relationships](/docs/orm/relationships) — eager loading and associations
- [Writes and transactions](/docs/orm/writes) — upserts, soft deletes, savepoints
- [Field descriptors](/docs/orm/field-descriptors) — compile-time checked columns
- [GPA adapter](/docs/orm/gpa-adapter) — running GPA code on the ORM
