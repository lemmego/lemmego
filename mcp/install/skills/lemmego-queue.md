## When to use this skill

When dispatching background work or adding a scheduled job. `queue` is the
Lemmego provider; `tasker` is the engine underneath it. **Use `queue` in an
application** — reach for `tasker` directly only if you are writing something
that is not a Lemmego app.

## It borrows the connection, and says so

`queue` borrows the application's database connection rather than opening its
own. It declares that it needs `db.Connection`, so it starts after the
database connector wherever either is listed in `LoadProviders` — as do the
database-backed session store, observe and search. The need is optional,
because the redis driver uses none.

What still depends on the list is a provider of **your own** that resolves the
queue, or the connection, in its `Provide` without declaring it: give it
`Needs() []app.Key { return []app.Key{app.KeyOf[db.Connection]()} }`, or it
must be listed after what it uses. `LEMMEGO_BOOT_TRACE=1` prints the order the
providers started in.

## Register the SQL driver yourself

The module does not import a `database/sql` driver, so the application does:

    import _ "github.com/jackc/pgx/v5/stdlib" // postgres
    import _ "github.com/glebarez/go-sqlite"   // sqlite
    import _ "github.com/go-sql-driver/mysql"  // mysql

`lemmego new` writes the one the project chose. Adding a database to an
existing project means adding this yourself. It fails at boot with
`database/sql`'s own message naming the forgotten import, on every environment,
so it is not a mistake you can ship.

It used to import all three, so every project linked the two it had never
configured — the pure-Go sqlite driver alone is twenty-nine packages of
translated libc.

## Running it

    lemmego run tasker:work --queue=default --workers=3
    lemmego run schedule:work        # the scheduler — one process (alias tasker:schedule)

**The web process runs no jobs.** Nothing dispatched is executed until a
`tasker:work` process is running, and neither `lemmego dev` nor the server
starts one. A dispatch with no worker is not an error; the job waits.

## Recurring tasks: internal/schedule, the fluent scheduler

Declare them in `internal/schedule/schedule.go`, passed as
`&queue.Provider{Tasks: schedule.Register}` — **not** in
`queue.Provider.Schedule`, the deprecated v0.7 `[]scheduler.ScheduledJob`
form (gone in v0.9.0; `s.Add(ScheduledJob{...})` takes those entries).

    func Register(s *scheduler.Schedule) {
        s.Job[*jobs.PruneDrafts]().DailyAt("03:00").Timezone("Europe/Paris")
        s.Command("posts:prune", "--days=30").Hourly().WithoutOverlapping()
        s.Call("refresh-sitemap", refreshSitemap).EveryFifteenMinutes().OnOneRunner()
        s.Job[*jobs.SyncInvoices]().Cron("*/5 * * * *")
    }

- **A job is queued; a command or closure runs in the scheduler's process**
  (each firing on its own goroutine) unless `.OnQueue("q")` sends it to a
  worker. Read `module-api tasker/scheduler` for the frequency methods
  before guessing one; `Cron(expr)` covers anything they cannot say.
- **Times are UTC unless `.Timezone("Area/City")`.** A `ScheduledJob` keeps
  `time.Local`. Moving `"0 3 * * *"` to `DailyAt("03:00")` on a server in a
  local zone moves the hour unless you add the zone.
- **Mistakes fail boot**, all listed: `"25:00"`, `EveryNMinutes(7)` (must
  divide 60), an unknown zone, two tasks with one name (`.Name(...)`).
  A command name no command answers to fails `schedule:work`/`list`/`run`.
- **One scheduler, or `OnOneRunner()` on every task that must not run twice.**
  Without it, two `schedule:work` processes run each task twice.
  `WithoutOverlapping()` skips a firing while the last run holds the lock; a
  queued job holds it until a worker finishes it. Both lock through the
  queue's driver — no cache needed.
- **For a queued job, the run and its hooks (`OnSuccess`, `OnFailure`) are the
  dispatch**, not the job's outcome — that is the worker's, on the dashboard.
  Failures of commands/closures are logged, passed to `OnFailure`, and
  announced as `scheduler.TaskFailed` (also `TaskFinished`, `TaskSkipped`).
- `schedule:list` shows each task's frequency and next run;
  `schedule:run` runs the current minute's tasks once (for an external cron);
  **`schedule:run-once <name>`** (alias `tasker:run`) runs one task now, in
  that process — real work, no locks or conditions, not a dry run.
- Test by travelling the clock: `a.FreezeTime(...)`, `a.Travel(time.Minute)`,
  then `scheduletest.RunDue(a)`; `scheduletest.AssertScheduled[*jobs.X](a,
  "daily at 03:00")`. The scheduler reads the application's clock.

## Jobs live in internal/jobs and are registered by `lemmego generate`

A job is a struct in `internal/jobs` whose pointer has
`Handle(context.Context) error`; its exported fields are the payload. After
adding, renaming or removing one, run:

    lemmego generate          # or: lemmego gen jobs

It writes `internal/jobs/**/jobs_gen.go`, whose `init` calls
`queue.Register[*T]()` for every job type there — commit it, never edit it.
`lemmego generate --check` and the project's `TestGeneratedFilesFresh` fail
when it is stale. **Everything in internal/jobs with that method is
registered**, so keep non-jobs out of it.

**An unregistered type cannot be dispatched**: `queue.Dispatch` returns
`tasker.ErrUnregisteredJob` naming `queue.Register[*T]()`, and nothing is
queued. A test that dispatches its own job type registers it
(`func init() { queue.Register[*myJob]() }`).

A job reads services from its `ctx` (`app.FromContext(ctx)`,
`orm.Model[T](ctx)`), not from an injected `app` field. Outside
`internal/jobs`, register by hand: `queue.Register[*billing.Charge]()`,
`queue.WithFactory(func() *T {...})` for fields the payload lacks, or the
escape hatch `queue.RegisterJob(name, factory)` — a type registered that way
is dispatched with *that name*.

**Kinds.** A job's kind is its import path and type name
(`example.com/app/internal/jobs.SendWelcome`). Renaming or moving a job while
some are queued strands them: keep the old kind with
`queue.Register[*T](queue.Kind("old"))` or a `JobKind() string` method.
Through v0.8.x a worker also answers to the v0.7 kind (`*jobs.SendWelcome`),
so pre-upgrade jobs drain; v0.9 drops that. In a rolling deploy from v0.7,
upgrade workers first or set `TASKER_LEGACY_KINDS=true` until no v0.7 worker
remains.

A scheduled job whose type is not registered is registered for you; given a
value (`s.Job(&jobs.X{App: s.App()})`), a copy of it is the factory, so
unexported dependencies survive.

## A long job runs once; a dead worker's job runs again

A running job holds a **lease** of `TASKER_REQUEUE_SEC` (60s by default). Its
worker renews it every third of that while the job runs, and `tasker:work`
puts back only the jobs whose lease expired — their worker died or stalled.
So a job may run for as long as it needs without being started a second time,
and `TASKER_REQUEUE_SEC` is how long a crashed worker's job waits before it
runs again, **not** a cap on how long a job may take. Raising it does not make
long jobs safer; it only delays recovery from a crash.

Still write a job to survive a second run: a worker that dies mid-job leaves
its work half done, and the job runs again from the top. A run that lost its
lease (its job was reaped and claimed elsewhere) has its context cancelled
with `tasker.ErrLeaseLost` and its outcome discarded, so honour `ctx` in a
long loop.

A job reaped at its last attempt is failed with a `lease expired` error, and
its `Failed` hook does **not** run.

## Jobs that must not overlap: ShouldLock

    func (j *SyncAccount) LockKey() string            { return "sync-account:" + j.AccountID }
    func (j *SyncAccount) LockTimeout() time.Duration { return 10 * time.Minute }

Two jobs with the same `LockKey` never run at once, on any worker. One that
finds the key held **is not dropped and does not spend an attempt**: it goes
back on the queue and is tried again five seconds later. `LockTimeout` is how
long the lock outlives a worker that died holding it; it is renewed while the
job runs, so a job longer than it keeps the lock. This is not uniqueness at
dispatch time — three dispatches still run three times, one after another.

## Two projects on one Redis share one queue

The Redis driver's keys start with `TASKER_REDIS_PREFIX`, `tasker:` by default.
Two applications on the same Redis database and prefix take each other's jobs,
and each fails the other's as an unregistered kind.

A queued event listener (`event.ListenQueued`) dispatches its job onto this
queue; see the events skill. Give every project its own
prefix, and its own `CACHE_PREFIX` for the same reason.

A dashboard is mounted automatically at `/tasker/` with a JSON API beneath it;
`TASKER_ROUTE_PREFIX` moves it. In a project with authentication the scaffold
gates it on an admin list read from `TASKER_ADMINS`, which is **empty by
default** — that closes the dashboard rather than opening it, so an empty list
is not a misconfiguration to fix by removing the gate.

## Configuration

`&queue.Provider{}` reads `queue.Config` from `TASKER_*` once, before anything
starts, and with no `TASKER_DSN` uses the application's own database (the
resolved `*db.Config`). A value that cannot be read stops the boot. Decide
something in code with `Configure: func(cfg *queue.Config, c
*app.ConfigContext)`, which runs after the environment; there is no
`Provider.Config` field. Precedence: defaults < `TASKER_*` < `Configure` <
`apptest.Override`. `queue.Dispatch(ctx, job)` queues onto the application
`ctx` belongs to — pass the request's or job's context, not
`context.Background()`.

## Testing

`q := queuetest.Fake(a)` records dispatches for that App instead of
enqueueing them: `q.AssertPushed[*jobs.X](pred)`, `AssertPushedOn`,
`AssertPushedTimes`, `AssertNotPushed`, `AssertNothingPushed`. Each decodes
the payload, so a job that does not survive JSON fails there. `q.RunPushed()`
runs them as a worker would, decoding each by its registered kind. Do not read queue stats
or run a worker in a test to see whether something was queued.

## Check first

`search-docs` section `queue`, `module-api` on `queue`. The README documents the
configuration priority order, which is where surprises live.
