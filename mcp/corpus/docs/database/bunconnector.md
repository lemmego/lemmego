---
title: Bun Connector
type: docs
prev: docs/database/gormconnector
next: docs/database/libsql
weight: 73
sidebar:
  open: true
---

If you chose Bun as your SQL layer, this is the
[provider](/docs/core-concepts/provider-plugin-system) that opens the
connection at startup from your config files and makes it available to the
rest of your application — so you add one line to `bootstrap/providers.go`
instead of writing connection code.

It connects using [uptrace/bun](https://github.com/uptrace/bun) and optionally registers a GPA provider.

## Usage

```go
func LoadProviders() []app.Provider {
    return []app.Provider{
        &bunconnector.Provider{
            UseGPA: true,
        },
    }
}
```

## Configuration

The connector reads the application's database configuration, `db.Config`,
from `DB_*` once, before anything starts:

```env
DB_CONNECTION=pgsql
DB_DRIVER=postgres
DB_HOST=127.0.0.1
DB_PORT=5432
DB_DATABASE=lemmego
DB_USERNAME=root
DB_PASSWORD=secret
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
&bunconnector.Provider{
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

## Without GPA

```go
&bunconnector.Provider{
    UseGPA: false,
}
```

When GPA is disabled, the raw `*bun.DB` is registered as a service:

```go
db := a.Services().MustGet[*bun.DB]()
```

## Supported Drivers

- PostgreSQL (`pgdialect`)
- MySQL (`mysqldialect`)
- SQLite (`sqlitedialect`)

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

## Differences from GORM Connector

| Feature | GORM Connector | Bun Connector |
|---------|---------------|---------------|
| Auto-Migration | Yes | No |
| Supported Drivers | PostgreSQL, MySQL, SQLite, SQL Server | PostgreSQL, MySQL, SQLite |
| Dialects | GORM | Bun native |
| GPA Integration | Yes (gpagorm) | Yes (gpabun) |

## Next steps

- [The connection seam](/docs/database/connection-seam/) — what the connector
  hands the rest of the framework.
- [Bun provider](/docs/database/providers/bun) — the repositories this
  connection backs.
