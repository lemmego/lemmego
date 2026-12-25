# scheduler

Recurring tasks for a Lemmego application: queued jobs, console commands and
closures, each on a frequency, declared once at boot.

```go
// internal/schedule/schedule.go — passed as &queue.Provider{Tasks: schedule.Register}
func Register(s *scheduler.Schedule) {
    s.Job[*jobs.PruneDrafts]().DailyAt("03:00").Timezone("Europe/Paris")
    s.Job(&jobs.Report{Kind: "weekly"}).WeeklyOn(time.Monday, "08:00")
    s.Command("posts:prune", "--days=30").Hourly().WithoutOverlapping()
    s.Call("refresh-sitemap", refreshSitemap).EveryFifteenMinutes().OnOneRunner()
    s.Job[*jobs.SyncInvoices]().Cron("*/5 * * * *")
}
```

- **Jobs** are dispatched onto the queue; **commands** (a fresh copy built
  with `app.LookupCommand`) and **closures** run in the scheduler's process,
  each firing on its own goroutine, unless `OnQueue` sends them to a worker as
  a `CommandJob` or `CallJob`.
- **Frequencies** set fields of a cron expression and compose
  (`DailyAt("08:00").Weekdays()` is `0 8 * * 1-5`); `Cron` is the escape
  hatch. **Conditions**: `Between`, `UnlessBetween`, `When`, `Skip`,
  `Environments`.
- **Time zones**: UTC unless `Timezone`; a `ScheduledJob` (`s.Add`) keeps
  `time.Local`. Across daylight saving a fixed-time task runs once when the
  clock goes back and at the end of the gap when it goes forward.
- **Locks** go through a `Locker` — the queue's driver by default:
  `WithoutOverlapping` (one per task; a queued job holds it until a worker
  finishes it, via `tasker.ReleaseLockWhenDone`, or until it is cancelled or
  reaped at its last attempt) and `OnOneRunner` (one per firing, for several
  schedulers; the SQL drivers delete expired locks, so a scheduler that dies
  leaves none behind).
- **Hooks** `Before`, `After`, `OnSuccess`, `OnFailure`; `Observe` listeners;
  typed events `TaskFinished`, `TaskFailed`, `TaskSkipped`.
- **The clock** is the application's (`WithClock`), read once a second: a
  test travels it and calls `Tick(ctx, at)` or `RunDue(ctx)` —
  `scheduletest.RunDue(a)` and `scheduletest.AssertScheduled[J](a, "daily at
  03:00")` in an application test.

A due check is a few bit tests on robfig/cron's parsed fields against the
minute's wall clock: no search, no reflection, no allocation (six tasks in
about 420 ns, once a minute). Mistakes — `"25:00"`, an unknown zone, two
tasks with one name — are collected and fail boot together.

Commands (from the queue provider): `schedule:work` (alias
`tasker:schedule`), `schedule:list`, `schedule:run`, `schedule:run-once`
(alias `tasker:run`).

Documentation: https://lemmego.github.io/docs/scheduling/
