## When to use this skill

When writing or debugging tests in a Lemmego project.

## The failure this project keeps hitting

**A suite that skips is indistinguishable from one that passes in the exit
code.** `apptest.WithScratchDB()` fails rather than skipping for exactly that
reason, so an unreachable database is now loud — but the lesson generalises to
every `t.Skip` in a suite.

The giveaway is the runtime. If a package that boots the application finishes in
a second, it did nothing. Check with `go test -v` and look for `--- SKIP`.

The server comes from `.env.test`, not from an environment variable. Two ways
to name a database is two things that can disagree, and they did: the old
`APPTEST_POSTGRES_DSN` supplied host, user, password and port but not options,
so a managed URL's `sslmode=require` survived into a local server and every
test panicked.

A test binary importing apptest hashes passwords at bcrypt cost 4: apptest
sets `BCRYPT_ROUNDS=4` when nothing has. A `BCRYPT_ROUNDS` line in `.env` is
read by tests when there is no `.env.test`, and puts the slow cost back. If
`utils.Bcrypt` dominates a profile, check that variable first.

## Verify the probe, not just the test

A new test is not trusted until it has been seen to fail:

1. Revert the code the test protects.
2. **Confirm the revert actually applied** — grep for it. A no-op patch reads
   exactly like a vacuous test.
3. Watch the test fail.
4. Restore, and re-run.

Real examples from this project: a test passed by asserting two identical
redirects were identical; another exercised a helper that predated the feature;
a third went through a code path that forced the value it was asserting on.

## Asserting on rendered output

Read the Inertia props rather than grepping the HTML. A page echoes its own
query back, so a substring check against the body is true for any query whose
text appears in a result. React also inserts `<!-- -->` between static text and an
interpolated value, so `Continue with GitHub` is emitted as
`Continue with <!-- -->GitHub` and a naive match fails.

## What the harness gives you

A real boot with every provider, a request builder, Inertia assertions,
`ActingAs`, database assertions, factories, a Postgres schema per test, and `Server()`/`Client()` when a test needs a
real connection — `httptest.NewRecorder` cannot be hijacked, so a WebSocket
upgrade fails and an SSE handler blocks forever without them.

## Boot the application in one line

`a := testapp.New(t)` boots `bootstrap.App()` — the `app.Bundle` `cmd/app`
runs with `app.Run` — on a scratch database (`internal/testapp` wraps
`apptest.WithBundle(bootstrap.App())` and the scratch option). Do not
reassemble the stack with `WithProviders(bootstrap.LoadProviders()...)` and
friends in new tests: a list that leaves out the middleware or the error map
tests an application that does not ship. A project generated before v0.8.0
may have no `bootstrap/app.go` yet; adding it is the fix, not a longer list.

## Each test's configuration is its own

Every module reads its own variables, so there is no configuration map to
pass. A test that needs a different setting says so for its own App only,
with options after the bundle:

```go
a := testapp.New(t,
    apptest.WithEnv(map[string]string{"APP_ENV": "production"}),        // as if exported
    apptest.Override(func(s *configs.Settings) { s.TestMode = true }), // after every hook
)
```

Never `t.Setenv` or `os.Setenv` a setting: `WithEnv` overlays the environment
for one App without touching the process. An `Override` nothing resolves, and
any configuration problem, fails the test at boot.

To exercise a model hook or a job directly, hand it `a.Ctx()`; it carries the
App, so `configs.From(ctx)` and `app.ConfigFrom(ctx)` work.

## Data: factories, not insert helpers

Make rows with the factories in `internal/factories`, never a hand-written
insert per test package:

```go
user := a.Create(factories.User)                       // saved; user.ID filled in
posts := a.CreateMany(3, factories.Post, factories.Draft,
    factory.For(&user, func(p *models.Post, u *models.User) { p.UserID = u.ID }))
unsaved := a.Make(factories.Post)                       // no database
```

`lemmego gen factory <Model>` scaffolds one (once; the file is yours). States
are `factory.Set`, `Sequence`, `For` (existing parent), `ForNew` (parent made
first), `Has` (children after), `After`; relations are always an explicit link
function. Values come from `a.Faker()`, seeded from the test's name — the
same data every run, so goldens stay stable; `apptest.WithSeed(n)` reproduces
another seed. `Past()`/`Future()` count from the App's clock: freeze it or
use `f.Time(from, to)` for anything a golden holds. Use `f.Unique().Email()` for
a column with a unique index. Rows save through the connector's persister
(ORM, GORM or Bun); with the ORM they join an `orm.Transaction` the test
opened.

## Signing in and asserting the database

`a.ActingAs(user)` signs every later request in: the model's id is read
through the application's `auth.Users` (`ormauth` reads the primary key — no
`GetID` method needed), and the handler gets the user from `ByID`, as in
production. `a.Get(...).ActingAs(other)` for one request, `ActingAs(nil)` as
a guest. `ActingAs` skips the sign-in; to test the login itself, post to it —
cookies stay on the App. `a.RestartBrowser()` drops the session and `jwt`
cookies and keeps `remember_token`, which is how a remember-me test proves
the next request signs back in (and, after logout, does not);
`a.ForgetCookies(names...)` drops specific ones. Assert what a request left behind with
`a.AssertDatabaseHas("posts", map[string]any{"title": "Hi"})`,
`AssertDatabaseMissing`, `AssertDatabaseCount(table, n, where)`,
`AssertSoftDeleted` — `nil` matches NULL, `apptest.NotNull` any value. They
see committed rows only.

## Time: freeze the App's clock, never sleep

`now := a.FreezeTime()` (or `a.FreezeTime(at)`) stops this App's clock;
`a.Travel(25 * time.Hour)` and `a.TravelTo(at)` move it; all are put back at
the test's end, and each App has its own clock, so parallel tests are safe.
It reaches the ORM's and GORM's timestamps, signed links, rate-limit windows,
memory/file session and cache expiry, the Faker, the queue fake and the
scheduler (which tasks are due). Your code
reads it with `c.Now()` / `app.Now(ctx)` — a model or service calling
`time.Now()` directly will not freeze, so a test asserting an exact stamp
fails; fix the code, not the test. Redis/database expiry, real queue workers,
JWT and OAuth2 tokens still read the system clock.

A scheduled task is tested by travelling the clock, not by waiting for it:

    q := queuetest.Fake(a)
    scheduletest.AssertScheduled[*jobs.Prune](a, "daily at 03:00") // or "0 3 * * *"
    a.FreezeTime(time.Date(2026, 12, 25, 2, 59, 0, 0, time.UTC))
    scheduletest.AssertNotRan(t, scheduletest.RunDue(a), "jobs.Prune")
    a.Travel(time.Minute)
    scheduletest.AssertRan(t, scheduletest.RunDue(a), "jobs.Prune")
    q.AssertPushed[*jobs.Prune]()

`RunDue` (lemmego.org/tasker/scheduler/scheduletest) runs the current
minute's tasks and returns when they have finished; a job's run is its
dispatch, so pair it with the queue fake. Fluent tasks are in UTC unless
they name a zone, so freeze the clock in UTC.

## Fakes: assert what was queued, mailed, notified, dispatched, broadcast and stored

    q := queuetest.Fake(a)        // lemmego.org/tasker/queue/queuetest
    mails := mailtest.Fake(a)     // lemmego.org/mail/mailtest
    sent := notifytest.Fake(a)    // lemmego.org/notify/notifytest
    ev := eventtest.Fake(a)       // lemmego.org/event/eventtest
    bc := broadcasttest.Fake(a)   // lemmego.org/broadcast/broadcasttest
    disk := storagetest.Fake(a, "public") // lemmego.org/fs/storagetest

    q.AssertPushed[*jobs.X](func(j *jobs.X) bool { return j.ID == 1 })
    mails.AssertSent[*mailables.Welcome]()
    msg := mails.AssertSentTo("ada@example.com")
    sent.AssertSentTo[notifications.Y](user)
    ev.AssertDispatched[events.UserRegistered](func(e events.UserRegistered) bool { return e.Email == "ada@example.com" })
    bc.AssertBroadcast[events.PostUpdated](broadcast.Private("post", "1")) // "" for any channel
    disk.AssertExists("avatars/42.png") // also AssertMissing, AssertCount(dir, n), AssertEmpty

They swap in where the real thing plugs in (the queue driver, the mailer, the
notifier) for one App and restore it at the end; nothing in the code under
test changes. The type parameter is what is matched — name the exact type
the code dispatches (`*jobs.X`, not `jobs.X`). Also: `AssertPushedOn`,
`AssertPushedTimes`, `AssertNotPushed`, `AssertNothingPushed`,
`q.RunPushed()` (run them now, as a worker would; jobs must be registered);
`AssertQueued`, `AssertNotSent`, `AssertNothingSent`; `AssertSentOn(to,
channel)`, `AssertNotSentTo`, `AssertSentTimes`; `AssertCount` on all three;
`WithT(t)` to report to a subtest. The App needs the provider (queue, mail,
notify) or the fake fails the test. The event fake keeps every listener from
running (queued ones too) unless you pass `eventtest.Only[E]()` (fake only E)
or `eventtest.Except[E]()` (let E run); it has `AssertDispatchedTimes`,
`AssertNotDispatched`, `AssertNothingDispatched`, `Events[E]()`. It records
typed events only, not the deprecated string ones — and with it installed an
event that broadcasts itself is not broadcast either (no listener runs, the
broadcast included); use `eventtest.Except[E]()` to let it through to
`broadcasttest`. The broadcast fake records every publish one per channel
(after the commit for a self-broadcasting event, never on rollback) and has
`AssertBroadcastTimes`, `AssertNotBroadcast`, `AssertNothingBroadcast`,
`Broadcasts()`. The storage fake is an
in-memory disk behind the named one (c.Store, c.Disk, fs.Use, media all write
to it); its URLs are deterministic (`https://storage.test/<disk>/<path>`,
temporary ones with `?expires=` from the app clock, `disk.Expired(link)`).
Send an upload with `a.Post(path).File("avatar", "me.png", data)` — and
`Field(name, value)` for the other form values — rather than building a
multipart body by hand.

## Parallel tests

Route tests can call `t.Parallel()`: each App has its own configuration,
scratch database, cache namespace, mailer, queue and clock, finds project files
through `app.Config.Root` (`a.App().Config().Path("public/...")`), and
migrates for its own dialect rather than `DB_DRIVER`. Pass `c`
or `a.Ctx()` to the facades — `cache.Tags(ctx, …)`, `cache.NewLock(ctx, …)`,
`mail.Send`, `queue.Dispatch` — never `context.Background()`.

A test stays sequential when it changes something process-wide: `t.Setenv`,
`WithChdir`/`t.Chdir` or a relative path read from the working directory,
`cache.SetGlobal`/`ratelimit.TrustProxies`/`slog.SetDefault`, the migration
registry, `time.Local`, or rows shared on one server (`WithScratchLibSQL`).
`WithProjectRoot(dir)` points an App at a fixture project without changing
directory.
