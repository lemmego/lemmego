---
title: Queue & Background Jobs
type: docs
prev: docs/cache/events
next: docs/mail/
weight: 126
sidebar:
  open: true
---

Somebody signs up and you send them a welcome email. Your mail server takes
four seconds. They sat and watched a loading spinner for four seconds, and if
the mail server had been down they would have seen an error for something that
worked.

The fix is not to do it during the request. You write down that the email
needs sending, answer immediately, and something else does the work a moment
later. That list of things-to-do is a **queue**, each entry on it is a **job**,
and the separate process that picks them up and runs them is a **worker**.

```go
queue.Dispatch(ctx, SendWelcomeEmail{UserID: user.ID})   // returns at once
```

{{< callout type="warning" >}}
**A job does nothing until a worker is running.** The queue is just a list;
`lemmego run tasker:work` is what empties it. If your jobs seem to vanish, the
first thing to check is whether a worker is up.
{{< /callout >}}

Anything slow or failure-prone belongs here: email, image processing, calling
somebody else's API, nightly cleanups.

## Quick start

The queue provider is already registered in new projects:

```go
// bootstrap/providers.go
&queue.Provider{}
```

With no config, it auto-reads the database connection from your existing `configs/database.go`. Jobs are stored in the same database as your app.

## Defining a Job

Jobs implement the `Job` interface:

```go
package jobs

import (
    "context"
    "fmt"
    "lemmego.org/tasker/queue"
    "lemmego.org/tasker"
)

type SendWelcomeEmail struct {
    UserID int    `json:"user_id"`
    Email  string `json:"email"`
}

func (j *SendWelcomeEmail) Handle(ctx context.Context) error {
    fmt.Printf("Sending email to %s\n", j.Email)
    return nil
}

func init() {
    queue.RegisterJob("*jobs.SendWelcomeEmail", func() tasker.Job {
        return &SendWelcomeEmail{}
    })
}
```

### Reading configuration in a job

A job runs on a context carrying the application whose worker runs it, so it
reads that application's configuration — and reaches its services — from
`ctx`:

```go
func (j *SendWelcomeEmail) Handle(ctx context.Context) error {
    appURL := app.ConfigFrom(ctx).URL               // the framework's app.Config
    settings := configs.From(ctx)                    // your own configs.Settings
    from := app.GetFrom[*mail.Config](ctx).From      // a module's configuration

    a, _ := app.FromContext(ctx)
    mailer := app.Get[*mail.Mailer](a)
    // ...
}
```

A scheduled job dispatched by `tasker:schedule`, and one run by hand with
`tasker:run`, see the same. There is no package-level configuration to read
instead.

## Dispatching Jobs

`queue.Dispatch` queues onto the application `ctx` belongs to — a request's,
a job's, a command's — so pass the context you were given rather than
`context.Background()`.

```go
queue.Dispatch(ctx, &SendWelcomeEmail{
    UserID: 42,
    Email:  "user@test.com",
})

// With options
queue.Dispatch(ctx, &SendWelcomeEmail{UserID: 43},
    tasker.OnQueue("email"),
    tasker.WithDelay(5*time.Minute),
    tasker.WithTags("priority"),
)
```

## Running Workers

```bash
lemmego run tasker:work --queue=default,email --workers=3
```

Workers claim jobs from the database atomically and process them. Run multiple worker processes across different machines — they coordinate through the shared database.

The flags choose the queues and how many workers each runs. The timings —
`TASKER_HEARTBEAT_SEC`, `TASKER_REQUEUE_INTERVAL_SEC`, `TASKER_REQUEUE_SEC`
and the prune settings — come from your configuration.

## Optional Job Interfaces

Customize job behavior by implementing optional interfaces:

| Interface | Purpose |
|-----------|---------|
| `ShouldQueue` | Set a custom queue name |
| `ShouldDelay` | Delay job execution |
| `ShouldRetry` | Max retry attempts |
| `ShouldFail` | Called when all retries exhausted |
| `ShouldTag` | Tags for dashboard filtering |
| `ShouldBatch` | Group jobs into batches |
| `ShouldTimeout` | Per-job timeout |
| `ShouldLock` | Never run at the same time as another job with the same key |
| `BeforeHandleHook` | Run before job execution |
| `AfterHandleHook` | Run after successful execution |
| `BeforeRetryHook` | Run before each retry |

## Long jobs and crashed workers

A job a worker has picked up is that worker's for a **lease** of
`TASKER_REQUEUE_SEC` — a minute by default. While the job runs, its worker
renews the lease every twenty seconds. Every thirty seconds the worker
process puts back the jobs whose lease ran out, because nothing renewed it:
their worker crashed, was killed in a deploy, or hung.

So a job can take as long as it needs. A nightly cleanup that runs for an
hour runs once, on one worker, and the setting is not a limit on how long a
job may take — it is how long a crashed worker's job waits before another
worker starts it again. Raising it only slows that recovery down.

{{< callout type="info" >}}
**Write jobs to survive running twice.** A worker that dies in the middle of
a job leaves the work half done, and the job starts again from the top on
another worker. Deleting rows before files, and treating a file that is
already gone as deleted, makes a cleanup safe to repeat.
{{< /callout >}}

Two more things follow from the lease:

- **A job lost at its last attempt fails** with a `lease expired` error
  instead of being retried, and its `Failed` method is not called, because no
  worker is running it.
- **A run that lost its job stops.** If a worker was cut off for longer than
  the lease — a network partition, a long pause — its job may already be
  running elsewhere. At its next heartbeat the first run's `ctx` is cancelled
  with `tasker.ErrLeaseLost`, and whatever it returns is thrown away rather
  than recorded over the run that has the job now. Check `ctx` in a long loop.

Leases compare times written by different machines, so keep their clocks in
sync (any NTP client does). On MySQL, whose `TIMESTAMP` keeps whole seconds,
keep the lease at several seconds or more.

## Jobs that must not overlap

Implement `ShouldLock` and two jobs with the same key never run at the same
time, on any worker:

```go
func (j *SyncAccount) LockKey() string            { return "sync-account:" + j.AccountID }
func (j *SyncAccount) LockTimeout() time.Duration { return 10 * time.Minute }
```

A job that finds its key taken is **not dropped and does not use up an
attempt**: it goes back on the queue and is tried again five seconds later.
A job allowed one attempt therefore waits its turn rather than failing.

`LockTimeout` is how long the lock outlives a worker that crashed while
holding it. The lock is renewed while the job runs, so a job that takes longer
than `LockTimeout` keeps it.

This is not uniqueness when you dispatch. Three dispatches with the same key
still run three times, one after another. To stop a duplicate being queued at
all, check before you dispatch.

## Testing

`queuetest.Fake(a)` records what an App dispatches instead of enqueueing it,
and asserts on the decoded jobs:

```go
q := queuetest.Fake(a)
a.Post("/posts").ActingAs(author).JSON(in).Send().AssertStatus(201)
q.AssertPushed[*jobs.NotifyFollowers](func(j *jobs.NotifyFollowers) bool { return j.PostID == 1 })
q.RunPushed() // run them now, as a worker would
```

See [Testing](/docs/testing#queue).

## Retry & Backoff

By default, jobs use exponential backoff: `2^attempt * 2s`, max 24h. Max 3 attempts. Configure per job:

```go
func (j *MyJob) MaxAttempts() int { return 5 }
```

Failed jobs appear on the dashboard with full error stack traces. Click "Retry" to re-queue them.

## Worker Pools

Set how many workers each queue runs with `TASKER_WORKERS` — a count for the
default queue, or `queue=count` pairs:

```env
TASKER_WORKERS=default=3,email=5,images=10
```

or in code, with a `Configure` hook:

```go
&queue.Provider{
    Configure: func(cfg *queue.Config, c *app.ConfigContext) {
        cfg.Workers = map[string]int{"default": 3, "email": 5, "images": 10}
    },
}
```

Enable auto-scaling to adjust workers to the queue's backlog with
`TASKER_AUTOSCALE=true`, or `cfg.EnableAutoscale = true` in the same hook.

The kind you register is the job's Go type as `%T` prints it —
`*jobs.SendWelcomeEmail` here. A worker reads the kind off each queued job and
calls the factory registered under it to get a value to decode the payload
into. A dispatched job whose kind was never registered fails on the worker
with `no job registered for kind`.

## Scheduling Recurring Jobs

A **scheduled job** is one that runs on a timer — a report every morning, a
cleanup every fifteen minutes — rather than because somebody did something.
List them in the provider's `Schedule` function, each with an ID and a cron
expression:

```go
// bootstrap/providers.go
&queue.Provider{
    Schedule: func(a app.App) []scheduler.ScheduledJob {
        return []scheduler.ScheduledJob{
            {ID: "daily-report", Schedule: "0 6 * * *", Job: &jobs.GenerateReport{}},
            {ID: "prune-uploads", Schedule: "*/15 * * * *", Job: jobs.NewPruneUploads(a), Queue: "maintenance"},
        }
    },
}
```

`Queue` is optional; leave it out and the job goes to the queue its
`ShouldQueue` method names, or to the default queue.
`Opts` takes the same `tasker.DispatchOpt` values as `Dispatch`.

Then start the scheduler as **exactly one** process:

```bash
lemmego run tasker:schedule
```

The scheduler only puts each job on the queue when its time comes; a worker
runs it, so you need `tasker:work` running as well. Run one scheduler, not one
per replica — two schedulers queue every job twice. For a job where a second
run would do harm, such as a weekly email, also take a
[cache lock](/docs/cache/locks) inside the job.

### Registering scheduled jobs

You don't need to call `queue.RegisterJob` for a scheduled job — every job in
`Schedule` has its kind registered for you, in every process, workers
included. The factory hands the worker a copy of the value you put in the
list, and then decodes the payload over it. That means unexported fields
survive the trip even though they never go into the payload, so a job can keep
a dependency such as the `app.App`:

```go
package jobs

type PruneUploads struct {
    app app.App // not in the payload; kept because the worker copies this value
}

func NewPruneUploads(a app.App) *PruneUploads { return &PruneUploads{app: a} }

func (j *PruneUploads) Handle(ctx context.Context) error {
    // use j.app here
    return nil
}
```

If you register the same kind yourself with `queue.RegisterJob`, your factory
is used instead.

A scheduled `Job` must be a non-nil pointer to a struct, such as
`&jobs.GenerateReport{}`. Anything else — a struct value, a nil pointer —
stops the application at startup with an error naming the job's ID, because a
worker could never decode it. A malformed cron expression stops startup the
same way.

### Running a scheduled job now

To run one scheduled job immediately — to check it works, or to catch up after
an outage — pass its ID to `tasker:run`:

```bash
lemmego run tasker:run daily-report
```

It calls the job's `Handle` in that process and prints how long it took, so
you need no worker and you see the job's own error if it fails. With no ID it
lists every scheduled job and its cron expression:

```bash
lemmego run tasker:run
```

{{< callout type="warning" >}}
**`tasker:run` is not a dry run.** The job does its real work — the email is
sent, the rows are deleted. It runs outside the queue, so there are no
retries and the run does not appear on the dashboard.
{{< /callout >}}

## Web Dashboard

The dashboard lives at `http://localhost:1490/tasker/`, and it is **closed
until you say who may use it**. Visiting it before then answers 401.

That is deliberate rather than an oversight. The dashboard can retry, cancel
and delete jobs and pause a queue, so the failure mode of an open default is a
public button that clears somebody's work.

```go
&queue.Provider{
    DashboardAuth: func(c app.Context) bool {
        if err := auth.Check(c); err != nil {
            return false
        }
        user, ok := auth.UserAs[*models.User](c)
        return ok && slices.Contains(taskerAdmins(), user.Email)
    },
}
```

Return `true` to let the request through, `false` for 401.

{{< callout type="warning" >}}
**Call `auth.Check` first.** The dashboard is mounted as a raw
`http.Handler`, so none of the router's middleware runs for it and nothing has
looked at the request's cookie by the time your predicate is called. Leave it
out and the user is always absent, so the dashboard refuses everyone —
including the administrators you just listed.
{{< /callout >}}

In a scaffolded project this is already wired, reading a comma-separated list
from `TASKER_ADMINS`:

```bash
TASKER_ADMINS=ada@example.com,grace@example.com
```

`auth.Check` resolves a session cookie and a bearer token alike, so the same
rule covers a browser and an API client — see
[The Current User](/docs/security/current-user). And nothing obliges the rule
to involve a user at all; a shared secret header or an IP allowlist is just as
valid, which is why `DashboardAuth` is a predicate over the request rather
than over a user:

```go
DashboardAuth: func(c app.Context) bool {
    return subtle.ConstantTimeCompare(
        []byte(c.Header("X-Tasker-Key")), []byte(key)) == 1
},
```

CSRF protection is enabled alongside it automatically, since the dashboard
posts from a browser.

Once open:

| Feature | Description |
|---------|-------------|
| Stat cards | Status, jobs/min, processes, failed count |
| Queues table | Available/running/completed/failed per queue, pause/resume |
| Jobs table | Filterable by state (failed, retryable, running, etc.) |
| Job detail | Payload, errors, execution timeline, output |
| Actions | Retry, cancel, batch retry, batch cancel |
| Workers | Connected nodes with uptime |
| Metrics | Per-job-type throughput, avg runtime, fail rate |
| Live updates | Auto-refresh every 10 seconds + SSE real-time stats |

## API Endpoints

All endpoints are mounted under `/tasker/`, and every one of them is behind
`DashboardAuth` — including the `POST`s that retry, cancel and prune:

| Method | Path | Description |
|--------|------|-------------|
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
| `GET` | `/tasker/events` | SSE real-time stream |
| `POST` | `/tasker/api/prune` | Prune old jobs |

## Configuration

The provider reads its configuration, `queue.Config`, from `TASKER_*` once,
before anything starts. A value that cannot be read stops the boot with every
other problem, rather than falling back to a default.

### Via .env

```env
TASKER_DRIVER=sql            # or redis
TASKER_ROUTE_PREFIX=/jobs
TASKER_TABLE_PREFIX=myapp_
TASKER_QUEUE=default
TASKER_MAX_ATTEMPTS=3
TASKER_WORKERS=3             # or default=3,mail=2
TASKER_HEARTBEAT_SEC=5       # a whole number of seconds, or a duration: 5s
TASKER_REQUEUE_INTERVAL_SEC=30  # how often expired leases are checked
TASKER_REQUEUE_SEC=60        # how long a running job's lease lasts without a heartbeat
TASKER_PRUNE_INTERVAL_HOURS=24
TASKER_PRUNE_HOURS=168
TASKER_AUTOSCALE=false
```

Each interval takes a whole number in the unit its name says, or a duration
such as `90s`. An empty value is the same as an unset one and takes the
default. `TASKER_ADMINS` is not the queue's: the scaffold keeps it in your
`configs.Settings` and reads it in `DashboardAuth`.

### Via a Configure hook

A `Configure` hook runs after the environment is read, so it has the last word
over `.env`:

```go
&queue.Provider{
    Configure: func(cfg *queue.Config, c *app.ConfigContext) {
        cfg.RoutePrefix = "/admin/jobs"
        cfg.DefaultMaxAttempts = 5
    },
}
```

`queue.Config` has `Driver`, `DSN`, `DriverName`, `TablePrefix`,
`RoutePrefix`, `MaxOpenConns`, `MaxIdleConns`, `ConnMaxLifetime`, `Redis`,
`DefaultQueue`, `DefaultMaxAttempts`, `Workers`, `EnableAutoscale` and the
supervisor's timings as `time.Duration`s: `HeartbeatInterval`,
`RequeueInterval`, `RequeueTimeout`, `PruneInterval` and `PruneAfter`. Read the
resolved value with `app.Lookup[*queue.Config](a)`, or
`app.GetFrom[*queue.Config](ctx)` in a job. In a test, change it with
`apptest.Override(func(cfg *queue.Config) { ... })`.

## Which database the queue uses

With the SQL driver and no `TASKER_DSN`, the queue uses the application's own
connection, so jobs live in the same database as everything else and there is
one thing to back up.

Point it somewhere else with `TASKER_DSN` if you want the queue isolated — but
be careful what you point it at. A queue on an in-memory database accepts jobs
and loses every one of them on restart, silently: the tables are recreated
empty and nothing reports that anything was dropped. The queue logs a warning
when it detects one.

## Driver Support

### SQL (PostgreSQL / MySQL / SQLite)

Default driver. Stores jobs in a `tasker_jobs` table with atomic claiming using `SELECT ... FOR UPDATE SKIP LOCKED`. Supports all SQL databases.

### Redis

Alternative driver for node coordination, leader election, and distributed locking (job queue implementation uses database).

## Architecture

```
   ┌──────────────┐     ┌──────────────┐
   │   Web App    │     │  Worker 1    │
   │  Dispatch    │     │  Supervisor  │
   │  Dashboard   │     │  └─Pool (3)  │
   └──────┬───────┘     └──────┬───────┘
          │                    │
          └────────┬───────────┘
                   │
          ┌────────▼────────┐
          │   PostgreSQL    │
          │  (jobs table)   │
          │  SELECT FOR     │
          │  UPDATE SKIP    │
          │  LOCKED         │
          └─────────────────┘
```

Multiple workers share the same database — they claim available jobs atomically. No direct inter-node communication needed. Scale by adding more worker processes.

## CLI Commands

```bash
lemmego run tasker:work            # Start worker
  --queue=default,email            #   Queues to listen on
  --workers=3                      #   Workers per queue

lemmego run tasker:dispatch        # Dispatch test jobs
  --count=10
  --queue=default
  --fail-rate=30                   # % chance of failure
  --delay=500                      # Simulated processing delay (ms)

lemmego run tasker:schedule        # Run the scheduler (exactly one process)

lemmego run tasker:run             # List the scheduled jobs
lemmego run tasker:run daily-report  # Run one scheduled job now, in this process

lemmego run tasker:job retry 5     # Retry job #5
lemmego run tasker:job cancel 5    # Cancel job #5

lemmego run tasker:queue list      # List queue stats
```

## Next steps

- [Mail](/docs/mail/) — the queued sending this worker performs.
- [Notifications](/docs/notifications/) — multi-channel sending over the same
  worker.
- [The connection seam](/docs/database/connection-seam/) — the connection the
  SQL driver borrows.
