---
title: Migrations
type: docs
prev: docs/database/libsql
next: docs/migrations/schema-builder
weight: 80
sidebar:
  open: true
---

Your database has a shape — which tables exist, which columns they have. That
shape has to change as you build, and it has to change the same way on your
laptop, on your colleague's, and on the server. Doing it by hand means somebody
eventually runs the wrong statement, or forgets one, and finds out when the
application breaks against a database that is subtly different.

A **migration** is that change written down as a file: a name, what to do to
apply it, and what to do to undo it. You commit those files alongside your
code, so the shape of your database has a history exactly like the rest of
your project, and any machine can be brought up to date by running them in
order.

```go
var _ = migration.Add("20250706000001_create_users_table",
    migration.Create("users", func(t *migration.Table) { /* … */ }), // up
    migration.Drop("users"),                                          // down
)
```

`lemmego/migration` runs them for you against SQLite (and libSQL), MySQL,
MariaDB or PostgreSQL, and gives you a **schema builder** so a column you
declare once is rendered correctly for whichever one you are on. Where a
database can do something the others cannot, `migration.SQL` runs the SQL you
write — that is expected, not a workaround.

```go
package migrations

import "lemmego.org/migration"

var _ = migration.Add("20250706000001_create_users_table",
    migration.Create("users", func(t *migration.Table) {
        t.ID()
        t.String("email", 255)
        t.String("handle", 30)
        t.Timestamps()

        t.Check("users_handle_format", `handle ~ '^[a-z0-9][a-z0-9_]{1,29}$'`)
        t.Index("email").Unique().Name("users_email_key")
    }),
    migration.Drop("users"),
)
```

The name is written once. Its leading digits are the version the migrator
records, so files sort in the order they were made.

## What it does

- **Bidirectional** — an up and a down per migration, so a deploy is
  reversible.
- **Dialect-aware** — one declaration, a rendering per database. Keys,
  unsigned integers, timestamps with zones, enums, inline versus standalone
  indexes, and every `ALTER TABLE` drop action differ between them, and the
  builder knows how. Each migration is rendered when it runs, for the
  database being migrated.
- **Refuses rather than guesses** — a partial index on MySQL, a tolerant drop
  on MySQL, a column change on SQLite, a foreign key with no table: each is an
  error instead of SQL the server will reject, or worse, SQL it will accept
  with the part you wanted silently missing.
- **Tracked** — applied migrations are recorded in `schema_migrations`,
  grouped into a batch per run.

## Getting started

Generate a migration:

```shell
lemmego g migration create_users_table
```

Apply it:

```shell
lemmego run migrate up
```

Then read [Schema Builder](/docs/migrations/schema-builder) for what you can
declare, [Column Types](/docs/migrations/column-types) for what each method
gives you per database, [Writing Migrations](/docs/migrations/writing-migrations)
for the shape of a file and the one-transaction rule, and
[Running Migrations](/docs/migrations/running-migrations) for the CLI.

## Common pitfalls

Each is covered again in context. These three are worth knowing up front:

- **The whole run is one transaction**, with a 30-second budget, so
  `CREATE INDEX CONCURRENTLY` is impossible and a failure anywhere rolls back
  every migration in that run. See
  [Writing migrations](/docs/migrations/writing-migrations#the-whole-batch-is-one-transaction).
- **SQLite cannot alter a constraint or a column type** — the builder refuses
  rather than emitting SQL it will reject; rebuilding the table is a migration
  you write.
- **A database default reaches a row the ORM inserts only through
  `orm:"default"`** — the ORM names every mapped column in its `INSERT`, so a
  `Default(true)` column is written with Go's zero value unless the field
  carries that tag, which leaves it out while it holds its zero value (and so
  can never insert `false` there). Set the value on the model when you need
  both.

## Next steps

- [Schema builder](/docs/migrations/schema-builder) — the fluent API for
  tables, columns and keys.
- [Writing migrations](/docs/migrations/writing-migrations) — the shape of a
  migration file, up and down.
- [Running migrations](/docs/migrations/running-migrations) — the commands, and
  what `--step` counts.
