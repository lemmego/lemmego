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
`ActingAs`, a Postgres schema per test, and `Server()`/`Client()` when a test needs a
real connection — `httptest.NewRecorder` cannot be hijacked, so a WebSocket
upgrade fails and an SSE handler blocks forever without them.

## Each test's configuration is its own

Register the settings the way `cmd/app` does:
`apptest.WithSettings(configs.New)`. Every module reads its own variables, so
there is no configuration map to pass. A test that needs a different setting
says so for its own App only:

```go
a := apptest.New(t,
    apptest.WithSettings(configs.New),
    apptest.WithEnv(map[string]string{"APP_ENV": "production"}),        // as if exported
    apptest.Override(func(s *configs.Settings) { s.TestMode = true }), // after every hook
)
```

Never `t.Setenv` or `os.Setenv` a setting: `WithEnv` overlays the environment
for one App without touching the process. An `Override` nothing resolves, and
any configuration problem, fails the test at boot.

To exercise a model hook or a job directly, hand it `a.Ctx()`; it carries the
App, so `configs.From(ctx)` and `app.ConfigFrom(ctx)` work.

## Parallel tests

Route tests can call `t.Parallel()`: each App has its own configuration,
scratch database, cache namespace, mailer and queue, finds project files
through `app.Config.Root` (`a.App().Config().Path("public/...")`), and
migrates for its own dialect rather than `DB_DRIVER`. Pass `c.RequestContext()`
or `a.Ctx()` to the facades — `cache.Tags(ctx, …)`, `cache.NewLock(ctx, …)`,
`mail.Send`, `queue.Dispatch` — never `context.Background()`.

A test stays sequential when it changes something process-wide: `t.Setenv`,
`WithChdir`/`t.Chdir` or a relative path read from the working directory,
`cache.SetGlobal`/`ratelimit.TrustProxies`/`slog.SetDefault`, the migration
registry, a faked clock, or rows shared on one server (`WithScratchLibSQL`).
`WithProjectRoot(dir)` points an App at a fixture project without changing
directory.
