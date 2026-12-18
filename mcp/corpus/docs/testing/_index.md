---
title: Testing
type: docs
prev: docs/cli/
next: docs/deployment/
weight: 161
sidebar:
  open: true
---

`lemmego/apptest` boots a real Lemmego application inside a test and drives it
over HTTP without binding a port. Providers run, middleware installs, routes
mount — so a test exercises the application that ships rather than a
reassembled approximation of it.

```go
func TestAProfileIsPublic(t *testing.T) {
    t.Parallel()
    a := apptest.New(t,
        apptest.WithSettings(configs.New),
        apptest.WithProviders(bootstrap.LoadProviders()...),
        apptest.WithRoutes(bootstrap.LoadRoutes()...),
        apptest.WithHTTPMiddlewares(bootstrap.LoadHTTPMiddlewares()...),
        apptest.WithMiddlewares(bootstrap.LoadMiddlewares()...),
        apptest.WithErrMap(bootstrap.LoadErrMap()),
        apptest.WithScratchDB(),
    )

    a.Get("/@grace").Send().
        AssertStatus(200).
        AssertHeadContains(`<title>Grace Hopper`)
}
```

## Install

```shell
go get lemmego.org/apptest
```

Pass everything `cmd/app` passes. The middleware lists and the error map are
yours, not the framework's, so a test that leaves them out runs without your
CSRF check, your shared Inertia props and your error pages — and passes
against an application that does not ship.

`New` goes through `app.Configure()` and `engine.Handler()` — the same sequence
`Run` performs before it starts listening — and fails the test if the
application cannot boot.

## Options

| Option | Effect |
|---|---|
| `WithSettings(configs.New)` | Your application's settings, as `main` registers them |
| `WithEnv(map)` | Environment variables for this App only |
| `Override(func(*T))` | Change a resolved configuration for this App |
| `WithProviders(...)` | `bootstrap.LoadProviders()...` for the real stack, or a subset to isolate one concern |
| `WithRoutes(...)` | `bootstrap.LoadRoutes()...` |
| `WithMiddlewares(...)` | Application middleware |
| `WithHTTPMiddlewares(...)` | `net/http`-level middleware |
| `WithErrMap(...)` | So a test sees the statuses and pages the application really returns |
| `WithScratchDB()` | A scratch database on your Postgres or MySQL server, migrated, then dropped |
| `WithScratchSQLite()` | A scratch SQLite file, migrated, then removed |
| `WithScratchLibSQL()` | Your libSQL server, migrated and emptied |
| `WithScratchDBNoMigrate()` | For testing the migrator itself |
| `WithStrictSSR()` | A failed server-side render becomes a 500 |
| `WithoutCSRFToken()` | Send unsafe requests with no token, to assert the protection exists |
| `WithSharedCache()` | Opt out of per-App cache isolation, keeping your configured prefix and directory |
| `WithProjectRoot(dir)` | Find the project's files under `dir` rather than beside the nearest `go.mod` |
| `WithChdir()` | Also change the working directory to the project root, for code that opens relative paths itself; keeps the test sequential |

Every module reads its configuration from the environment, so an App booted
with nothing but providers is configured exactly as `cmd/app` would be on
this machine — from `.env.test` when there is one, else `.env`.

## Each test's configuration is its own

A test changes a setting for its own App and nothing else. `WithEnv` sets
environment variables for this App only — the process environment is neither
read for those keys nor written, so two Apps in one test binary each see their
own:

```go
a := apptest.New(t,
    apptest.WithSettings(configs.New),
    apptest.WithEnv(map[string]string{
        "APP_ENV":    "production",
        "TRIAL_DAYS": "30",
    }),
)
```

A key mapped to `""` is unset for this App, whatever the machine exports.

`Override` changes a configuration after the environment and every
`Configure` hook — the last word, for a value that is not an environment
variable:

```go
a := apptest.New(t,
    apptest.Override(func(cfg *app.Config) { cfg.URL = "https://acme.test" }),
    apptest.Override(func(s *configs.Settings) { s.TaskerAdmins = []string{"grace@example.com"} }),
)
```

An override that nothing resolves fails the test at boot, which is how a
misspelled type or a missing provider shows up. Configuration problems fail
the test too, with the same list `config:check` prints.

`a.Ctx()` carries the booted App, as a request's context does, so a fixture
created with it runs model hooks that read this App's configuration through
`configs.From(ctx)` or `app.ConfigFrom(ctx)`. To call a hook or a job's
`Handle` directly, hand it that context. An App with no providers boots in
moments, so it is the simplest way to get one:

```go
a := apptest.New(t,
    apptest.WithSettings(configs.New),
    apptest.WithEnv(map[string]string{"TRIAL_DAYS": "30"}),
)
err := user.BeforeCreate(a.Ctx())
```

## Requests

```go
a.Get("/launchpad")
a.Post("/launch").JSON(map[string]any{"title": "A thing"})
a.Put("/profile").Form(map[string]string{"headline": "Building things"})
a.Patch(path).Raw(body).Header("Content-Type", writer.FormDataContentType())
a.Delete("/launch/x")

a.Get("/feed").Inertia().ActingAs("42").Send()
```

`Raw` is what a multipart upload needs: the boundary is part of the
Content-Type and is generated by `multipart.Writer`, so neither `JSON` nor
`Form` can express one.

Cookies are carried across requests on one `App`, so a login followed by a
page load behaves as a browser would.

## Authenticating a request

```go
a.Get("/settings").ActingAs("42").Send()
```

`ActingAs` sets a header that a middleware installed only by this package
turns into a verified subject via `auth.SetSubject`. Your application's own
`UserLoader` then runs, so the handler receives the same concrete
`*models.User` it would in production — which is what keeps a test of
`auth.UserAs[*models.User]` meaningful.

It is per-request rather than a boot option, because one `App` serves many
requests.

Pass whatever `UserProvider.GetID` returns: a string, even when the column is
an integer.

## CSRF and the Inertia asset version

Both are handled for you, and neither weakens what a test proves.

**CSRF.** The harness presents the token on unsafe requests the way a browser
does, taking it from the host the request goes to — a request sent with
`Host("acme.example.test")` gets the token that host issued, since the
cookie names no domain. The token is session-backed — the middleware compares what the request
presents against what the session holds — so a request can only satisfy it by
having obtained a session first. A route that is not behind the middleware is
still caught.

Use `WithoutCSRFToken()` to assert on the rejection itself. A test that only
ever sends a valid token cannot tell a guarded route from an unguarded one.

{{< callout type="warning" >}}
A native HTML form posted by the browser carries none of this. If a page
submits with `<form method="post">` rather than through Inertia's router, the
harness still passes — it sets the header itself — while the browser is
answered **419**. Assert on the form, not only on the endpoint.
{{< /callout >}}

**The Inertia asset version** is read once per `App` from the application's
own Inertia instance and sent automatically. Inertia answers **409 Conflict**
whenever the version a client sends differs from the server's, and sending
none differs from any non-empty version — so without this, an application that hashes its Vite manifest (the
default) would answer 409 to every Inertia request and the test would assert
against an empty body.

`InertiaVersion(v)` overrides it, for a test deliberately exercising the
mismatch.

An application without the Inertia provider falls back to rendering `/` and
reading the version from the page, which finds none when `/` redirects.

## Assertions

```go
resp := a.Get("/launch/a-thing").Send()

resp.AssertStatus(200).
    AssertHeader("Content-Type", "text/html; charset=utf-8").
    AssertSee("A thing").
    AssertDontSee("draft").
    AssertHeadContains(`<title>A thing`, `"@type":"SoftwareApplication"`).
    AssertServerRendered()

a.Post("/launch").JSON(body).Send().
    AssertStatus(302).
    AssertRedirect("/launch/a-thing").
    AssertCookie("lemmego_session")

a.Get("/api/me").JSON(nil).Send().
    AssertJSONPath("user.handle", "grace").
    AssertJSONPathAbsent("user.password")
```

`AssertHeadContains` looks **only inside `<head>`**. Prefer it to a
whole-body substring check when asserting on metadata: a page that echoes a
query back makes a body-wide check true for almost any string.

`AssertJSONPathAbsent` is for "this field must not be published" — a
leaderboard with no score, a match with no contact details.

`JSONValue(path)` returns the raw value for an assertion this package does not
model.

## A database per test, on Postgres or MySQL

`WithScratchDB()` creates a uniquely named database on the server your
application is already configured to use, points the configuration at it, runs
every migration registered with `migration.GetMigrator`, and drops it when the
test ends. Your tests do not see each other's rows and can run in any order.

**The server comes from your own configuration**, which under a test binary
means `.env.test`. There is no separate environment variable naming a
database, and that is the point: two ways to say which server to use is two
things that can disagree. Point `.env.test` at a Postgres or MySQL you are
running; the scratch database is created beside the one it names.

The migrations come from `migration.GetMigrator`, which your migrations package
fills from its `init`, so a test package imports it as `cmd/app` does:

```go
import _ "example.com/app/internal/migrations"
```

### Migrate once per package

Migrating is nearly all of what a scratch database costs: an application with
sixty migrations spends over a second on them per test against MySQL. Add a
`TestMain` and the package migrates once:

```go
func TestMain(m *testing.M) { os.Exit(apptest.Main(m)) }
```

Every test still has a database of its own. On Postgres each is a copy of a
template migrated once, made with `CREATE DATABASE … TEMPLATE`. MySQL has no
templates, so a database passes from one test to the next: every table emptied
and the rows your migrations inserted put back. `Main` drops the shared
databases when the package's tests are done.

Two things can tell the difference. On MySQL an `AUTO_INCREMENT` counter
carries on from the previous test, so do not expect a first row to have id 1.
And a test that changes the schema itself should use `WithScratchDBNoMigrate`,
which is never shared, as `WithScratchDBAdmin` is not.

`WithScratchDB()` fails when no migration is registered. An empty schema would
otherwise surface far from its cause, as a 503 from the first query a provider
makes. `WithScratchDBAdmin` hands the database to another role for row-level
security, which is Postgres's, so it stays Postgres-only.

You do not need to import a driver for this. [Configuration](/docs/configuration)
explains that your application registers the SQL driver it configured, and
`apptest` is the one exception: it opens `postgres` and `mysql` by name itself,
as the implementation of this helper, so it carries `lib/pq` and
`go-sql-driver/mysql` for you. A harness links into test binaries only, so the
weight costs nobody.

The scratch database is migrated for its own dialect, whatever `DB_DRIVER`
says, so a SQLite test and a Postgres test can run side by side in one
binary.

{{< callout type="warning" >}}
**It fails rather than skipping** when that server is unreachable. Skipping
looks kinder and costs more: a skipped package and a passing one are identical
in the exit code, so the only thing that tells them apart is the clock. A test
that needs a database and has none has not passed.

The habit is still worth keeping for every other `t.Skip` in a suite — if a
package that boots your application finishes in a second, it did nothing.
{{< /callout >}}

A scratch database per test is heavier than a transaction rolled back at the
end, and it is the only approach that tells the truth about a migration, a
trigger, a generated column or a deferred constraint.

`Ctx()` is the test's own context for seeding a fixture or asserting against a
row afterwards. It is cancelled when the test ends, so a query left running by
a failed assertion does not outlive it.

## A cache namespace per test

Every App gets its own cache namespace, so your tests do not read each other's
entries. You rarely have to think about it, and there are two cases where it
helps to know it is happening.

A rate limiter is the clearest one. A limit of five per minute is consumed by
your whole suite rather than by each test, so without isolation the third test
to exercise it gets a `429` it did not earn — and the failure moves around
depending on which tests ran first.

The other is the file cache. Each namespace gets its own directory, and
without isolation those land in your project under `storage/framework/cache`
and stay there. Your App's namespace is a `t.TempDir()` instead, which the
testing package removes when the test ends, so a suite leaves nothing behind.

```go
a := apptest.New(t, apptest.WithProviders(bootstrap.LoadProviders()...))

a.CachePrefix() // the namespace this App's entries live under
a.CacheDir()    // where a file-backed cache keeps them
```

Reach for `WithSharedCache()` when a test is deliberately checking what two
applications see of each other. It leaves both the prefix and the directory
exactly as your configuration set them.

## Server-side rendering in tests

```go
apptest.New(t, …, apptest.WithStrictSSR())
```

A test boot is **lenient by default**: a failed server render degrades to
client rendering instead of answering 500.

That default exists because a test does not control whether a Node renderer is
running — it depends on whether somebody has `npm run dev` open, and in CI
nothing does. Strict mode would make the same assertion pass on one machine
and fail on another, so the suite would report where it ran rather than
whether the code works.

Opt in with `WithStrictSSR()` when you want to assert on rendering, and pair
it with `AssertServerRendered`. It needs a renderer actually running.

A test App also boots with `APP_ENV=production` while `npm run dev` is running.
A deployed application refuses to start when it finds the Vite dev server's
`public/hot` file; a test App does not, because its environment describes the
behaviour under test rather than a deploy.

{{< callout type="info" >}}
**Run your suite both ways.** Moving `public/hot` aside for a full run catches
a test asserting on a string that only exists inside a component: green with a
renderer up, red without one.
{{< /callout >}}

## Testing streams and WebSockets

`Send` drives `httptest.NewRecorder`, which is right for almost every test and
cannot represent two kinds of request:

- **A stream.** `Send` returns when the handler returns, so an endpoint that
  holds its response open never returns at all. The test hangs until the
  binary times out rather than failing.
- **An upgrade.** A recorder does not implement `http.Hijacker`, so a
  WebSocket handshake fails on the hijack rather than on anything the test
  meant to exercise.

```go
server := a.Server()           // a real listener over the same handler
client := a.Client()           // shares the App's cookie jar

request, _ := http.NewRequest("GET", server.URL+"/broadcast/sse?channel=…", nil)
request.Header.Set(apptest.ActingAsHeader, "42")
response, err := client.Do(request)
```

`Server` is idempotent — a helper may ask for it without coordinating with the
test that already did — and it closes when the test ends.

`Client` shares the `App`'s cookie jar, which matters because an `EventSource`
and a browser `WebSocket` cannot set an `Authorization` header — a cookie is
the only credential those endpoints have in production. So a sign-in through
the request builder authenticates a stream opened afterwards.

`Client` does not follow redirects: a stream endpoint answering 302 is a
failure the test should see.

## Password hashing is cheap in tests

A test binary that imports `apptest` hashes passwords at bcrypt's minimum cost,
4: before any test runs, apptest sets `BCRYPT_ROUNDS=4` if nothing else has.
At the production cost of 10 a hash takes tens of milliseconds, and a route
suite that signs somebody up in every test spent most of its time there — the
same reason Laravel's `phpunit.xml` sets `BCRYPT_ROUNDS` to 4.

The shell, `.env.test`, and `.env` when there is no `.env.test` all win over
it, so a `BCRYPT_ROUNDS` line in `.env` puts the slow cost back into your
tests. Leave it out of `.env`, or set it in `.env.test`:

```ini
# .env.test
BCRYPT_ROUNDS=4
```

Verifying a password is unaffected: a bcrypt hash records the cost it was made
at, so a fixture hashed at 4 and a production hash at 12 both verify. See
[Hashing passwords](/docs/security/authentication#hashing-passwords).

## Escape hatches

```go
a.Services().Get[*orm.DB]()   // a service, as a handler's c.Services() reads it
a.App()                       // the booted app.App
a.Handler()                   // the http.Handler, to drive it directly
```

`a.Services()` is the container a handler sees, so a fixture is written the
way the code under test reads it:

```go
db := a.Services().Get[*orm.DB]()
if _, err := db.Model[models.Post]().Create(a.Ctx(), &post); err != nil {
    t.Fatal(err)
}
```

It is not `a.Get[T]()`, because `a.Get(path)` starts a GET request.

## Running tests in parallel

Route tests can call `t.Parallel()`. Every App has its own configuration,
scratch database, cache namespace, mailer and queue, and finds the project's
files through `app.Config.Root` rather than the working directory, so two Apps
side by side do not see each other.

The package-level functions — `cache.Put`, `cache.Tags(ctx, …)`,
`cache.NewLock(ctx, …)`, `mail.Send`, `queue.Dispatch`, `notify.Send`,
`i18n.FromContext`, `observe.RecorderFor` — use the application on the context
you give them. Pass `c.RequestContext()` in a handler and `a.Ctx()` in a test.
A goroutine that outlives the request keeps the application with
`context.WithoutCancel(ctx)` rather than starting from
`context.Background()`.

Some state is one per process, and a test that changes it stays sequential:

- the process environment — `t.Setenv` and `os.Setenv`; use `WithEnv`;
- the working directory — `WithChdir`, `t.Chdir`, or code opening a relative
  path;
- a process-wide default the test installs itself: `cache.SetGlobal`,
  `tasker.SetGlobal`, `mail.SetGlobal`, `ratelimit.TrustProxies`,
  `slog.SetDefault`, the migration registry;
- the clock, if the test fakes it;
- rows shared on one server — `WithScratchLibSQL` empties the server it is
  given, and so does a fixed database name or an external service.

A call whose context carries no application — `context.Background()`, or
`gpa.MustGet` — reaches whichever App filled the process default first, so it
is not parallel-safe either. `BCRYPT_ROUNDS`, the `.env` file that was loaded,
and `APP_KEY` encryption are read once per process.

## Limitations

No HTTP recording, no snapshot testing. Model factories belong next to your
models rather than here.

## Running a suite

```shell
go test ./...
GOWORK=off go test ./...   # as a published module would resolve it
```

## Next steps

- [Inertia](/docs/frontend/inertia#testing) — asserting on props rather than
  on rendered HTML.
- [Migrations](/docs/migrations/running-migrations) — what `WithScratchDB()`
  runs against the scratch database.
