---
title: Testing
type: docs
prev: docs/cli/
next: docs/deployment/
weight: 171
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
    a := testapp.New(t)
    grace := a.Create(factories.User, factory.Set(func(u *models.User) { u.Name = "Grace Hopper" }))

    a.Get(a.Route("profiles.show", grace.ID)).Send().
        AssertStatus(200).
        AssertHeadContains(`<title>Grace Hopper`)
}
```

## Install

```shell
go get lemmego.org/apptest
```

## Boot the application in one line

A project describes itself once, in `bootstrap/app.go`: an `app.Bundle` of
its settings, providers, routes, middleware, commands and event listeners.
`cmd/app` runs it, and every test boots the same value, so the application
under test is the application that ships:

```go
// bootstrap/app.go
func App() app.Bundle {
    return app.Bundle{
        Options:         []app.OptFunc{app.WithSettings(configs.New)},
        Providers:       LoadProviders(),
        Routes:          LoadRoutes(),
        Middlewares:     LoadMiddlewares(),
        HTTPMiddlewares: LoadHTTPMiddlewares(),
        Commands:        LoadCommands(),
        Listeners:       listeners.Register,
    }
}

// cmd/app/main.go
func main() { app.Run(bootstrap.App()) }
```

`apptest.WithBundle(bootstrap.App())` boots it in a test. A new project wraps
that once, with its scratch database, in `internal/testapp`:

```go
// internal/testapp/testapp.go (scaffolded)
func New(t *testing.T, opts ...apptest.Option) *apptest.App {
    t.Helper()
    return apptest.New(t, append([]apptest.Option{
        apptest.WithBundle(bootstrap.App()),
        apptest.WithScratchDB(), // or WithScratchSQLite / WithScratchLibSQL
    }, opts...)...)
}
```

So a full-stack test starts with `a := testapp.New(t)`. Options passed to it
apply after the bundle and override it for that test alone —
`testapp.New(t, apptest.WithEnv(...))`, `apptest.Override(...)`, an extra
`apptest.WithProviders(...)`. The bundle's commands are left out; a test has
no use for them.

A project generated before v0.8.0 can keep passing each option to
`apptest.New` (the table below), or add `bootstrap/app.go` and
`internal/testapp` as above. Either way, pass everything `cmd/app` passes: the
middleware lists and any error map are yours, not the framework's, so a test
that leaves them out runs without your CSRF check, your shared Inertia props
and your own error answers — and passes against an application that does not
ship.

`New` goes through `app.Configure()` and `engine.Handler()` — the same sequence
`Run` performs before it starts listening — and fails the test if the
application cannot boot.

## Options

| Option | Effect |
|---|---|
| `WithBundle(bootstrap.App())` | The whole application `cmd/app` runs: its options, providers, routes, middleware, listeners and any error map |
| `WithSettings(configs.New)` | Your application's settings, as `main` registers them |
| `WithEnv(map)` | Environment variables for this App only |
| `Override(func(*T))` | Change a resolved configuration for this App |
| `WithProviders(...)` | `bootstrap.LoadProviders()...` for the real stack, or a subset to isolate one concern |
| `WithRoutes(...)` | `bootstrap.LoadRoutes()...` |
| `WithMiddlewares(...)` | Application middleware |
| `WithHTTPMiddlewares(...)` | `net/http`-level middleware |
| `WithErrMap(...)` | Your own error answers, if you have an error map, so a test sees what the application really returns |
| `WithScratchDB()` | A scratch database on your Postgres or MySQL server, migrated, then dropped |
| `WithScratchSQLite()` | A scratch SQLite file, migrated, then removed |
| `WithScratchLibSQL()` | Your libSQL server, migrated and emptied |
| `WithScratchDBNoMigrate()` | For testing the migrator itself |
| `WithStrictSSR()` | A failed server-side render becomes a 500 |
| `WithoutCSRFToken()` | Send unsafe requests with no token, to assert the protection exists |
| `WithSharedCache()` | Opt out of per-App cache isolation, keeping your configured prefix and directory |
| `WithProjectRoot(dir)` | Find the project's files under `dir` rather than beside the nearest `go.mod` |
| `WithChdir()` | Also change the working directory to the project root, for code that opens relative paths itself; keeps the test sequential |
| `WithSeed(n)` | Seed this App's Faker with `n` instead of the hash of the test's name |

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
a.Post("/avatar").File("avatar", "me.png", png).Field("caption", "Me")
a.Patch(path).Raw(body).Header("Content-Type", contentType)
a.Delete("/launch/x")

a.Get("/feed").Inertia().ActingAs("42").Send()
```

`File` and `Field` build a `multipart/form-data` body — the file under its form
field with the client's filename, and the form's other values — with its
boundary in the Content-Type. `Raw` sends bytes you built yourself.

Cookies are carried across requests on one `App`, so a login followed by a
page load behaves as a browser would.

## Authenticating a request

Sign a user in for every request the App sends from then on:

```go
user := a.Create(factories.User)
a.ActingAs(user)
a.Get(a.Route("api.me")).Send().AssertStatus(200).AssertJSONPath("user.email", user.Email)
```

or for one request:

```go
a.Get("/settings").ActingAs(user).Send()
a.Get("/settings").ActingAs("42").Send()   // by id
a.Get("/settings").ActingAs(nil).Send()    // as a guest, whatever a.ActingAs set
```

`ActingAs` takes the user or its id — a string or an integer.
`a.ActingAs(nil)` goes back to sending requests as a guest.

The id of a model is read the way your application reads it: through the
`Users` you gave the auth provider. With `ormauth.Users[models.User]()` that
is the model's primary key, whatever its type. Otherwise `ActingAs` takes an
`auth.Account`'s `ID`, then a `GetID() string` method, then an `ID` field.

It sets a header that a middleware installed only by this package turns into
a verified subject via `auth.SetSubject`. Your application's own `Users` then
resolves it with `ByID`, so the handler receives the same concrete
`*models.User` it would in production — which is what keeps a test of
`auth.UserAs[*models.User]` meaningful. It works whether the application
signs people in with a session or with a token, and a guest asking for JSON
is answered 401 rather than redirected to the login page.

### Signing in for real, and restarting the browser

`ActingAs` skips the sign-in. To test the sign-in itself, post to your login
route: cookies are kept on the App, so the next request is signed in as a
browser's would be.

`a.RestartBrowser()` drops the cookies a browser forgets when it restarts —
the session cookie and the `jwt` cookie — and keeps the rest, the
remember-me cookie among them. That is how you test "Remember me":

```go
func TestRememberMeSurvivesABrowserRestart(t *testing.T) {
    a := testapp.New(t)
    user := a.Create(factories.User)

    a.Post("/api/login").
        JSON(map[string]any{"email": user.Email, "password": "password", "remember": true}).
        Send().AssertStatus(200).AssertCookie(auth.RememberCookie)

    a.RestartBrowser()
    a.Get(a.Route("api.me")).Send().AssertStatus(200) // signed back in by the token

    a.Post(a.Route("api.logout")).Send().AssertCookieExpired(auth.RememberCookie)
    a.RestartBrowser()
    a.Get(a.Route("api.me")).Header("Accept", "application/json").Send().AssertStatus(401)
}
```

`a.ForgetCookies("name", ...)` drops the cookies you name, for anything
narrower. Both forget the cookies on every host the App has talked to — its
own and each one you sent a request to with `.Host(…)` — so an application
with a console and a portal on two hosts restarts as one browser would. A token's 30-day lifetime is judged by the App's clock, so
`a.Travel(31 * 24 * time.Hour)` before a request shows it expiring; see
[Time](#time).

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

## Database assertions

Assert on what a request left in the database:

```go
a.Post(a.Route("posts.store")).JSON(body).Send().AssertStatus(302)

a.AssertDatabaseHas("posts", map[string]any{"title": "Hello", "user_id": user.ID})
a.AssertDatabaseMissing("posts", map[string]any{"title": "Draft"})
a.AssertDatabaseCount("posts", 1, nil)                                 // the whole table
a.AssertDatabaseCount("posts", 0, map[string]any{"published_at": nil}) // nil matches NULL
a.AssertDatabaseHas("posts", map[string]any{"published_at": apptest.NotNull})
a.AssertSoftDeleted("comments", map[string]any{"id": comment.ID})     // deleted_at set
a.AssertNotSoftDeleted("comments", map[string]any{"id": kept.ID})
```

Each condition is a column and the value it must hold: `nil` for NULL,
`apptest.NotNull` for any value. A failed `AssertDatabaseHas` prints the
first rows the table does hold in those columns, so you can see how close
the data came.

The assertions read the App's own database — its scratch database — on its
connection, so they see what requests and factories have committed. They go
through the ORM whichever connector the application uses: with GORM or Bun,
over the same pool. `AssertSoftDeleted` assumes the column is `deleted_at`;
for another name, use `AssertDatabaseHas` with `apptest.NotNull`.

## Factories

A **factory** makes values of one model for tests, from one definition. A
project keeps them in `internal/factories`, as package-level variables:

```go
// internal/factories/post.go
var Post = factory.New(func(f *fake.Faker) models.Post {
    return models.Post{Title: f.Sentence(4), Body: f.Paragraph(), Published: true}
})

var Draft = factory.Set(func(p *models.Post) { p.Published = false })
```

The function is called once for each value, with the test's
[Faker](#fake-data), so nothing is shared between rows. A **state** such as
`Draft` changes each value after the definition; pass states after the
factory, and later ones win:

```go
post := a.Create(factories.Post)                      // saved; post.ID is filled in
drafts := a.CreateMany(3, factories.Post, factories.Draft)
unsaved := a.Make(factories.Post)                      // never touches the database
three := a.MakeMany(3, factories.Post)
```

`Create` saves through the application's database connector and returns the
value as saved, its generated key filled in; a failure fails the test.
`Make` saves nothing. `With` derives a factory with states of its own and
leaves the original unchanged:

```go
var Drafts = factories.Post.With(factories.Draft)
```

| State | What it does |
|---|---|
| `factory.Set(func(*T))` | Changes each value |
| `factory.Sequence(func(*T, n int))` | Numbers the values 1, 2, 3 … across the test, so two `Create`s never reuse a number |
| `factory.For(&parent, link)` | Links each value to an existing row |
| `factory.ForNew(parentFactory, link, states...)` | Makes a parent for each value first — created when the value is created, made when it is only made |
| `factory.Has(n, childFactory, link, states...)` | Creates `n` children once each value is created |
| `factory.After(func(ctx, *T) error)` | Runs once each value is saved; not for `Make` |

### Relations are linked by a function you write

The link says which field holds the key, so nothing guesses it from names:

```go
author := a.Create(factories.User)
posts := a.CreateMany(3, factories.Post,
    factory.For(&author, func(p *models.Post, u *models.User) { p.UserID = u.ID }))

post := a.Create(factories.Post,
    factory.ForNew(factories.User, func(p *models.Post, u *models.User) { p.UserID = u.ID }))

user := a.Create(factories.User,
    factory.Has(2, factories.Post, func(p *models.Post, u *models.User) { p.UserID = u.ID }))
```

Give a link a name when it is used often:

```go
func ByAuthor(u *models.User) factory.State[models.Post] {
    return factory.For(u, func(p *models.Post, u *models.User) { p.UserID = u.ID })
}
```

### Scaffolding a factory

`lemmego gen factory Post` writes `internal/factories/post.go` once, reading
`models.Post` and giving each field a fake value by its name and type: an
email a unique email, a name a name, a title a sentence, a body a paragraph,
numbers, booleans and times. It leaves out the primary key, the timestamps
and relations, and writes a comment showing `factory.For` beside a foreign
key. The file is yours afterwards; a second run refuses to overwrite it. A
new project with authentication already has `factories.User`.

### Where rows are saved

A factory saves through a `factory.Persister`, which the application's
database connector registers at boot:

- **The Lemmego ORM** saves with `orm.Create`, in the transaction or on the
  connection the context carries — so rows a factory creates inside
  `orm.Transaction` roll back with it.
- **GORM** saves with `Create`, and **Bun** with `NewInsert`. Both run the
  model's `BeforeCreate(ctx)` and `AfterCreate(ctx)` hooks around the insert,
  as the scaffolded repositories do, so a factory's user is hashed and
  stamped like a registered one.

A store of your own needs a few lines. Register it from a provider, before
the connector's, or pass it for one block:

```go
type persister struct{ db *sqlx.DB }

func (p persister) Persist(ctx context.Context, value any) error {
    return insert(ctx, p.db, value) // value is a pointer to the model
}

// in a provider's Provide:
_, err := factory.Register(c, persister{db})

// or around some calls:
ctx := factory.WithPersister(a.Ctx(), persister{db})
post, err := factory.Create(ctx, a.Faker(), factories.Post)
```

### Outside a test

`factory.Make`, `MakeMany`, `Create` and `CreateMany` take the Faker and, to
save, a context themselves — for a seeder or a command:

```go
f := fake.New(1)
users, err := factory.CreateMany(ctx, f, 50, factories.User)
```

## Fake data

`lemmego.org/fake` makes plausible values deterministically. Each App has a
Faker seeded from the hash of the test's name, so a test makes the same
values on every run and every machine, and a golden file written from them
stays byte-identical. `a.Faker()` returns it; `apptest.WithSeed(n)` seeds it
with `n` instead, to reproduce values a failure printed — `Create` failures
print the seed.

| Method | Example |
|---|---|
| `Name()`, `FirstName()`, `LastName()` | `Grace Hopper` |
| `Email()` | `grace.hopper@example.org` — always at a domain reserved for examples, which never delivers |
| `Username()` | `grace_hopper` |
| `Phone()` | `+1 555-0142-1234`, in the range set aside for fiction |
| `Company()`, `URL()` | `Harbor Labs`, `https://example.com/amber-river` |
| `Word()`, `Words(n)`, `Sentence(n)`, `Paragraph()`, `Slug(n)` | `meadow`, …, `Amber river stone.` |
| `Int(min, max)`, `Int64(min, max)`, `Float64(min, max)`, `Bool()`, `Digits(n)` | |
| `Pick(items...)` | One of the items |
| `UUID()` | A version 4 UUID, drawn from the seed |
| `Time(from, to)` | An instant in the range, depending only on the seed |
| `Past()`, `Future()` | Up to a year either side of now by the App's clock — freeze it (`a.FreezeTime`) or use `Time` for a value a golden file holds |

`f.Unique()` hands out each value once per Faker — `f.Unique().Email()`,
`Username()`, `Name()`, `Word()`, `Slug(n)`, `Digits(n)` — for a column with
a unique index. It never fails: after a few repeats it numbers the value.
`Sequence(key)` counts 1, 2, 3 … per key, and is what `factory.Sequence`
uses. `fake.New(seed)` makes a Faker anywhere else.

## Time

Every application has a clock, and the framework reads it wherever time
decides what happens. `a.FreezeTime` stops this App's clock, `a.Travel` and
`a.TravelTo` move it, and it is put back when the test ends:

```go
func TestAnInviteExpiresAfterADay(t *testing.T) {
    t.Parallel()
    a := testapp.New(t)
    now := a.FreezeTime() // now, to the microsecond; or a.FreezeTime(at)

    a.Post("/invites").ActingAs(owner).JSON(in).Send().AssertStatus(201)
    a.AssertDatabaseHas("invites", map[string]any{"created_at": now})
    link := lastInviteLink(t, a)

    a.Travel(25 * time.Hour)
    a.Get(link).Send().AssertStatus(403)
}
```

Each App has its own clock, so freezing it never reaches a test running
beside this one. `a.Now()` reads it — what a handler's `c.Now()` would say at
that moment. `a.Clock()` is the `*clock.Clock` itself — `Freeze`,
`TravelTo`, `Travel`, `Resume`, `Reset`, and `Save`/`Restore` of its state.
Your own code reads it with `c.Now()` in a handler and `app.Now(ctx)`
anywhere with a context; outside a test both are `time.Now()`, at the cost of
one atomic load.

What reads the clock:

| | |
|---|---|
| The ORM | `CreatedAt`, `UpdatedAt` and `DeletedAt` on create, update and soft delete (`orm.WithClock`; the connector passes the App's) |
| GORM | `CreatedAt`/`UpdatedAt` (the connector points `NowFunc` at it). The scaffolded GORM and Bun user models stamp `app.Now(ctx)` |
| Signed links | `signedurl.Route` signs and the middleware verifies by it |
| Rate limits | the window a hit falls in, so `Retry-After` is exact |
| Sessions | expiry in the memory and file stores |
| Cache | TTLs in the memory and file stores |
| Queue fake | when each pushed job is due |
| The scheduler | which tasks are due: travel the clock and run them with `scheduletest.RunDue(a)` ([Task Scheduling](/docs/scheduling/#testing)) |
| Faker | `Past()` and `Future()` |

Redis and database stores expire entries on the server, and real queue
workers schedule by the system clock, which their database also reads; JWT
and OAuth2 token expiry read the system clock too.

## Fakes

A fake swaps in where the real thing plugs in — the queue's driver, the
mailer, the notifier, the event listeners — for one App, and puts the real one back when the test
ends. Nothing in your code changes: `queue.Dispatch`, `mail.Send` and
`notify.Send` and `event.Dispatch` reach the fake through the context as they reach the real
thing. Assertions are generic methods: the type you name is what is matched.

### Queue

```go
q := queuetest.Fake(a) // lemmego.org/tasker/queue/queuetest

a.Post("/posts").ActingAs(author).JSON(in).Send().AssertStatus(201)

job := q.AssertPushed[*jobs.NotifyFollowers](func(j *jobs.NotifyFollowers) bool { return j.PostID == 1 })
q.AssertPushedOn[*jobs.Reindex]("search")
q.AssertPushedTimes[*jobs.NotifyFollowers](1)
q.AssertNotPushed[*jobs.SendDigest]()
q.AssertCount(2) // or q.AssertNothingPushed()
```

Jobs are recorded, not run, and each assertion decodes the payload into the
type you name — so a job that does not survive the trip through JSON fails
here rather than on a worker. `q.Pushed()` lists every row with its delay and
when it is due by the App's clock. `q.RunPushed()` runs what was pushed on the
spot, as a worker would — registry, middleware, hooks, the App on the context
— including jobs those jobs dispatch, and returns the first error. The App
needs the queue provider.

### Mail

```go
mails := mailtest.Fake(a) // lemmego.org/mail/mailtest

a.Post("/register").JSON(in).Send().AssertStatus(201)

mails.AssertSent[*mailables.Welcome](func(m *mailables.Welcome) bool { return m.Name == "Ada" })
mails.AssertQueued[*mailables.Receipt]() // queued with mail.Queue
mails.AssertNotSent[*mailables.PasswordReset]()
msg := mails.AssertSentTo("ada@example.com")
// msg.Subject, msg.HTML, msg.Text, msg.Attachments
```

Messages are built as they would be — rendered, the sender and a Message-ID
applied, validated — so a template error still fails the request. Queued mail
counts as sent for `AssertSent`; `AssertQueued` asks for queued only.
`AssertNothingSent`, `AssertCount`, `Mailables[M]()`, `Messages()` and
`To(addr)` complete it. `mailtest.Recorder`, a transport that records, stays
for checks at the transport level.

### Notifications

```go
sent := notifytest.Fake(a) // lemmego.org/notify/notifytest

a.Post("/posts/1/comments").ActingAs(reader).JSON(in).Send().AssertStatus(201)

sent.AssertSentTo[notifications.NewComment](author)
sent.AssertSentOn[notifications.NewComment](author, database.Name)
sent.AssertNotSentTo[notifications.NewComment](reader)
sent.AssertSentTimes[notifications.NewComment](1)
sent.AssertCount(1) // or sent.AssertNothingSent()
```

Every channel is recorded — the database channel too, so no row is written —
one entry per recipient with the channels its `Via` named. A recipient is
matched by its `NotifiableKey`. A channel `Via` names that is not wired still
fails the send, as it would in production.

### Broadcasts

```go
sent := broadcasttest.Fake(a) // lemmego.org/broadcast/broadcasttest

a.Put("/posts/1").JSON(in).Send().AssertStatus(200)

sent.AssertBroadcast[events.PostUpdated](broadcast.Private("post", "1"), func(e events.PostUpdated) bool { return e.Title == "Renamed" })
sent.AssertBroadcastTimes[events.PostUpdated]("", 1) // "" matches any channel
sent.AssertNotBroadcast[events.PostDeleted]("")
sent.AssertNothingBroadcast()
```

Publishes are recorded and nothing reaches the bus: `broadcast.Publish`,
`PublishAs`, an event that broadcasts itself because it has `BroadcastOn`
(recorded when its transaction commits, never when it rolls back), the notify
broadcast channel and the hub's own `Publish`, one entry per channel.
`sent.Broadcasts()` returns them all. An event published as a value matches
`AssertBroadcast[E]` as it is; one handed to the hub as bytes matches when its
name is the one an `E` goes out under and its payload decodes into one.
Presence joins and leaves are not publishes and are not recorded.

### Events

```go
ev := eventtest.Fake(a) // lemmego.org/event/eventtest

a.Post("/api/register").JSON(in).Send().AssertStatus(200)

e := ev.AssertDispatched[events.UserRegistered](func(e events.UserRegistered) bool { return e.Email == "ada@example.com" })
ev.AssertDispatchedTimes[events.UserRegistered](1)
ev.AssertNotDispatched[events.OrderPlaced]()
ev.AssertNothingDispatched() // before anything is dispatched
```

Events are recorded and no listener runs — a queued listener queues nothing
either. To keep some listeners running, fake only the types you name, or all
but them:

```go
ev := eventtest.Fake(a, eventtest.Only[events.UserRegistered]())   // the rest run
ev := eventtest.Fake(a, eventtest.Except[events.AuditLogged]())    // only these run
```

Every dispatched event is recorded either way. `ev.Events[E]()` returns the
events of one type and `ev.Dispatched()` all of them, each marked with whether
it reached its listeners. String events (`a.DispatchContext`) are not
recorded.

### Storage

```go
disk := storagetest.Fake(a, "public") // lemmego.org/fs/storagetest

a.Post("/avatar").ActingAs(user).File("avatar", "me.png", png).Send().AssertStatus(200)

disk.AssertExists("avatars/42.png")
disk.AssertMissing("avatars/old.png")
disk.AssertCount("avatars", 1)
```

The named disk is in memory for the rest of the test, whatever reaches it —
`c.Store`, `c.Disk`, `fs.Use`, the media pipeline. Its URLs are deterministic
(`disk.URL(path)` is `https://storage.test/public/<path>`), and a temporary URL
carries an expiry from the application's clock, so `disk.Expired(link)` turns
true after `a.Travel`. See [File System](/docs/filesystem/#testing).

A failed assertion lists what was pushed, sent, dispatched or stored.
`WithT(t)` on any fake reports to another test — a subtest's, when several
share one App.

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
as the implementation of this helper, so it carries pgx's `database/sql`
adapter and `go-sql-driver/mysql` for you. A harness links into test binaries only, so the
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
suite that signs somebody up in every test spent most of its time there.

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
scratch database, cache namespace, mailer, queue and clock, and finds the project's
files through `app.Config.Root` rather than the working directory, so two Apps
side by side do not see each other.

The package-level functions — `cache.Put`, `cache.Tags(ctx, …)`,
`cache.NewLock(ctx, …)`, `mail.Send`, `queue.Dispatch`, `notify.Send`,
`i18n.FromContext`, `observe.RecorderFor` — use the application on the context
you give them. Pass `c` in a handler and `a.Ctx()` in a test.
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
