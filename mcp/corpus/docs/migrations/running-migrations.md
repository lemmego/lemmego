---
title: Running Migrations
type: docs
prev: docs/migrations/writing-migrations
next: docs/logging
weight: 84
sidebar:
  open: true
---

## Commands

```shell
lemmego run migrate up          # apply everything pending
lemmego run migrate down        # roll back
lemmego run migrate status      # what has run and what has not
lemmego run migrate create -n create_users_table
```

Each of `up` and `down` takes `--step` (`-s`), `up`, `down` and `fresh` take
`--timeout`, and each command takes `--driver` (`-d`) and `--dsn` (`-u`) to
point at a database other than the one the application is configured with.

## What `--step` counts

**Migrations, on both commands.** `--step 2` on `down` reverts the two most
recently applied migrations.

With no `--step`, `down` reverts the whole of the latest batch — everything
applied by the most recent `migrate up`. On a project whose schema went up in
one command, that is the entire schema, so prefer an explicit `--step` unless
you mean it.

```shell
lemmego run migrate down --step 1    # the last migration
lemmego run migrate down             # the last batch
```

## One transaction per run

`up` opens a single transaction, runs every pending migration inside it, and
commits once. A failure anywhere rolls back the entire run; there are no
savepoints between migrations. `down` works the same way.

On Postgres and SQLite this is what makes a failed deploy leave a schema that
is either entirely before or entirely after, and what makes
`CREATE INDEX CONCURRENTLY` impossible — see
[The whole batch is one transaction](/docs/migrations/writing-migrations#the-whole-batch-is-one-transaction).

{{< callout type="warning" >}}
**On MySQL and MariaDB a failed run can leave part of itself applied.** Those
servers commit each DDL statement implicitly — `CREATE TABLE`, `ALTER TABLE`,
`DROP`, `CREATE INDEX` — so the transaction cannot take them back. When a
migration fails halfway, or the run times out, the statements before the
failure stay applied while `schema_migrations` does not record the migration.
Keep one schema change per migration where you can, and write a migration that
may be re-run after a failure to tolerate what it already did (`IF NOT EXISTS`,
`IF EXISTS`).
{{< /callout >}}

## The timeout

A run is bounded — the whole batch, from `BEGIN` to `COMMIT` — by
`MIGRATION_TIMEOUT`, ten minutes when it is unset:

```shell
MIGRATION_TIMEOUT=30m lemmego run migrate up    # this deployment's bound
lemmego run migrate up --timeout 0              # no bound, for this run
lemmego run migrate up --timeout 45m            # this run only
```

The value is a duration with its unit (`90s`, `15m`, `1h`); a bare number is
refused rather than guessed. `0` means no bound. A run that exceeds it is
rolled back and fails saying so. The bound is there for a run that hangs —
waiting on a lock another session holds — not as a budget: an `ALTER` that
rewrites a large table takes minutes, and on MySQL and MariaDB cancelling it
halfway leaves the statements before it applied. In code,
`migration.GetMigrator().SetTimeout(d)` sets it.

## How it works

1. `Init()` creates the `schema_migrations` table if it is absent.
2. Migrations already recorded there are marked done in memory.
3. `up` applies the pending ones in version order and records them against a
   new batch number.
4. `down` reverts in reverse version order — a number of migrations, or the
   latest batch.

## Pointing at another database

The `--dsn` flag is how you run migrations against a scratch database, which
is the cheapest way to check that a migration is reversible before it reaches
anything you care about:

```shell
createdb myapp_scratch
lemmego run migrate up   -u "postgres://user@localhost:5432/myapp_scratch?sslmode=disable"
lemmego run migrate down -u "postgres://user@localhost:5432/myapp_scratch?sslmode=disable"
dropdb myapp_scratch
```

Up, down, and up again on a throwaway database catches the two failures a
review does not: a down that leaves a table behind because something still
references it, and an up that only works on an empty schema.

## Which database migrate connects to

`migrate` resolves its DSN in this order, taking the first that is set:

1. `--dsn`
2. `DATABASE_URL_UNPOOLED`
3. `DATABASE_URL`
4. the `DB_*` settings the application itself connects with — `DB_URL`, or
   `DB_HOST`, `DB_PORT`, `DB_USERNAME`, `DB_PASSWORD`, `DB_DATABASE`,
   `DB_PARAMS` and `DB_SSLMODE`

A present-but-empty variable is treated as absent, so a stray line in a `.env`
does not shadow the next source.

The `DB_*` settings are read and turned into a DSN by the same code the
database connectors use, so the migrator and your application cannot name
different databases. On Postgres, `sslmode` is `disable` unless `DB_SSLMODE`
or `DB_PARAMS` says otherwise — set `DB_SSLMODE=require` wherever the database
is not on the same machine.

### Never migrate through a connection pooler

`DATABASE_URL_UNPOOLED` is checked first, and the ordering matters.

Managed providers such as Neon and Supabase publish two URLs for one database:
a pooled one fronted by PgBouncer in transaction mode, and a direct one. Their
quickstarts point you at the pooled URL, so that is usually what ends up in
`DATABASE_URL` — and it is the wrong endpoint for a migration, twice over.

pgx prepares every parameterised query as a named statement on the
connection that runs it, and runs it from there next time. Under transaction
pooling the next query may reach a backend that never saw the statement, and
the migrator's own bookkeeping queries are parameterised. So a schema change
can fail partway through a deploy, reporting a statement nobody wrote:

```text
ERROR: prepared statement "stmtcache_…" does not exist (SQLSTATE 26000)
```

It is intermittent, depends on which backend answers, and can leave a schema
half-changed.

Pooled connections are also session-less by design, so anything a migration
does that outlives a single statement — an advisory lock, a `SET`, a
session-scoped temp table — applies to whichever backend answered rather than
to the migration.

Set both variables and the right endpoint is chosen for you:

```shell
DATABASE_URL=postgres://...-pooler.../db?sslmode=require
DATABASE_URL_UNPOOLED=postgres://.../db?sslmode=require
```

An explicit `--dsn` still wins, including when you deliberately want the pooled
endpoint.

## Next steps

- [The connection seam](/docs/database/connection-seam/) — where the migrator's
  connection comes from.
- [Deployment](/docs/deployment/) — migrating a production database.
- [Testing](/docs/testing/) — a migrated database per test.
