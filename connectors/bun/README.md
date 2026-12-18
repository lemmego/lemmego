### Lemmego Bun Connector

The bunconnector plugin for the Lemmego framework. Provides database connectivity using [uptrace/bun](https://github.com/uptrace/bun) with optional GPA integration.

#### Usage

```go
// With GPA
&bunconnector.Provider{UseGPA: true}

// Without GPA (raw *bun.DB)
&bunconnector.Provider{UseGPA: false}
```

The connection is read from `DB_*` (`db.Config`) in the configure phase, with
its pool settings applied. `Connection` picks a named connection, and
`Configure: func(cfg *db.Config, c *app.ConfigContext)` changes the
configuration in code.

#### CLI Commands

- `bun:model` — Generate a Bun model with `bun:` struct tags
- `bun:repo` — Generate a repository with GPA integration

#### Supported Drivers

- PostgreSQL (`postgres`, `postgresql`)
- MySQL (`mysql`)
- SQLite (`sqlite`, `sqlite3`)
