# ormconnector

Wires the [Lemmego ORM](https://lemmego.org/orm) into the application lifecycle.

## Usage

Register it like any other provider, in `bootstrap/providers.go`:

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

Then reach the connection from a handler or service:

```go
db := a.Services().MustGet[*orm.DB]()          // or ormconnector.Get(a)
users, err := db.Model[User]().Where(orm.Eq("active", true)).All(ctx)
```

It reads the same `db.Config` — `DB_CONNECTION`, `DB_DRIVER`, `DB_URL`,
`DB_HOST` and the rest, resolved once in the configure phase — that
`gormconnector` and `bunconnector` read, so swapping connectors needs no
configuration changes. The pool settings (`DB_MAX_OPEN_CONNS`,
`DB_MAX_IDLE_CONNS`, `DB_CONN_MAX_LIFETIME`, `DB_CONN_MAX_IDLE_TIME`) are
applied to the connection it opens.

### Running alongside GPA

Set `UseGPA` to also register a [`gpaorm`](https://lemmego.org/gpa/adapters/orm) provider, so existing code
written against `gpa.Repository[T]` keeps working while it migrates:

```go
&ormconnector.Provider{UseGPA: true}
```

### Options

| Field | Meaning |
|---|---|
| `UseGPA` | also register a `gpaorm` provider as the GPA default |
| `Connection` | pick a named connection from `db.Config.Connections` instead of the default (`DB_CONNECTION`) |
| `Configure` | `func(cfg *db.Config, c *app.ConfigContext)`: change the resolved database configuration in code, after `DB_*` is read |
| `Driver` | the registered `database/sql` driver name to open, such as an observed wrapper; the dialect still comes from the configured driver |
| `Observe` | open the connection through `observe.Wrap`, so lemmego/observe records every statement on it — no driver of your own to register |
| `Options` | passed to `orm.Open` |

The connector provides `db.Connection` and `*orm.DB` (`Provides()`), so the
session store, the queue, observe, search and any provider declaring
`Needs()` for them start after it wherever it is listed.

## Driver and DSN parity with migrations

The DSN is built by the **migration module's** `DataSource`, and the driver
names are the migration module's constants (`sqlite`, `mysql`, `postgres`). That
is deliberate: the ORM and `lemmego migrate` must resolve the same database from
the same settings, and the ORM dialect is derived from the same driver name, so
placeholders and quoting cannot drift apart.

`DialectFor` is asserted in tests to return a dialect whose `Name()` equals the
driver it was given.

The supported set is therefore the same as the migration module's — SQLite,
MySQL and PostgreSQL. SQL Server is absent from both. Aliases (`sqlite3`,
`postgresql`, `pgsql`, `mariadb`) are normalised.

`*sql.DB` from `SQLDB()` can be handed straight to `migration.Init`, since
both open the same database under the same driver name.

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

## The `orm:fields` command

The provider contributes the descriptor generator as a CLI command:

```bash
go run ./cmd/app orm:fields ./internal/models
go run ./cmd/app orm:fields --type User,Post ./internal/models
```

It lives here rather than in the CLI module because generation must use the
ORM's own naming rules, and `/cli` does not depend on the ORM. The framework's
`CommandProvider` hook is exactly the seam for that.

## MySQL connection parameters

The connector supplies `parseTime=true` and `loc=UTC` unless you set them
yourself. Without `parseTime` the driver returns `DATETIME` columns as `[]byte`
and every model with a `time.Time` field fails to scan with *"unsupported Scan,
storing driver.Value type []uint8 into type \*time.Time"* — a confusing error a
long way from its cause. `loc=UTC` matches the UTC the ORM stamps automatic
timestamps in. An explicitly configured value is always respected.

## Verification

```bash
cd ormconnector
go build ./... && go vet ./... && go test ./... && go test -race ./...
```

The test suite includes an end-to-end check that opens a database through the
connector, builds the schema with the migration module, writes through the ORM,
and reads the same rows back through the GPA adapter.

### Integration tests against real servers

SQLite cannot exercise `$N` placeholders, `RETURNING`, or the driver error text
the dialects parse. Those paths are covered by integration tests that run only
when a DSN is configured, against an isolated database:

```bash
createdb lemmego_orm_test
mysql -u root -e "CREATE DATABASE lemmego_orm_test"

export ORM_POSTGRES_DSN="postgres://$USER@127.0.0.1:5432/lemmego_orm_test?sslmode=disable"
export ORM_MYSQL_DSN="root@tcp(127.0.0.1:3306)/lemmego_orm_test"

go test -run TestIntegration ./...
```

They are skipped when the variables are unset, so the default suite stays
hermetic. The same assertions run against every configured backend, so a
dialect that diverges shows up as a failure rather than a surprise in
production.
