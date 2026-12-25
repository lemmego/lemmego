---
title: Writing Migrations
type: docs
prev: docs/migrations/column-types
next: docs/migrations/running-migrations
weight: 83
sidebar:
  open: true
---

## Structure

A migration is a Go file in `internal/migrations/` that registers itself with
`migration.Add`: a name, a step to apply it, and a step to undo it.

```go
package migrations

import "lemmego.org/migration"

var _ = migration.Add("20250706000001_create_users_table",
    migration.Create("users", func(t *migration.Table) {
        t.ID()
        t.String("email", 255)
        t.String("name", 255)
        t.Timestamps()

        t.Index("email").Unique().Name("users_email_key")
    }),
    migration.Drop("users"),
)
```

The name is the file's name without `.go`, and the CLI writes both:

```shell
lemmego g migration create_users_table
```

Its leading digits — a `YYYYMMDDHHMMSS` timestamp, in UTC — are the
**version**, which is what `schema_migrations` records and what orders the
migrations. The rest describes it, and is what `migrate up` prints. The name
is written exactly once; a second migration claiming the same version stops
the program at start-up, naming both, because only one of them would ever run.

`var _ =` registers the migration when the package is imported, so the
application imports `internal/migrations` once, as a generated project does.
Registering is a map insert: nothing is rendered and no database is touched
until a migration run applies the step, for the database being migrated.

## Steps

Add's second and third arguments are **steps** — anything with
`Apply(tx *sql.Tx) error`:

| Step | Does |
|---|---|
| `migration.Create`, `Alter`, `Drop` | the schema, rendered for the database being migrated |
| `migration.SQL(stmt, …)` | each statement in turn, one per argument |
| `migration.SQLFor(fn)` | the statements `fn` returns for the database being migrated |
| `migration.Steps(step, …)` | several steps, in order |
| `migration.Func(func(tx *sql.Tx) error)` | anything else: moving data, DDL that depends on what is there |

`SQL` takes one statement per argument because MySQL's driver refuses several
in one call unless the connection string opts into `multiStatements`.

```go
var _ = migration.Add("20250706000002_add_published_at_to_posts",
    migration.Steps(
        migration.Alter("posts", func(t *migration.Table) {
            t.DateTime("published_at", 6).Nullable()
        }),
        migration.SQL(`UPDATE posts SET published_at = created_at`),
    ),
    migration.Alter("posts", func(t *migration.Table) {
        t.DropColumn("published_at")
    }),
)
```

`SQLFor` is for SQL that differs per database. The function receives the
dialect — `"sqlite"`, `"mysql"` (MySQL and MariaDB) or `"postgres"` — as any
string type, so a module's own `func(db.Dialect) []string` fits as it is:

```go
var _ = migration.Add("20250903034030_create_remember_tokens_table",
    migration.SQLFor(auth.RememberTokensTable),
    migration.SQL(`DROP TABLE IF EXISTS remember_tokens`),
)
```

A function returning no statements for a database fails the migration naming
it, so a module that ships no schema for MySQL says so rather than migrating
nothing.

A `nil` down makes a migration that cannot be reverted; `migrate down` stops
at it with an error naming it. `migration.AddIn("billing", name, up, down)`
registers in a [migration set](/docs/migrations/running-migrations).

A schema step reports what `Build` would panic over — a foreign key with no
table, an alteration SQLite cannot make — as the migration's error.

### Migrations written before v0.8

Files that register with `migration.GetMigrator().AddMigration(&migration.Migration{…})`
keep working, and nothing needs rewriting. If you do rewrite one with `Add`,
give it the same version as its name's prefix — `"20250706000001"` becomes
`"20250706000001_create_users_table"` — and a database that has applied it
recognises it as applied: `schema_migrations` holds only the version.

## The whole batch is one transaction

`migrate up` opens **one** transaction, runs every pending migration in it,
and commits once — bounded by `MIGRATION_TIMEOUT` (ten minutes by default; see
[The timeout](/docs/migrations/running-migrations#the-timeout)) for all of them
together. That has three consequences worth knowing before you write
anything unusual:

- **A failure anywhere rolls back everything** in that run, not just the
  migration that failed. There are no savepoints between them.
- **`CREATE INDEX CONCURRENTLY` is impossible**, because it cannot run inside
  a transaction.
- **The timeout bounds the whole run**, so a migration that rewrites a very
  large table may need `--timeout` raised (or `0`) for that deploy.

PostgreSQL's DDL is transactional, so `CREATE FUNCTION`, `CREATE TRIGGER` and
`CREATE EXTENSION` are all fine inside it. MySQL and MariaDB commit each DDL
statement implicitly, so there a failure rolls back only the statements that
were not DDL, and the schema changes before it stay applied.

## Raw SQL

`migration.SQL` and `migration.Func` are the sanctioned escape hatch, not a
workaround: anything the builder cannot say is still sayable, and the two mix
freely in `Steps`:

```go
var _ = migration.Add("20250706000003_create_articles_table",
    migration.Steps(
        migration.Create("articles", func(t *migration.Table) {
            t.ID()
            t.ForeignID("user_id").Constrained().CascadeOnDelete()
            t.Text("body").Default("")
            t.SoftDeletes()

            t.Check("articles_body_present", "length(body) > 0")
            t.Index("user_id", "deleted_at").Name("articles_author_idx")
        }),
        // PostgreSQL-only, so there is nothing for the builder to render per
        // database: a generated column and the index over it.
        migration.SQL(
            `ALTER TABLE articles ADD COLUMN search_vector tsvector
               GENERATED ALWAYS AS (to_tsvector('english', coalesce(body, ''))) STORED`,
            `CREATE INDEX articles_search_idx ON articles USING GIN (search_vector)`,
        ),
    ),
    migration.Drop("articles"),
)
```

What belongs in each half is in
[What still needs raw SQL](/docs/migrations/schema-builder#what-still-needs-raw-sql).
The short version: if every database can do it, declare it, because the
declaration renders differently on each and hand-written SQL does not.

## Writing a down that works

A down migration returns the schema to what the *previous* version of your
code creates. Two things make that harder than it looks.

**Drop in reverse dependency order.** `migration.Drop` emits a bare
`DROP TABLE` with no `CASCADE`, so a table still referenced by a foreign key
refuses to go:

```go
migration.Steps(
    migration.Drop("post_comments"),
    migration.Drop("posts"),
)
```

**Use `IfExists` when you are undoing a change to a table you did not
create.** A rollback should not fail because the constraint it removes is
already gone:

```go
migration.Alter("users", func(t *migration.Table) {
    t.DropCheck("users_handle_not_reserved").IfExists()
})
```

MySQL has no `IF EXISTS` on an `ALTER TABLE` drop action, so `Validate`
refuses it there — see
[Altering a table](/docs/migrations/schema-builder#altering-a-table).

## Files outlive the code they were written against

A migration that has run is history. Changing what it emits changes what a
*fresh* database gets and nothing else, so an existing database and a new one
drift apart — which is how a `pg_dump` comparison stops being able to tell
you anything.

If you do rewrite old migrations — to adopt a builder feature that did not
exist when they were written, say — the check that makes it safe is a schema
diff rather than a review:

```shell
createdb before && createdb after
# migrate `before` on the old code, `after` on the new
pg_dump --schema-only --no-owner before > before.sql
pg_dump --schema-only --no-owner after  > after.sql
diff before.sql after.sql
```

An empty diff means the rewrite is a restatement. A non-empty one names
exactly what you changed — usually an index or constraint name, which is the
thing worth not changing.

## Next steps

- [Running migrations](/docs/migrations/running-migrations) — applying and
  rolling back what you wrote.
- [Column types reference](/docs/migrations/column-types) — the column methods
  available to you.
- [Deployment](/docs/deployment/) — running migrations on the way to
  production.
