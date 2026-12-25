# Queue — Lemmego Tasker Plugin

**queue** is a standalone, self-contained module that wraps **tasker** as a lemmego-compatible provider. It implements `Provider`, `CommandProvider`, `RouteProvider`, `PublishableProvider`, and `ShutdownProvider` interfaces.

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

## Usage

### In `bootstrap/providers.go`

```go
import "lemmego.org/tasker/queue"

func LoadProviders() []app.Provider {
    return []app.Provider{
        &queue.Provider{},  // auto-configures from app config
    }
}
```

That's it. The provider reads `queue.Config` from `TASKER_*` once, in the
configure phase, and with the SQL driver and no `TASKER_DSN` it uses the
application's own database — the connection the connector opened, or a DSN
derived from the resolved `*db.Config` (`DB_*`). No hardcoded DSN needed.

### Changing it in code

A `Configure` hook runs after the environment is read, so it has the last
word:

```go
&queue.Provider{
    Configure: func(cfg *queue.Config, c *app.ConfigContext) {
        cfg.RoutePrefix = "/background-jobs" // default: "/tasker"
        cfg.Workers = map[string]int{"default": 3, "email": 2}
    },
}
```

## Testing

`queuetest.Fake(a)` (`lemmego.org/tasker/queue/queuetest`) swaps a recording
driver into an apptest App's manager (`tasker.Manager.SwapDriver`) until the
test ends, so dispatches are recorded rather than enqueued:

```go
q := queuetest.Fake(a)
a.Post("/posts").JSON(in).Send().AssertStatus(201)
q.AssertPushed[*jobs.NotifyFollowers](func(j *jobs.NotifyFollowers) bool { return j.PostID == 1 })
q.AssertPushedOn[*jobs.Reindex]("search")
q.AssertNotPushed[*jobs.SendDigest]()
if err := q.RunPushed(); err != nil { // run them now, as a worker would
    t.Fatal(err)
}
```

Each assertion decodes the payload into the type named, so a job that does
not survive JSON fails the test. `q.Pushed()` gives each row with when it is
due by the App's clock.

## Configuration Priority

```
1. apptest.Override / app.WithOverride (highest)
2. The provider's Configure hook
3. TASKER_* environment variables
4. Defaults (lowest)
```

A value that cannot be read stops the boot with every other configuration
problem; an empty value is the same as an unset one.

### `.env`

```env
TASKER_ROUTE_PREFIX=/jobs
TASKER_DRIVER=sql
TASKER_DSN=
TASKER_SQL_DRIVER=
TASKER_TABLE_PREFIX=myapp_
TASKER_MAX_OPEN_CONNS=25
TASKER_MAX_IDLE_CONNS=10
TASKER_CONN_MAX_LIFETIME_SEC=0
TASKER_QUEUE=default
TASKER_MAX_ATTEMPTS=3
TASKER_WORKERS=3                 # or default=3,email=2
TASKER_HEARTBEAT_SEC=5           # a whole number in the unit, or a duration
TASKER_REQUEUE_INTERVAL_SEC=30
TASKER_REQUEUE_SEC=60            # how long a running job's lease lasts without a heartbeat
TASKER_PRUNE_INTERVAL_HOURS=24
TASKER_PRUNE_HOURS=168
TASKER_AUTOSCALE=false
```

The intervals are `time.Duration` fields on `queue.Config`:
`HeartbeatInterval`, `RequeueInterval`, `RequeueTimeout`, `PruneInterval` and
`PruneAfter`. `tasker:work` runs on them; its `--queue` and `--workers` flags
still choose the queues.

`TASKER_REQUEUE_SEC` is how long a running job's **lease** lasts without a
heartbeat. A worker renews the lease of the job it runs every third of it, and
every `TASKER_REQUEUE_INTERVAL_SEC` the jobs whose lease expired — their
worker died or stalled — are put back, or failed at their last attempt. A long
job on a live worker keeps its lease, so it is never run twice at once; the
setting is how long a crashed worker's job waits before it runs again, not a
limit on how long a job may run. See the tasker README for leases, fencing and
`ShouldLock`.

### When Driver is `"redis"`

Skips SQL config entirely — set `TASKER_REDIS_ADDR` (default the shared
`REDIS_*` connection), `TASKER_REDIS_PASSWORD`, `TASKER_REDIS_DB`,
`TASKER_REDIS_POOL_SIZE` and `TASKER_REDIS_PREFIX`, which are
`queue.Config.Redis`.

## What Gets Created

### Always (HTTP + Console)

- **Driver** — database connection (SQL or Redis)
- **Migration** — tables auto-created (`CREATE TABLE IF NOT EXISTS`)
- **Manager** — job dispatcher, registered in the container as `*tasker.Manager`
  and installed as the process-wide `tasker.Global()` (an application sharing
  its process, such as an apptest App, only fills an empty slot).
  `queue.Dispatch(ctx, job)` dispatches onto the manager of the application
  `ctx` belongs to

### HTTP only (skipped in console mode)

- **Supervisor** — registered for dashboard controls, but not automatically started
- **Web server** — dashboard UI + API at `RoutePrefix`

HTTP startup does not implicitly run workers because the application service container has no start lifecycle. Run `tasker:work` as a separately managed process. The provider stops any active queue resources and closes its database or Redis connection during application shutdown.

## Commands

Registered automatically via `CommandProvider`:

```bash
lemmego run tasker:work --queue=default --workers=3
```

## Routes

Mounted automatically via `RouteProvider`:

| Prefix | Description |
|---|---|
| `GET /tasker/` | Dashboard UI |
| `GET /tasker/api/*` | JSON API |
| `POST /tasker/api/*` | Actions (retry, cancel, pause, resume, prune) |

Customize with `TASKER_ROUTE_PREFIX=/jobs` (→ `GET /jobs/api/stats`), or
`cfg.RoutePrefix` in a `Configure` hook.

## Dependencies

- `lemmego.org/tasker` — core job system
- `lemmego.org` — lemmego framework interfaces
- `github.com/spf13/cobra` — CLI commands

No GPA dependency. The driver manages its own connection pool directly.

## License

MIT
