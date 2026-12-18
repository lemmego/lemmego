---
title: GORM Connector
type: docs
prev: docs/database/providers/redis
next: docs/database/bunconnector
weight: 72
sidebar:
  open: true
---

Choosing GORM as your SQL layer leaves you one job: opening the connection at
startup, with the settings from your config files, and making it available to
the rest of your application. The `gormconnector` package is the
[provider](/docs/core-concepts/provider-plugin-system) that does exactly that,
so you add a line to `bootstrap/providers.go` rather than writing connection
code yourself.

It connects using GORM and optionally registers a GPA provider. It's used in the generated project's bootstrap.

## Usage in bootstrap/providers.go

```go
func LoadProviders() []app.Provider {
    return []app.Provider{
        &gormconnector.Provider{
            UseGPA: true,
        },
    }
}
```

## Configuration

The connector reads the application's database configuration, `db.Config`,
from `DB_*` once, before anything starts:

```env
DB_CONNECTION=sqlite
DB_DRIVER=sqlite
DB_DATABASE=storage/database.sqlite
```

`DB_CONNECTION` names the connection and `DB_DRIVER` its driver; with neither
set, both are `sqlite`. `DB_URL` gives a whole DSN instead of the fields,
`DB_PARAMS` adds driver parameters (`sslmode=require&connect_timeout=5`), and
`DB_SSLMODE` sets Postgres's `sslmode`. A value that cannot be read stops the
boot with every other configuration problem.

To change something in code, give the connector a `Configure` hook. It runs
after the environment is read; the result is published as `*db.Config`, which
the queue, `apptest` and every other connector read too:

```go
&gormconnector.Provider{
    Configure: func(cfg *db.Config, c *app.ConfigContext) {
        conn := cfg.Connections[cfg.Default]
        conn.MaxOpenConns = 50
        cfg.Connections[cfg.Default] = conn
    },
}
```

`Connection` opens a connection other than the default, such as a second one
added in the hook with `db.ConnectionFromEnv(c.Env(), "ANALYTICS_DB")`, which
reads `ANALYTICS_DB_DRIVER`, `ANALYTICS_DB_HOST` and the rest.

## Connection Pooling

The pool settings are applied to the connection the connector opens:

```env
DB_MAX_OPEN_CONNS=25
DB_MAX_IDLE_CONNS=10
DB_CONN_MAX_LIFETIME=5m
DB_CONN_MAX_IDLE_TIME=1m
```

Zero, or unset, leaves `database/sql`'s own default — except on Postgres,
where an unset pool is 100 open and 10 idle connections, recycled every two
hours. In code, they are `MaxOpenConns`, `MaxIdleConns`, `ConnMaxLifetime` and
`ConnMaxIdleTime` on the `db.ConnectionConfig`.

## GORM options

`WithGORMConfig` passes a `*gorm.Config` to GORM:

```go
(&gormconnector.Provider{}).WithGORMConfig(&gorm.Config{
    SkipDefaultTransaction: true,
    PrepareStmt:            true,
})
```

## Without GPA

```go
&gormconnector.Provider{
    UseGPA: false, // default
}
```

When GPA is disabled, `gormconnector` registers the raw `*gorm.DB` as a service:

```go
db := a.Services().MustGet[*gorm.DB]()
```

## Supported Drivers

- PostgreSQL / Postgres
- MySQL
- SQLite / SQLite3 (pure-Go via `github.com/glebarez/go-sqlite`)
- SQL Server / MSSQL

## DSN Building

The connector builds database-specific DSNs:

- **PostgreSQL**: `host=... port=... user=... password=... dbname=...`
- **MySQL**: `user:password@tcp(host:port)/dbname?charset=utf8mb4`
- **SQLite**: `file:storage/database.sqlite`
- **SQL Server**: `sqlserver://user:password@host:port?database=dbname`

## Repository Pattern

When GPA is enabled, the generated project includes a `repos/` package that wraps repository creation:

```go
// internal/repos/repo.go
func SQLRepo[T any](instanceName ...string) gpa.MigratableRepository[T] {
    return gpagorm.GetRepository[T](instanceName...)
}

// internal/repos/user_repo.go
type UserRepository struct {
    gpa.MigratableRepository[models.User]
}

func User(instanceName ...string) *UserRepository {
    repo := SQLRepo[models.User](instanceName...)
    return &UserRepository{repo}
}
```

Usage in handlers:

```go
user := repos.User().MustFindByID(c.RequestContext(), 1)
users, _ := repos.User().FindAll(c.RequestContext())
repos.User().Create(c.RequestContext(), &models.User{Name: "Jane"})
```

## Next steps

- [The connection seam](/docs/database/connection-seam/) — what the connector
  hands the rest of the framework.
- [Running migrations](/docs/migrations/running-migrations) — pointing the
  migrator at the same database.
- [GORM provider](/docs/database/providers/gorm) — the repositories this
  connection backs.
