## When to use this skill

When adding, editing or rolling back a migration in a Lemmego project.

## Check first

Run `migration-status` before writing one, and generate the file with
`lemmego g migration <name>` (or `migrate create <name>`) so the version is a
fresh UTC timestamp.

## The shape

```go
var _ = migration.Add("20261225000000_create_posts",
	migration.Create("posts", func(t *migration.Table) {
		t.ID()
		t.ForeignID("user_id").Constrained().CascadeOnDelete()
		t.String("title", 255)
		t.Enum("status", "draft", "published").Default("draft")
		t.Timestamps()
		t.SoftDeletes()
	}),
	migration.Drop("posts"),
)
```

- The name is written once; its digits are the version `schema_migrations`
  records. Two migrations with one version panic at start-up naming both.
- Up and down are steps: `Create`/`Alter`/`Drop`, `migration.SQL(stmt, …)`
  (one statement per argument — MySQL refuses several in one call),
  `migration.SQLFor(fn)` for SQL that differs per database (fn gets
  "sqlite", "mysql" or "postgres"; a module's `func(db.Dialect) []string`
  such as `auth.RememberTokensTable` fits as is), `migration.Steps(…)`, and
  `migration.Func(func(tx *sql.Tx) error)`. A nil down is irreversible.
- Drop in reverse dependency order: `migration.Drop` has no `CASCADE`.
- Files registered with `GetMigrator().AddMigration(...)` still work. When
  rewriting one with `Add`, keep the version as the name's prefix and it stays
  applied.

## What the builder renders

- `ForeignID(col)` is `BIGINT UNSIGNED` on MySQL/MariaDB, `BIGINT` on
  Postgres, `INTEGER` on SQLite — the type `ID()` references, no sequence.
  `Nullable()` goes before `Constrained`; `NullOnDelete` needs it. Without
  `Constrained`/`On` it is only a column. For a UUID or composite key declare
  the column and use `Foreign(...).References(...).On(...)`.
- `Enum` is constrained everywhere: native `ENUM` on MySQL/MariaDB, a `CHECK`
  on Postgres and SQLite.
- Derived index names are `<table>_<columns>_index` (unique keys `_unique`);
  one over 63 bytes is cut and hashed. A name you set with `Name(...)` is used
  as written — set one when a later migration will drop it.
- `TimestampTz(name, 6)` is `TIMESTAMP(6) WITH TIME ZONE` on Postgres; SQLite
  date and time columns never carry a precision.
- SQLite cannot alter a column or a constraint: the builder refuses (a schema
  step returns the refusal as the migration's error). Rebuild the table
  yourself, or declare the constraint in the `Create`.

## A database default and the ORM

The ORM names every mapped column in its `INSERT`, so a `Default(true)`
column is written with Go's zero value unless the field is tagged
`orm:"default"`, which leaves it out while it is zero (and so can never insert
`false` there). Set the value on the model when you need both.

## The whole batch is one transaction

So `CREATE INDEX CONCURRENTLY` is impossible and, on Postgres and SQLite, the
batch is all-or-nothing; Postgres DDL is transactional, so functions and
triggers are fine. **MySQL and MariaDB commit each DDL statement implicitly**,
so a failure (or a timeout) there leaves the statements before it applied and
the migration unrecorded: one schema change per migration, and `IF NOT EXISTS`
/ `IF EXISTS` where a re-run must tolerate a half-applied one.

The run is bounded by `MIGRATION_TIMEOUT` (a duration with a unit; default
10m; `0` for none), or `--timeout` on `up`, `down` and `fresh` for one run;
`Migrator.SetTimeout` in code. It guards against a hang on a lock, not a slow
ALTER — raise it for a deploy that rewrites a big table rather than splitting
the change to fit.

## Never migrate through a connection pooler

`migrate` resolves `--dsn`, then `DATABASE_URL_UNPOOLED`, then `DATABASE_URL`, then the
`DB_*` parts. Managed providers publish a pooled URL and point you at it; under
transaction pooling the statements pgx prepares on one backend are run on
another, and fail intermittently as `prepared statement "…" does not exist`.

## Verify reversibility

Up, down, and up again on a throwaway database. That catches a down migration
that leaves a table behind and an up that only works on an empty schema.
