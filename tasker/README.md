# Tasker — Background Job System for Lemmego

**tasker** is a distributed, clusterable, multi-node background job management system for Go. It powers the **queue** plugin in the Lemmego framework.

## Features

- **State machine**: `pending → scheduled → available → running → completed / retryable / failed / cancelled`
- **Job hooks**: `BeforeHandle`, `AfterHandle`, `BeforeRetry`, `Failed` (failure callback)
- **Retry strategies**: Exponential, Fibonacci, Fixed backoff with configurable max attempts
- **Multi-node**: Leader election, node registry, heartbeats, distributed locking
- **Leases**: a running job's worker renews its lease while the job runs, so only the jobs of a worker that died or stalled are put back — a long job is never run twice at once — and a run that lost its job cannot record an outcome over the run that has it now
- **`ShouldLock`**: jobs with the same lock key never run at the same time; one that finds its key held waits its turn without spending an attempt
- **SQL driver**: PostgreSQL, MySQL, SQLite support with dialect-aware queries
- **Redis driver**: Node management, leader election, distributed locking
- **Atomic claiming**: `SELECT ... FOR UPDATE SKIP LOCKED` (Postgres/MySQL), transactional (SQLite)
- **Multiple queues**: Independent worker pools per queue with priority ordering
- **Auto-scaling**: Horizon-style dynamic worker scaling based on queue backlog
- **Web dashboard**: Real-time stats, job management, queue controls, worker monitoring
- **SSE events**: Live stat updates via Server-Sent Events
- **CLI commands**: Work, dispatch, job management

## Architecture

```
┌──────────────┐  ┌──────────────┐  ┌──────────────┐
│   Node A     │  │   Node B     │  │   Node C     │
│  (Server)    │  │  (Worker)    │  │  (Worker)    │
│  Supervisor  │  │  Supervisor  │  │  Supervisor  │
│  └─Pool (3)  │  │  └─Pool (5)  │  │  └─Pool (10) │
│  └─Web UI    │  │              │  │              │
└──────┬───────┘  └──────┬───────┘  └──────┬───────┘
       │                 │                 │
       └─────────────┬───┴─────────────┬───┘
                     │                 │
             ┌───────▼─────────┐ ┌─────▼─────────┐
             │  PostgreSQL/SQL │ │   Redis        │
             │  (jobs table)   │ │ (pub/sub,      │
             │  SELECT FOR     │ │  locks,        │
             │  UPDATE SKIP    │ │  heartbeat)    │
             │  LOCKED         │ │                │
             └─────────────────┘ └───────────────┘
```

## Quick Start

```go
package main

import (
    "context"
    "fmt"
    "lemmego.org/tasker"
    "lemmego.org/tasker/driver/sqldriver"
)

type SendEmail struct {
    Email string `json:"email"`
    UserID int   `json:"user_id"`
}

func (j *SendEmail) Handle(ctx context.Context) error {
    fmt.Printf("Sending email to %s\n", j.Email)
    return nil
}

func main() {
    driver, _ := sqldriver.NewDriver(sqldriver.Config{
        DSN:        "postgres://localhost:5432/mydb?sslmode=disable",
        DriverName: "postgres",
    })

    mgr := tasker.NewConfiguredManager(tasker.Config{
        Driver:             driver,
        DefaultQueue:       "default",
        DefaultMaxAttempts: 3,
    })
    tasker.SetGlobal(mgr)

    // A worker reads a job back by its kind — here "main.SendEmail", the
    // import path and type name. A type that is not registered cannot be
    // dispatched. tasker.Kind, a JobKind() method, tasker.WithFactory and
    // tasker.RegisterJob(name, factory) cover the other cases.
    tasker.Register[*SendEmail]()

    mgr.Dispatch(context.Background(), &SendEmail{
        Email:  "user@test.com",
        UserID: 1,
    })
}
```

## Package Structure

```
tasker/
├── tasker.go           # Manager — public API entry point
├── types.go            # Core types: JobRow, State, JobFilter, QueueStats, etc.
├── job.go              # Job interface + optional interfaces
├── driver.go           # Driver interface — implemented by sqldriver/redisdriver
├── state_machine.go    # State transitions + backoff computation
├── pool.go             # Pool + Worker — job claiming and execution
├── registry.go         # Job registry (Register[J], kinds, v0.7 aliases) + global middlewares
├── middleware.go       # Built-in middleware (logging, recovery)
├── provider.go         # Config struct + NewConfiguredManager
├── errors.go           # Sentinel errors
│
├── driver/sqldriver/   # SQL driver (Postgres, MySQL, SQLite)
│   ├── driver.go       #    Full implementation — enqueue, claim, complete, stats, etc.
│   ├── dialect.go      #    Dialect abstraction for Postgres/MySQL/SQLite
│   └── migrations/     #    SQL migration files
│
├── driver/redisdriver/ # Redis driver (node mgmt, leader election, locks)
│   └── driver.go
│
├── supervisor/         # Process lifecycle + auto-scaling
│   └── supervisor.go
│
├── coordinator/        # Multi-node coordination
│   └── coordinator.go
│
├── scheduler/          # Recurring tasks: the fluent schedule and its runner
│   ├── schedule.go     #    Schedule and Task, the builder
│   ├── scheduler.go    #    the runner: clock, locks, hooks, events
│   └── scheduletest/   #    RunDue and AssertScheduled for tests
│
├── batch/              # Batch operations
│   └── batch.go
│
├── web/                # Web UI dashboard
│   ├── web.go          #    HTTP handlers + API routes
│   └── dashboard.go    #    Dashboard HTML template
│
└── cmd/                # CLI commands
    ├── work.go         #    tasker:work
    ├── queue.go        #    tasker:queue
    └── job.go          #    tasker:job
```

## Job Interface

```go
// Required — every job must implement Handle
type Job interface {
    Handle(ctx context.Context) error
}

// Optional interfaces:
type ShouldQueue interface { Queue() QueueName }
type ShouldDelay interface { Delay() time.Duration }
type ShouldRetry interface { MaxAttempts() int }
type ShouldFail interface { Failed(ctx, payload, err) error }
type ShouldTag interface { Tags() []string }
type ShouldBatch interface { BatchID() string }
type ShouldLock interface { LockKey() string; LockTimeout() time.Duration }
type ShouldTimeout interface { Timeout() time.Duration }
type ShouldMiddleware interface { Middleware() []JobMiddleware }

// Lifecycle hooks:
type BeforeHandleHook interface { BeforeHandle(ctx) error }
type AfterHandleHook interface { AfterHandle(ctx) error }
type BeforeRetryHook interface { BeforeRetry(ctx, attempt, err) error }
```

## Long jobs, dead workers and leases

A claimed job is its worker's for a **lease** — `ManagerConfig.LeaseTimeout`,
which a supervisor sets to its `RequeueTimeout` (`TASKER_REQUEUE_SEC` in a
Lemmego application, 60s by default). While the job runs, its worker renews
the lease every third of that. Every `RequeueInterval` the supervisor puts
back the running jobs whose lease went the whole timeout without a renewal:
their worker died, was killed, or is stalled. A job that is merely long keeps
its lease and runs once, however long it takes.

| Driver | The lease is | Renewed by |
| --- | --- | --- |
| Redis | the job's score in `job:running` (and `attempted_at`) | `RenewLease`, a Lua script |
| SQL | `attempted_at` | `RenewLease`, an `UPDATE` |

A job reaped at its **last** attempt is failed, with a `lease expired` error,
rather than put back where no worker would ever claim it again. Its `Failed`
hook does not run, because no worker is running it.

**Fencing.** A lease is the claim it came from: the job, the node and the
attempt (`tasker.Lease`). Every claim increments the attempt, so once a job is
put back and claimed again — even by the same node — the first run's lease no
longer matches. A run that outlived its lease (a long GC pause, a network
partition) cannot renew, complete, fail, retry or release the job its
successor holds: those calls answer `ErrJobNotClaimed`. The run finds out at
its next heartbeat; its context is cancelled with `tasker.ErrLeaseLost`, and
whatever it returns is not recorded. A worker that cannot reach the store for
a whole lease timeout gives the job up on its own for the same reason.

A driver opts in by implementing `tasker.LeaseDriver`; both bundled drivers
do, and `lemmego.org/tasker/drivertest` is the conformance suite a third
driver can run. A driver that does not falls back to the old behaviour: no
renewals, unfenced acknowledgements.

Leases compare times written by different machines, so keep their clocks
synchronised. MySQL's `TIMESTAMP` holds whole seconds, so a lease there has to
be several seconds long; the 60s default is.

The SQL driver writes and compares every time in UTC, from the process's
clock — never the database's `NOW()` — so claims, leases and locks hold
whatever zone the application, its machine or the database session runs
in. Its columns are `TIMESTAMP` without a zone: before v0.8.4 a PostgreSQL
queue on a machine ahead of UTC stored local wall times beside the server's
UTC `NOW()` and claimed nothing until the difference had passed. A row
written by such a version is read in UTC as written, offset by the zone it
was written in, and runs that much early or late, once.

## Jobs that must not overlap: `ShouldLock`

```go
func (j *SyncAccount) LockKey() string            { return "sync-account:" + j.AccountID }
func (j *SyncAccount) LockTimeout() time.Duration { return 10 * time.Minute }
```

Two jobs with the same `LockKey` never run at the same time, on any worker.
The worker takes the key before the job's middleware, hooks and `Handle`, and
releases it when they return — panic included. A job that finds its key held
**does not run and is not dropped**: it goes back on the queue and is offered
again after `ManagerConfig.LockRetryDelay` (5s), without its attempt counting
and without an error recorded, so a job allowed one attempt waits rather than
fails.

`LockTimeout` is how long the lock outlives a worker that died holding it. It
is renewed with the lease while the job runs, so a job longer than its
`LockTimeout` keeps the lock. If another run takes the key anyway — the lock
expired under a stalled worker — the job's context is cancelled with
`tasker.ErrLockLost`. The lock's owner is the run's lease (`Lease.Owner`), so
two workers in one process never share it.

## Watching enqueues and scheduled runs

`AddGlobalMiddleware` wraps a job's **execution**. Two other things are
observable, and they are different questions:

```go
// Every enqueue, process-wide — Dispatch, DispatchBatch and Chain.
tasker.AddDispatchMiddleware(func(ctx context.Context, rows []*tasker.JobRow,
    next func(context.Context) error) error {
    for _, row := range rows {
        row.Metadata["request_id"] = requestIDFrom(ctx) // stamp before sending
    }
    return next(ctx)
})

// Every scheduled firing.
sched.Observe(func(ctx context.Context, run scheduler.Run) {
    slog.InfoContext(ctx, "scheduled", "id", run.ID, "err", run.Err)
})
```

A dispatch middleware is handed the rows **before** they are sent, and
writing to them is allowed: `Metadata` is how a job carries the id of the
request that queued it, which is what makes an enqueue here and an execution
in a worker process the same story. Returning without calling `next` refuses
the enqueue and the error reaches the caller of `Dispatch`, so a middleware
meant only to watch must call `next` and return its error unchanged. Index 0
is outermost, as with `JobMiddleware`.

The two halves meet through the row. `tasker.RowFromContext(ctx)` returns the
row being executed, installed by the worker **before** any middleware runs —
so the id a dispatch middleware wrote into `Metadata` is readable in the
process that runs the job. `JobMiddleware` is handed the decoded job and the
raw payload, neither of which carries `Metadata`, and the two halves happen in
different processes, so the row is the only thing that travels.

Without it, enqueue is invisible: execution middleware only sees a job run,
so a job that was queued and never picked up is indistinguishable from a job
nobody queued — which is the difference between "no worker is running" and
"the dispatch call is not being reached".

`scheduler.Run` is reported separately because a job row answers nothing a
schedule is asked: whether 4:20 fired, whether it fired twice, how long it
has been failing. And a run that **failed to enqueue** leaves no row at all,
so without the listener it did not happen as far as the queue is concerned.

Both contain a listener's panic. The scheduler's matters most: a panic on a
run's goroutine would take down the one process that runs every scheduled task
in the deployment. A run is also announced as the typed events
`scheduler.TaskFinished` and, when it failed, `scheduler.TaskFailed`, to the
listeners of the application on the scheduler's context. See
[scheduler/README.md](scheduler/README.md).

## Job States

```
pending ──► available ──► running ──► completed
                 ▲            │
                 │            ├──► retryable ──► available (backoff)
                 │            │
                 │            └──► failed (max attempts)
                 │
                 └── cancelled
```

## Driver Configuration

### SQL (Postgres / MySQL / SQLite)

```go
sqldriver.Config{
    DSN:          "postgres://localhost:5432/mydb?sslmode=disable",
    DriverName:   "postgres",
    TablePrefix:  "tasker_",
    MaxOpenConns: 25,
    MaxIdleConns: 10,
}
```

### Redis

```go
redisdriver.Config{
    Addr:      "localhost:6379",
    Password:  "",
    DB:        0,
    KeyPrefix: "tasker:",
}
```

## Web UI API Endpoints

Management routes are disabled by default. Before mounting the handler, install
an explicit authentication middleware with `server.UseAuth(...)`. For browser
session authentication, also call `server.UseCSRF()`; state-changing requests
must then send the `X-CSRF-Token` header matching the `tasker_csrf` cookie.

| Method | Path | Description |
|---|---|---|
| `GET` | `/tasker/` | Dashboard HTML |
| `GET` | `/tasker/api/stats` | Global stats |
| `GET` | `/tasker/api/jobs` | Paginated job list |
| `GET` | `/tasker/api/jobs/{id}` | Job detail |
| `POST` | `/tasker/api/jobs/{id}/retry` | Retry a job |
| `POST` | `/tasker/api/jobs/{id}/cancel` | Cancel a job |
| `POST` | `/tasker/api/jobs/batch/retry` | Batch retry |
| `POST` | `/tasker/api/jobs/batch/cancel` | Batch cancel |
| `GET` | `/tasker/api/queues` | Queue metrics |
| `POST` | `/tasker/api/queues/{queue}/pause` | Pause a queue |
| `POST` | `/tasker/api/queues/{queue}/resume` | Resume a queue |
| `GET` | `/tasker/api/workers` | Connected nodes |
| `GET` | `/tasker/api/metrics/jobs` | Per-job-type metrics |
| `GET` | `/tasker/api/metrics/queues` | Per-queue metrics |
| `GET` | `/tasker/events` | SSE real-time events |
| `POST` | `/tasker/api/prune` | Prune old jobs |

## CLI Commands

```bash
tasker:work             # Start worker process
  --queue=default,email #   Queues to listen on
  --workers=3           #   Workers per queue

tasker:dispatch         # Dispatch test jobs
  --count=10            #   Number of jobs
  --queue=default       #   Target queue
  --fail-rate=30        #   % chance of failure
  --delay=500           #   Simulated processing delay (ms)

tasker:job retry <id>   # Retry a specific job
tasker:job cancel <id>  # Cancel a specific job
tasker:job clear        # Clear jobs by state
  --states=failed,cancelled

tasker:queue list       # List queue stats
```

## Running Tests

```bash
# Core tests
go test ./...

# SQL driver tests (uses SQLite in-memory)
go test ./driver/sqldriver/...

# The lease suite (drivertest) against real servers as well as SQLite and
# miniredis: each test creates its own tables or key prefix and removes them
TASKER_REDIS_ADDR=127.0.0.1:6379 \
TASKER_POSTGRES_DSN="postgres://$USER@127.0.0.1:5432/tasker_test?sslmode=disable" \
TASKER_MYSQL_DSN="root@tcp(127.0.0.1:3306)/tasker_test?parseTime=true" \
  go test -run TestLeases ./driver/...

# With race detector
go test -race ./...
```

## License

MIT
