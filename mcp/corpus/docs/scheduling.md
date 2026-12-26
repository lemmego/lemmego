---
title: Task Scheduling
type: docs
prev: docs/queue
next: docs/mail/
weight: 127
sidebar:
  open: true
---

Some work happens because time passed, not because somebody clicked
something: a report every morning, a cleanup every fifteen minutes, a sync
every hour on weekdays. You declare that work once, in Go, on a **schedule**,
and one process — the **scheduler** — runs each task when its time comes.

```go
// internal/schedule/schedule.go
package schedule

import (
    "lemmego.org/tasker/scheduler"

    "example.com/shop/internal/jobs"
)

func Register(s *scheduler.Schedule) {
    s.Job[*jobs.PruneDrafts]().DailyAt("03:00").Timezone("Europe/Paris")
    s.Command("posts:prune", "--days=30").Hourly().WithoutOverlapping()
    s.Call("refresh-sitemap", refreshSitemap).EveryFifteenMinutes().OnOneRunner()
    s.Job[*jobs.SyncInvoices]().Cron("*/5 * * * *")
}
```

```go
// bootstrap/providers.go
&queue.Provider{
    Tasks: schedule.Register,
}
```

A new project with a queue has this file already, scheduling the example
job daily.

{{< callout type="warning" >}}
**Nothing runs until the scheduler is running.** Start it as one process:
`lemmego run schedule:work`. It runs commands and closures itself and puts
jobs on the queue, so a worker (`lemmego run tasker:work`) must be running
too.
{{< /callout >}}

## What a task runs

**A job** goes on the queue each time it is due, and a worker runs it like any
other job, with retries and the dashboard:

```go
s.Job[*jobs.PruneDrafts]().Daily()                          // a new *jobs.PruneDrafts each time
s.Job(&jobs.Report{Kind: "weekly"}).WeeklyOn(time.Monday, "08:00") // this value, each time
```

Without a value the job is a new zero value of its type. Given a value, that
value is what is queued, and a worker starts from a copy of it before
decoding the payload over it — so an unexported dependency the value was
built with, which never goes into the payload, survives the trip. A job type
nobody [registered](/docs/queue/#registering-jobs) is registered for you, in
every process that builds the schedule, workers included.

**A console command** runs in the scheduler's process, as
`lemmego run posts:prune --days=30` would run it:

```go
s.Command("posts:prune", "--days=30").Hourly()
```

Each run builds a fresh copy of the command, so its flags start from their
defaults; what it prints is kept with the run. A name that no command answers
to stops `schedule:work`, `schedule:list` and `schedule:run` before anything
runs.

**A closure** runs in the scheduler's process. It needs a name, for the logs,
its locks and `schedule:list`:

```go
s.Call("refresh-sitemap", func(ctx context.Context) error {
    return sitemaps.Rebuild(ctx) // your own code
}).EveryFifteenMinutes()
```

Its context carries the application, so it reaches the database and the
configuration as a job does, and `app.Now(ctx)` reads the application's clock.

Commands and closures run each firing on their own goroutine: a slow one
never holds up another task, or the next minute. To run one on a worker
instead — for the queue's retries and dashboard — give it a queue:

```go
s.Command("reports:build").Daily().OnQueue("reports") // queued as a scheduler.CommandJob
s.Call("warm-cache", warm).Hourly().OnQueue("default") // queued as a scheduler.CallJob
```

A worker runs a queued closure by finding it, by name, in the schedule its own
process built — which is why the name must be unique.

## Frequencies

Each method sets part of a cron expression and leaves the rest, so they
compose: `DailyAt("08:00").Weekdays()` is `0 8 * * 1-5`. Times are `"HH:MM"`,
24-hour.

| Method | Runs | Cron |
| --- | --- | --- |
| `EveryMinute()` | every minute | `* * * * *` |
| `EveryTwoMinutes()`, `EveryFiveMinutes()`, `EveryTenMinutes()`, `EveryFifteenMinutes()`, `EveryThirtyMinutes()` | every n minutes from the top of the hour | `*/5 * * * *` |
| `EveryNMinutes(n)` | every n minutes; n divides 60 | `*/20 * * * *` |
| `Hourly()` | at the top of every hour | `0 * * * *` |
| `HourlyAt(17)` | every hour at :17 | `17 * * * *` |
| `EveryNHours(6)` | every n hours from midnight; n divides 24 | `0 */6 * * *` |
| `Daily()` | at midnight | `0 0 * * *` |
| `DailyAt("13:05")` | every day at 13:05 | `5 13 * * *` |
| `TwiceDaily(1, 13)`, `TwiceDailyAt(1, 13, 15)` | at two hours of the day | `0 1,13 * * *` |
| `Weekly()` | Sunday at midnight | `0 0 * * 0` |
| `WeeklyOn(time.Monday, "08:00")` | Mondays at 08:00 | `0 8 * * 1` |
| `Monthly()` | the 1st at midnight | `0 0 1 * *` |
| `MonthlyOn(15, "09:30")` | the 15th at 09:30; a month without the day is skipped | `30 9 15 * *` |
| `Quarterly()` | the 1st of January, April, July and October | `0 0 1 1,4,7,10 *` |
| `Yearly()` | the 1st of January | `0 0 1 1 *` |
| `Weekdays()`, `Weekends()`, `Days(time.Monday, time.Thursday)` | only on those days | `* * * * 1-5` |
| `At("09:30")` | sets the time, keeping the days: `Weekdays().At("09:30")` | `30 9 * * 1-5` |
| `Cron("*/5 2 * * *")` | the expression as written, replacing the rest | |

`Cron` is the escape hatch: five fields, an `@daily`-style descriptor, or
either after `CRON_TZ=Zone`. Anything the methods cannot say, it can.

A mistake — `DailyAt("25:00")`, `EveryNMinutes(7)`, an unknown time zone, a
malformed expression, two tasks with one name — stops the application at
boot, with every mistake in the schedule listed at once. It is never a task
that silently does not run.

## Conditions

A due task can still be skipped:

```go
s.Job[*jobs.SyncCRM]().EveryFifteenMinutes().Between("09:00", "17:00")
s.Job[*jobs.Rebuild]().Hourly().UnlessBetween("23:00", "01:00") // spans midnight
s.Call("digest", sendDigest).DailyAt("07:00").When(func(ctx context.Context) bool {
    return configs.From(ctx).DigestsEnabled
})
s.Call("paging", page).EveryMinute().Skip(isMaintenanceWindow)
s.Command("billing:charge").Daily().Environments("production")
```

`Between` and `UnlessBetween` read the task's own time zone, both ends
included. `When` and `Skip` are asked at each firing. `Environments` compares
`APP_ENV`.

## Time zones

Times are read in **UTC** unless the task names a zone:

```go
s.Job[*jobs.MorningReport]().DailyAt("09:00").Timezone("Asia/Dhaka")
s.Job[*jobs.Payroll]().MonthlyOn(1, "06:00").Timezone("America/New_York")
```

`In(loc)` takes a `*time.Location` you already have. A `Cron` expression that
names its own zone with `CRON_TZ=` keeps it.

### Daylight saving

In a zone that changes its clocks, a task that runs at a time of day — any
task whose hour is fixed, such as `DailyAt`, `WeeklyOn` or `30 2 * * *` — is
neither skipped nor doubled:

- **When the clock goes forward** over its time, it runs as soon as the gap
  ends. On 8 March 2026, when 02:00 in New York became 03:00, a task at 02:30
  ran at 03:00 EDT.
- **When the clock goes back** and repeats an hour, it runs once, at the first
  of the two. On 1 November 2026 a task at 01:30 in New York ran at 01:30 EDT,
  not again at 01:30 EST.

A task that runs on an interval — every minute, every fifteen minutes,
hourly — runs in every real minute or hour there is. On the night the clock
goes back an hourly task runs 25 times, at both 01:00s; on the night it goes
forward it runs 23 times, and nothing is owed for the hour that never
happened.

To avoid thinking about it, schedule in UTC, the default.

## Overlapping runs and several schedulers

**`WithoutOverlapping()`** skips a firing while the task's previous run is
still going — an import that sometimes takes longer than its interval:

```go
s.Command("imports:run").EveryFiveMinutes().WithoutOverlapping()
s.Job[*jobs.Reindex]().Hourly().WithoutOverlapping(2 * time.Hour)
```

A queued job holds the lock from the moment it is queued until it is
finished — a worker completes it or it fails for good, it is cancelled (from
the queue dashboard, with `queue.Cancel`, or through the driver), or the
queue gives up on its last attempt after its worker died — so a slow job is
not queued again behind itself, and a cancelled one does not hold the task
back. The lock expires on its own after 24 hours, or the duration you give,
which bounds how long anything else that dies holding it can block the task.

**`OnOneRunner()`** (also `OnOneServer()`) is for running more than one
scheduler — two replicas, so the schedule survives a machine going away. Each
firing of the task takes a lock for that minute, and only the scheduler that
gets it runs the task; the others skip it:

```go
s.Job[*jobs.MonthlyInvoices]().Monthly().OnOneRunner()
```

Both take their locks through the queue's own driver — the locks table on
PostgreSQL, MySQL, MariaDB and SQLite, keys on Redis — so they need nothing
else configured, and every scheduler sharing the queue shares the locks. A
task without `OnOneRunner` runs in every scheduler, so with two schedulers
either mark every task or run one.

When a lock keeps a task from running, the scheduler logs it and announces a
`scheduler.TaskSkipped` event with the reason.

## Hooks and failures

```go
s.Command("backups:run").Daily().
    Before(func(ctx context.Context) { slog.InfoContext(ctx, "backup starting") }).
    OnSuccess(func(ctx context.Context, r scheduler.Run) { pingHeartbeat(ctx, "backups") }).
    OnFailure(func(ctx context.Context, r scheduler.Run) { alertOnCall(ctx, r.ID, r.Err) }).
    After(func(ctx context.Context, r scheduler.Run) { recordDuration(r.ID, r.Duration) })
```

They run in the scheduler's process, in that order: `Before`, the run,
`OnSuccess` or `OnFailure`, then `After`. A `scheduler.Run` carries the task's
name (`ID`), when it was due (`At`), how long it took, a command's output and
the error. A closure or command that panics is recovered as a
`*scheduler.PanicError` and reported as a failure; the scheduler keeps
running every other task.

For a queued job the run is the dispatch: success means the job is on the
queue, and what it does there is the worker's to report — its retries, its
failure, the [dashboard](/docs/queue/#web-dashboard).

Every run is also announced as a typed [event](/docs/core-concepts/event-system/)
to the application's listeners, so one listener can watch every task:

```go
event.Listen(a, func(ctx context.Context, e scheduler.TaskFailed) error {
    return alertOnCall(ctx, e.ID, e.Err)
})
```

| Event | When |
| --- | --- |
| `scheduler.TaskFinished` | after every run, failed or not |
| `scheduler.TaskFailed` | after a run that failed |
| `scheduler.TaskSkipped` | when a lock kept a due task from running |

A failure is logged either way.

## Names

Every task has a name: a job is named after its type (`jobs.PruneDrafts`), a
command after its line (`posts:prune --days=30`), a closure after the name you
gave `Call`. `Name` sets another:

```go
s.Job[*jobs.Prune]().Daily().Name("prune-drafts")
s.Job[*jobs.Prune](&jobs.Prune{Days: 365}).Monthly().Name("prune-archive")
```

Two tasks with one name are a mistake, because the name keys the locks and
`schedule:run-once`.

## Commands

```bash
lemmego run schedule:work              # run the scheduler, as one process
lemmego run schedule:list              # every task, its frequency and its next run
lemmego run schedule:run               # run what is due this minute, then exit
lemmego run schedule:run-once prune-drafts  # run one task now, in this process
```

`schedule:list` reads the application's clock:

```text
NAME                   RUNS           FREQUENCY                                  CRON          TIMEZONE    NEXT RUN
jobs.PruneDrafts       queue:default  daily at 09:00 (without overlapping)       0 9 * * *     Asia/Dhaka  2026-12-26 09:00 +06 (in 16h40m)
posts:prune --days=30  in process     hourly (on one runner)                     0 * * * *     UTC         2026-12-25 11:00 UTC (in 40m)
refresh-sitemap        in process     every 15 minutes, between 08:00 and 18:00  */15 * * * *  UTC         2026-12-25 10:30 UTC (in 10m)
```

`schedule:run` is for a platform whose own cron starts a process every
minute — a Kubernetes CronJob, a system crontab — instead of keeping
`schedule:work` running:

```text
* * * * * cd /srv/app && ./app schedule:run
```

`schedule:run-once` calls the task directly, now, without its conditions or
locks, and prints its error if it fails: a job's `Handle` runs in that
process, so no worker is needed. It is not a dry run — the email is sent, the
rows are deleted — and nothing it runs counts as a firing. With no name it
lists the tasks.

The v0.7 names still answer: `tasker:schedule` is `schedule:work`, and
`tasker:run` is `schedule:run-once`.

## Testing

The scheduler reads the [application's clock](/docs/testing/#time), so a test
moves the clock and runs what is due:

```go
func TestThePruneRunsAtThree(t *testing.T) {
    a := testapp.New(t)
    q := queuetest.Fake(a)
    scheduletest.AssertScheduled[*jobs.PruneDrafts](a, "daily at 03:00")

    a.FreezeTime(time.Date(2026, 12, 25, 2, 59, 0, 0, time.UTC))
    scheduletest.AssertNotRan(t, scheduletest.RunDue(a), "jobs.PruneDrafts")

    a.Travel(time.Minute)
    scheduletest.AssertRan(t, scheduletest.RunDue(a), "jobs.PruneDrafts")
    q.AssertPushed[*jobs.PruneDrafts]()
}
```

- `scheduletest.RunDue(a)` runs the tasks due in the clock's current minute,
  as the scheduler would, and returns their runs once every one has finished:
  a job has been queued (onto the fake, here), a command or closure has
  returned.
- `AssertScheduled[J](a, frequency)`, `AssertCommandScheduled(a, line,
  frequency)` and `AssertCallScheduled(a, name, frequency)` take the
  description `schedule:list` prints (`"daily at 03:00"`, `"every 5 minutes"`,
  `"on weekdays at 08:00"`) or the cron expression, and return the task, whose
  `Location`, `Queue` and `Next` you can check further.
- `AssertRan` and `AssertNotRan` read the runs.

Outside an application, `scheduler.New(mgr, scheduler.WithClock(c))` and
`Tick(ctx, at)` drive a schedule directly.

## The v0.7 form

`queue.Provider.Schedule`, a function returning `[]scheduler.ScheduledJob`,
keeps working beside `Tasks`, and `s.Add` takes the same values inside
`Tasks`, so you can move one entry at a time:

```go
func Register(s *scheduler.Schedule) {
    s.Add(scheduler.ScheduledJob{ID: "weekly-rollup", Schedule: "5 0 * * 1", Job: &jobs.RollWeek{}})
}
```

A `ScheduledJob` is read in the server's local time zone, as it always was,
unless its expression names one with `CRON_TZ=` or its `Location` is set.
`Provider.Schedule` is deprecated and will be removed in v0.9.0.

## Next steps

- [Queue & Background Jobs](/docs/queue/) — the workers that run scheduled
  jobs.
- [Testing](/docs/testing/) — the clock and the fakes.
- [Events](/docs/core-concepts/event-system/) — listening to `TaskFailed`.
