# Go Migration

A simple to use database schema migration tool for go applications.

## Register your driver

This module does not import a `database/sql` driver, so your application does:

```go
import _ "github.com/jackc/pgx/v5/stdlib" // postgres
import _ "github.com/glebarez/go-sqlite"   // sqlite
import _ "github.com/go-sql-driver/mysql"  // mysql
```

`lemmego new` writes the one your project chose. If you are adding a database
to an existing project, add it yourself — a missing driver fails when the
connection opens, with `database/sql`'s own message naming the forgotten
import. That is at boot, on every environment, so it is not a mistake you can
ship.

It used to import all three, so every project linked the two it had never
configured; the pure-Go sqlite driver alone is twenty-nine packages of
translated libc.

## Installation

Open your favorite terminal app and cd into your go module enabled project root:

`cd projectroot`

[Replace "packagename" with your package's name]

To install the migration package, run:

`go get -u lemmego.org/migration`

## Usage

This package resolves the DSN (Data Source Name) from the following env variables:

```env
DB_DRIVER=mysql
DB_HOST=localhost
DB_PORT=3306
DB_DATABASE=test
DB_USERNAME=root
DB_PASSWORD=
DB_PARAMS=charset=utf8mb4&collation=utf8mb4_unicode_ci
MIGRATIONS_DIR="./cmd/migrations" # Optional
```

The supported `DB_DRIVER` values are `sqlite`, `mysql` and `postgres`
(and the aliases `libsql`, `sqlite3`, `mariadb`, `pgsql`, `postgresql`).

Inside a migration run, `Create`, `Alter` and `Drop` render for the database
the migrator is migrating — `GetMigrator().Dialect()`, or `RunningDialect()` —
and only outside a run for `DB_DRIVER`. A migration that needs the dialect for
a decision of its own reads it the same way rather than from the environment:
a test harness migrating a scratch database per test with
`migration.Migrate(db, dialect)` may be in a process whose `DB_DRIVER` names
another database.

```go
// projectroot/main.go
// Or,
// projectroot/cmd/myapp/main.go

package main

import (
  "github.com/joho/godotenv"
  "lemmego.org/migration/cmd"
  _ "projectroot/cmd/migrations"
)

func main() {
  if err := godotenv.Load(); err != nil {
    panic(err)
  }
  cmd.Execute()
}
```

Next, to create a sample migration, run:

`go run . create create_users_table` (If the main.go is located in projectroot/main.go)

Or,

`go run ./cmd/myapp create create_users_table` (If the main.go is located in projectroot/cmd/myapp/main.go)

**Note:** For all the examples (_migrate up, migrate down, migrate status_) below, we will assume that the `main.go` is located in `projectroot/main.go` and the `go run . <subcommand>` command will be used. Replace this with `go run ./cmd/myapp <subcommand>` if your main.go is in `projectroot/cmd/myapp/main.go`

If you didn't provide a `MIGRATIONS_DIR` env variable, A migration file will be created inside the `projectroot/cmd/migrations/` directory. If the directory is not present in your project root, the `migrate create ...` command will create one for you. Open the migration file and fill in its up and down steps — see [Writing a migration](#writing-a-migration).

Migration sets can be separated with `--path`. Paths are relative names for sets of migrations; they do not load Go source files at runtime. The migration packages must be imported by the application so their package-level `migration.Add` calls register the compiled migrations. For example, migrations generated under `MIGRATIONS_DIR/tenant` need an import such as `_ "projectroot/cmd/migrations/tenant"` in the executable. Generated scoped migrations use `AddIn` automatically:

```sh
go run . create --path tenant create_orders_table
go run . up --path tenant
go run . down --path tenant --step 1
go run . status --path tenant
go run . fresh --path tenant
```

Repeat `--path` on lifecycle commands to select more than one set; `create` accepts one output path. Omitting `--path` keeps the existing behavior and selects all registered migrations. `fresh --path tenant` reverts and reruns only migrations registered in `tenant`.

### Writing a migration

A migration registers itself with `migration.Add`: its name — the version the
migrator records, an underscore and a description, written once — a step to
apply it and a step to undo it.

```go
// 20220729200658_create_users_table.go

package migrations

import "lemmego.org/migration"

var _ = migration.Add("20220729200658_create_users_table",
	migration.Create("users", func(t *migration.Table) {
		t.ID()
		t.ForeignID("org_id").Constrained().CascadeOnDelete() // references orgs(id)
		t.String("first_name", 255)
		t.String("last_name", 255)
		t.String("email", 255).Unique()
		t.String("password", 255)
		t.Text("bio").Nullable()
		t.Timestamps()
		t.SoftDeletes()
	}),
	migration.Drop("users"),
)
```

A step is anything with `Apply(tx *sql.Tx) error`:

| Step | Does |
|---|---|
| `migration.Create`, `Alter`, `Drop` | the schema, rendered when the step runs, for the database being migrated |
| `migration.SQL(stmt, …)` | each statement in turn, one per argument |
| `migration.SQLFor(fn)` | the statements `fn` returns for the running dialect (`fn` may take any string type, so `auth.RememberTokensTable` fits) |
| `migration.Steps(step, …)` | several steps, in order |
| `migration.Func(func(tx *sql.Tx) error)` | anything else |

```go
var _ = migration.Add("20220729200659_create_teams_table",
	migration.SQL(`CREATE TABLE teams (name varchar(255))`),
	migration.SQL(`DROP TABLE teams`),
)
```

A `nil` down cannot be reverted, and says so. Registering renders nothing and
touches no database: the table callback runs when a run applies the step. A
malformed name, or two migrations for one version, panics at start-up naming
both. `migration.AddIn(path, …)` registers in a migration set.

Migrations written for v0.7 and earlier register with
`migration.GetMigrator().AddMigration(&migration.Migration{Version: …, Up: …, Down: …})`,
which still works. Rewriting one with `Add` under a name whose prefix is the
same version keeps it applied wherever it has run.

Once you've made sure that the expected environment variables are present in your `.env` file, you can run `go run . migrate up`

You should see something like the following:

```
Connecting to database...
Database connected!
Running migration 20220729200658_create_users_table
Finished running migration 20220729200658_create_users_table
```

Open your database client application (e.g. SequelPro, TablePlus) and open the database. You should see two new tables: schema_migrations and users.

You can revert the migration by running `go run . migrate down`. You should see something like this:

```
Connecting to database...
Database connected!
Reverting migration 20220729200658_create_users_table
Finished reverting migration 20220729200658_create_users_table
```

Both the `migrate up` and the `migrate down` commands take a `--step` integer flag to indicate how many step should the migration run forward or backward:

E.g.:

`go run . migrate down --step=1`

There is also a `migrate status` command to see which migrations are currently pending and/or completed.

For local development, `migrate fresh` reverses every registered migration
currently applied, then runs the full current migration set from the beginning:

```sh
go run . migrate fresh
```

This is destructive: data created by migrations is removed when their `Down`
functions run. Do not use it against a database whose data you need to keep.

### Indexes, keys and constraints

Everything in this section renders per dialect, which is the reason to say it
here rather than in raw SQL: the same declaration becomes a separate
`CREATE INDEX` on Postgres and SQLite and an inline `INDEX` clause on MySQL,
and the same integer becomes `BIGSERIAL` or `BIGINT UNSIGNED` or `BIGINT`. A
hand-written statement is correct for exactly one vendor.

```go
migration.Create("endorsements", func(t *migration.Table) {
    t.UnsignedBigInt("endorser_id")
    t.UnsignedBigInt("user_id")
    t.UnsignedBigInt("skill_id")
    t.String("note", 140).Default("")
    t.TimestampTz("created_at", 0).Default(migration.Expr("CURRENT_TIMESTAMP"))

    // A range, a format, a relation between columns. CHECK is standard SQL:
    // Postgres, MySQL 8.0.16+ and SQLite all enforce one. (Enum is
    // constrained too: a native ENUM on MySQL, a CHECK elsewhere.)
    t.Check("endorsements_not_self", "endorser_id <> user_id")

    // A document column. Postgres gets JSONB, MySQL gets JSON, SQLite gets
    // TEXT — which is not a fallback but the way SQLite stores JSON, since
    // its JSON1 functions operate on TEXT.
    t.Json("payload").Nullable()

    // A composite foreign key: one constraint over the pair, which two
    // single-column keys do not express. Neither of them would refuse a row
    // naming a user and a skill that are never paired.
    //
    // Name is opt-in. Without it the key is anonymous and the server derives
    // one, which is what every key this package emitted before v0.5.0 did —
    // so naming by default would rename all of them. Use it to restate a
    // constraint that already exists under a name of its own.
    t.Foreign("user_id", "skill_id").
        Name("endorsements_claimed_skill").
        References("user_id", "skill_id").
        On("user_skills").
        OnDelete("CASCADE")

    // An index, with the name it already has in somebody's database. The
    // derived name is right for a new table and wrong for an existing one.
    t.Index("user_id", "created_at").Name("endorsements_recent_idx")

    // Newest first. Postgres, MySQL 8.0 and SQLite 3.8.3 all honour a
    // descending key. Desc names a column already in the index — writing the
    // direction into the column list works only because the builder joins
    // its arguments verbatim, and breaks the day it quotes an identifier.
    t.Index("user_id", "created_at").
        Desc("created_at").
        Name("endorsements_feed_idx")

    // A unique *index*, which is not a unique constraint. On Postgres they
    // are different catalog objects, so a schema being matched rather than
    // merely created has to produce the right one; MySQL implements the
    // constraint with an index, which is what makes the distinction easy to
    // lose. Use UniqueKey when the uniqueness is part of what the table is,
    // and this when it is a lookup index that happens to be unique.
    t.Index("skill_id", "user_id").Unique().Name("endorsements_pair_key")

    // The constraint form.
    t.UniqueKey("user_id", "note").Name("endorsements_one_note")

    // A partial index, covering only the rows that match. Postgres and
    // SQLite have them; MySQL has none, and Validate refuses one there
    // rather than dropping the predicate — an index silently covering every
    // row gives correct results and a plan nobody can account for.
    t.Index("user_id").
        Where("note <> ''").
        Name("endorsements_annotated_idx")
})
```

`Validate` refuses two declarations that cannot mean what they say on any
dialect, rather than letting the driver report them from further away: a
`Desc` naming a column the index does not carry, and a composite foreign key
referencing a different number of columns than it carries. `Build` calls
`Validate` and panics; call `Validate` yourself to check without panicking.

### Altering a table

```go
migration.Alter("posts", func(t *migration.Table) {
    t.Int("view_count").Default(0)              // ADD COLUMN
    t.String("slug", 160).Nullable().Change()   // change type, nullability, default
    t.DropColumn("legacy_body")
    t.RenameColumn("body", "body_source")

    t.DropIndex("posts_author_idx")
    t.DropUniqueKey("posts_slug_unique")
    t.DropForeignKey("posts_author_fk")
    t.DropCheck("posts_kind_valid").IfExists()  // for a down migration
    t.DropPrimaryKey()
})
```

Each of these is spelled differently by the three dialects, which is most of
the reason to declare rather than write them:

| | Postgres | MySQL | SQLite |
|---|---|---|---|
| drop a primary key | `DROP CONSTRAINT <table>_pkey` | `DROP PRIMARY KEY` | refused |
| drop a unique key | `DROP CONSTRAINT <name>` | `DROP INDEX <name>` | refused |
| drop a foreign key | `DROP CONSTRAINT <name>` | `DROP FOREIGN KEY <name>` | refused |
| drop an index | `DROP INDEX <name>`, its own statement | `ALTER TABLE … DROP INDEX <name>` | `DROP INDEX <name>` |
| change a column | `ALTER COLUMN … TYPE …`, plus `SET`/`DROP NOT NULL` | `MODIFY COLUMN …` | refused |
| several actions | one statement, comma-separated | one statement, comma-separated | **one statement each** |

`IfExists` is for a down migration, which should not fail because the thing it
removes is already gone. MySQL has no `IF EXISTS` on any of these — not on an
`ALTER TABLE` drop action and not on `DROP INDEX` — so `Validate` refuses it
there rather than quietly dropping the tolerance.

`AlterFor(dialect, table, fn)` builds one for a named dialect, the way
`CreateFor` does, which is how the table above is tested.

#### What still needs raw SQL

`migration.SQL` and `migration.Func` are the sanctioned escape hatch. These have no portable form and are not pretending to:

- **Expression and operator-class indexes**, `tsvector`, `GIN`/`GiST` —
  Postgres only.
- **Functions and triggers.** `plpgsql` is Postgres, MySQL's trigger syntax
  differs, and SQLite has no stored functions at all.
- **Generated columns**, whose expression is dialect-specific.
- **`COMMENT ON`**. Postgres and MySQL have it in different shapes; SQLite
  has none.
- **Altering a column or a constraint on SQLite**, which means rebuilding the
  table. Refused rather than rendered, because what SQLite's `ALTER TABLE`
  accepts is `RENAME TO`, `RENAME COLUMN`, `ADD COLUMN` and `DROP COLUMN`,
  and nothing else.

#### A note on auto-increment keys

`BigIncrements` and `Increments` emit the dialect's own auto-increment type
and no extra constraint, so one declaration gives you a column a hand-written
table can match on every dialect.

`Column.Unsigned()` on Postgres emits nothing, and never has:
`NewDataType` appends suffixes before the column is marked. MySQL honours it,
because its `UNSIGNED` is read when the type is rendered.

`ID()` is `BigIncrements("id").Primary()`, and `ForeignID` declares the column
that references one — `BIGINT UNSIGNED` on MySQL and MariaDB, `BIGINT` on
Postgres, `INTEGER` on SQLite — without the sequence `BigIncrements` has. It
used to declare `BigIncrements`' own type, a `BIGSERIAL` on Postgres, so the
column drew its own numbers when a row left it out. `ForeignID` without
`Constrained` or `On` is only a column.

#### Derived names

An index without `Name` is `<table>_<columns>_index`, a unique key
`<table>_<columns>_unique` — with the table, because index names are
schema-wide on Postgres and SQLite. One longer than 63 bytes, which Postgres
truncates silently and MySQL refuses past 64, is cut to 54 bytes and given
eight hex digits of its SHA-256. Names that fit, and names set with `Name`,
are used as they are.

### One run, one transaction, and its timeout

`up`, `down` and `fresh` apply their batch in one transaction, from `BEGIN` to
`COMMIT`, and bound it with a timeout: `MIGRATION_TIMEOUT` (a duration with a
unit — `90s`, `15m`, `1h`; a bare number is refused), `--timeout` for one run,
`0` for no limit, and ten minutes when neither is set:

```sh
MIGRATION_TIMEOUT=30m go run . up
go run . up --timeout 0
```

A run that exceeds it is rolled back and fails naming the timeout. The bound is
there for a run that hangs — waiting on a lock another session holds — not as a
budget: an `ALTER` that rewrites a large table takes minutes, so the default is
generous. `Migrator.SetTimeout` sets it in code.

**On MySQL and MariaDB a failed batch can leave part of itself applied.** Those
servers commit each DDL statement implicitly — `CREATE TABLE`, `ALTER TABLE`,
`DROP`, `CREATE INDEX` — so the transaction cannot take them back: when a
migration fails (or the run times out) halfway, the statements before the
failure stay applied while `schema_migrations` does not record the migration.
Postgres and SQLite roll DDL back with everything else. On MySQL and MariaDB,
keep one schema change per migration where you can, and make a migration that
may be re-run after a failure tolerate what it already did (`IF NOT EXISTS`,
`IF EXISTS`).

### Adding "migrate" command to an existing command:
If your project already has a command, say `rootCmd`, you could add the `MigrateCmd` to that command to take full control of the package:

```go
package mypackage

import "github.com/spf13/cobra"
import "lemmego.org/migration/cmd"

var rootCmd = &cobra.Command{}

func init() {
    rootCmd.AddCommand(cmd.MigrateCmd)
	rootCmd.Execute()
}
```

### Renaming package for self-contained binary:
By default, the migration files will be created within the `./cmd/migrations` directory. You can override the directory with the `MIGRATIONS_DIR` env variable. The package name of the migration files will follow the Go's convention of adopting the package name according to the directory the files are in, meaning if they are generated in a "migrations" directory, the package name will be "migrations". If you would like the package name to be `"main"` so that you can deploy it as a self-contained binary, follow these two steps:

1. Rename the package name of each migration files to `package main`
2. Add the following `main.go` file to the same directory where migrations are generated:

```go
// Assuming your generated files are in the projectroot/cmd/migrations dir:
// projectroot/cmd/migrations/main.go

package main

import (
	"github.com/joho/godotenv"
	"lemmego.org/migration/cmd"
)

func main() {
	if err := godotenv.Load(); err != nil {
		panic(err)
	}
	cmd.Execute()
}
```

Now the package `./cmd/migrations` is ready to be built and deployed as an independent binary.

Build:

`go build ./cmd/migrations`

Run:

`./migrations migrate create/up/down/status`



## Documentation

The package documentation can be found at: https://pkg.go.dev/lemmego.org/migration

## Contributing

Pull requests are welcome. For major changes, please open an issue first to discuss what you would like to change.

Please make sure to update tests as appropriate.

## License

[MIT](https://choosealicense.com/licenses/mit/)
