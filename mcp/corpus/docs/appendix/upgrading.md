---
title: Upgrade notes
type: docs
prev: docs/appendix/
next: docs/appendix/faq
weight: 182
sidebar:
  open: true
---

Everything on the rest of the site describes the current release. This page is
the exception: it collects the changes that need action when you move an
existing project forward, so you can read it once after an upgrade and ignore
it the rest of the time.

Before v0.3.0, framework packages were versioned independently; the older
entries below retain those historical version numbers. From v0.3.0 onward,
they share one Go module and one version tag. Upgrade with
`go get lemmego.org/<package>@v0.8.10`; Go compiles only the packages your
application imports.

## Breaking changes

### Framework v0.8.10 — translating text and HTML

Run `go get lemmego.org@v0.8.10`, then `lemmego upgrade` and
`lemmego mcp:install`. Nothing breaks.

**New package.** `lemmego.org/ai/translate` translates strings and HTML
fragments with a model (`translate.Translate`) and tells which language a
text is in (`translate.Detect`). An HTML fragment's words go as numbered
placeholders and come back into a copy of the original tree, so links,
attributes and code never pass through the model, and every answer is
checked before you get it. See
[Translating text and HTML](/docs/ai/translating).

**Anthropic answers up to 4,096 tokens by default.** A request to the
`anthropic` adapter without `MaxTokens` used to send 1024, which cut off long
answers and any structured answer of more than a page. It now sends 4,096,
which every Claude model can answer. You are billed for the tokens the model
writes, not the cap; set `MaxTokens: 1024` on a request to keep the old
limit.

### Framework v0.8.9 — rich replies and forms for agents

Run `go get lemmego.org@v0.8.9`, then `lemmego upgrade` and
`lemmego mcp:install`. Nothing breaks.

**Replies carry parts.** `ai.Response` gains `Parts`: the model's answer as a
safetext text part, then whatever your tools appended with `parts.Append`.
Existing code that reads `Content` is unaffected. A text part keeps a link
only for a host your `parts.Policy` allows, and with no policy it keeps none,
so set `parts.WithPolicy` before the run if you render `Parts` and want links.
See [Rich replies and forms](/docs/ai/rich-replies).

**New packages.** `lemmego.org/ai/safetext` renders a model's markdown as a
node tree, plain text or escaped HTML; `lemmego.org/ai/parts` defines the
reply parts; `lemmego.org/ai/forms` stores single-use forms and provides
`forms.RequestTool`. To use forms, add a migration creating their table from
`forms.SchemaStatements`. `lemmego.org` now requires `github.com/yuin/goldmark`,
which `go get` adds for you.

### Framework v0.8.8 — error pages that need nothing else

Run `go get lemmego.org@v0.8.8`, then `lemmego upgrade`. Nothing breaks; only
what `lemmego new` generates changes.

**A new project's error pages render on their own.** The 401, 403, 404, 419
and 500 pages in `templates/` used a layout that linked
`/static/css/dist.css`, which exists only after `pnpm build:static`, and
`/static/js/htmx.min.js`, which nothing ships. So a new project's 404 rendered
unstyled and requested a script that was itself a 404. The layout now carries
its styles inline, light and dark, and loads no script, which also suits a
Content-Security-Policy that allows inline styles only. To adopt it in an
existing project, copy `templates/base.layout.gohtml` and the five
`*.page.gohtml` files from a project made with `lemmego new`; your own error
pages keep working as they are.

**The templ layouts no longer load htmx.** The templ starters (plain, and with
Inertia React or Vue) ended `base-layout.templ` with a `<script>` for the same
missing `htmx.min.js`, and no generated page used htmx. A project that does
not use htmx can delete that line from its own layout.

### Framework v0.8.7 — the sitemap behind your own middleware

Run `go get lemmego.org@v0.8.7`, then `lemmego upgrade` and
`lemmego mcp:install`. Nothing breaks.

**Mount the sitemap and `robots.txt` behind route middleware.**
`Sitemap.Handlers(a)` returns the three handlers `Provider.Sitemap` mounts,
and `seo.RobotsPath`, `seo.SitemapPath` and `seo.ShardPath` name their paths.
When your sources need a tenant's middleware — its lookup, or a transaction
bound to it — leave `Provider.Sitemap` nil and mount them yourself. See [behind
your own middleware](/docs/seo#behind-your-own-middleware).

**A host `Robots.PerRequest` closes no longer names its own sitemap.** When
`PerRequest` set `DisallowAll`, `robots.txt` used to add a `Sitemap:` line for
the host's base, pointing crawlers at a sitemap that was usually closed too.
It now leaves the line out. A `DisallowAll` set on the `Robots` itself — every
host outside production, say — keeps the line, and a `Robots.SitemapURL` you
set is still written.

**`auth`: an account loaded through `Populations.Users()` carries its password
hash** when the user has `GetPassword() string`, as its documentation says.
Before, the hash was filled only for a user implementing the whole
`UserProvider`, so such an account came back with an empty hash, and its
remember-me tokens were not tied to the password.

### Framework v0.8.6 — SEO for sites on many hosts

Run `go get lemmego.org@v0.8.6`, then `lemmego upgrade` and
`lemmego mcp:install`. Nothing breaks, and nothing changes until you use the
new pieces.

**A base URL per request.** If you serve customers on their own hosts, set
`Defaults.PerRequest` in your `seo.Provider`'s `Configure` hook and give each
request its own `BaseURL`, `SiteName` or `Locale`. Pages that never call
`Share` then get a canonical on the host they were served on instead of
`APP_URL`'s, and the sitemap and `robots.txt` follow it too. See [a base URL
per host](/docs/seo#a-base-url-per-host).

**Keep sign-in and token pages out of search** with `seo.NoIndex()` as route
middleware, `seo.MarkNoIndex(c)` or `Meta{NoIndex: true}`. Without it they
stay `index,follow` in production, as before.

**New in `seo`:** `Meta.Alternates` (hreflang) and `Meta.Links`, article times
and image sizes on `Meta`, `URL.Alternates` in sitemaps, per-crawler
`Robots.Groups` and `Robots.PerRequest`, JSON-LD builders
(`seo.Breadcrumbs`, `Organization`, `WebSite`, `Article`,
`DiscussionForumPosting`, `ItemList`), `seo.AbsoluteURL`, RSS and Atom feeds in
`lemmego.org/seo/feed`, and `seo.Redirects` for changed slugs. In `inertia`:
`SSRPageCheck`, a health check that a real page renders on the server.

### Framework v0.8.5 — email address checks

Run `go get lemmego.org@v0.8.5`, then `lemmego upgrade` and
`lemmego mcp:install`. Nothing breaks, and nothing changes until you use the
new package.

**Two new validation rules for sign-up forms.** `emailcheck.NotDisposable(c)`
refuses an address at a disposable mail service, and
`emailcheck.ReceivesMail(c)` refuses one whose domain can't receive mail. Both
go in `Check`, and both pass when DNS can't answer. To configure them from
`EMAILCHECK_*`, add `&emailcheckprovider.Provider{}` from
`lemmego.org/emailcheck/provider` to your providers. See [checking an email
address](/docs/http/request-handling#checking-an-email-address).

**Two new keys in `validation.json`:** `email_not_disposable` and
`email_receives_mail`. If you published the catalogue with `lemmego run
publish --tags=i18n`, your copy doesn't have them, and the rules fall back to
the built-in English. Add them to translate or reword the messages.

### Framework v0.8.4 — subqueries in hand-written SQL, one statement at a time on a transaction, queue times in UTC

Run `go get lemmego.org@v0.8.4`, then `lemmego upgrade` and
`lemmego mcp:install`. Nothing breaks; a few things you may want to act on.

**A built query can go inside `Raw` and `Exec`.** Pass it as `orm.Sub(q)` —
`orm.SubProjection(p)` for one made with `.As[R]()` — and write the
parentheses: `LEFT JOIN (?) x`, `IN (?)`, `? UNION ?`. It is rendered on the
statement's own connection or transaction, with its tenant, and its
placeholders are numbered with the statement's. If you splice `q.SQL()` text
and argument slices together by hand today, this replaces it; see [a built
query inside your SQL](/docs/orm/raw-sql#a-built-query-inside-your-sql).
`orm.SQLOf(ctx, q)` renders an `orm.Model` query for a context's connection.

**A transaction refuses a second statement started while one is running.**
If two goroutines query on one transaction at once — the transaction's
context handed to an errgroup, say — the second now gets
`orm.ErrConcurrentTx` instead of interleaving with the first on the
connection. A transaction always belonged to one goroutine; this reports the
misuse instead of letting it race.

**Inertia props take turns inside a transaction.** If a middleware runs the
request in a transaction with `orm.UseTx`, the page's function props now run
one after another rather than at once, so their queries no longer collide on
the transaction's connection. Outside a transaction nothing changes. A prop
that opens a transaction of its own should pass its `ctx` to
`orm.Transaction`, not `c`; see [props and
transactions](/docs/frontend/inertia#props-and-transactions).

**The SQL queue driver writes every time in UTC.** Claims, leases and
scheduler locks now hold whatever time zone your machine, application or
database session runs in. Before, a PostgreSQL queue on a machine ahead of
UTC (`Asia/Dhaka`, say) claimed nothing for that many hours, and one behind
it (`America/New_York`) ran jobs early. There is no migration: the columns
stay as they are. A job already queued by an older release on such a machine
was stored in local time and runs early or late by your zone's offset, once.

**Add an index for remember-me tokens, and prune them.** Expired tokens whose
browser never came back used to stay in `remember_tokens` forever. Schedule
the new task:

```go
s.Call("auth:prune-remember-tokens", auth.PruneRememberTokens(s.App())).Daily().OnOneRunner()
```

New projects get an index on `expires_at` in their `remember_tokens`
migration. In an existing project, add it with a migration of its own:

```go
var _ = migration.Add("20261228090000_index_remember_tokens_expires_at",
    migration.Alter("remember_tokens", func(t *migration.Table) { t.Index("expires_at") }),
    migration.Alter("remember_tokens", func(t *migration.Table) { t.DropIndex("remember_tokens_expires_at_index") }),
)
```

Don't change your existing `create_remember_tokens_table` migration:
`auth.RememberTokensTable` still creates the same table, so this migration
adds the index on new databases and old ones alike. A custom
`auth.RememberStore` can implement `auth.RememberPruner` to be pruned too.

**Tests.** `a.Now()` reads the App's clock. `a.RestartBrowser()` and
`a.ForgetCookies(…)` now forget cookies on every host the App has talked to,
not only its base URL.

### Framework v0.8.3 — a 5xx's own message stays in the logs in production; remember-me and transaction budgets fixed

Run `go get lemmego.org@v0.8.3`, then `lemmego upgrade` and
`lemmego mcp:install`. Nothing to change in your code.

In production, `c.InternalServerError(err)` — and any other `5xx` that carries
a message of its own — now answers with the status's standard message,
`Internal Server Error`, and logs the cause with the request. It used to send
`server error: <cause>` to the client, which could show a database address or
a file path. Outside production the message is shown as before. `4xx`
messages, such as `c.NotFound(err)`'s, are unchanged.

The `review-code` MCP tool now reports functions over 40 lines, not 20.

A remember-me cookie now signs a browser back in when something reads the
request's language before your route's `auth.Protected` runs. Before, if your
`UserLocale` called `auth.Check`, the token was used up on a Context that
could not send the cookie replacing it, and the reader was signed out. Now:

- `UserLocale` gets the request's own response writer, along with what your
  route's middleware has set.
- A token is used at most once per request.
- A Context with no response writer never uses a token.
- `SetCookie` on such a Context logs a warning and does nothing; it used to
  panic.
- The new `app.ContextOf(ctx)` returns the router's Context for a request.

Inside a PostgreSQL transaction, `MaxExecutionTime` now also limits how long
your code waits. A statement stopped part-way through a large result returns
`orm.ErrStatementTimeout` within about 100ms of the budget, where it could
take seconds to read the rows the server had already sent.

### Framework v0.8.2 — `As` returns an `*orm.Projection[R]`

Run `go get lemmego.org@v0.8.2`, then `lemmego upgrade` and
`lemmego mcp:install`.

`As[R]()` now returns an `*orm.Projection[R]` rather than an
`*orm.Query[R]`. A chain that ends in a read — `.As[Row]().All(ctx)`,
`.As[Row]().Where(…).OrderBy(…).First(ctx)` — compiles unchanged. Code that
names the result's type changes the type:

```go
func reportRows(db *orm.DB) *orm.Query[Row] { return db.Model[Order]().As[Row]() }      // before
func reportRows(db *orm.DB) *orm.Projection[Row] { return db.Model[Order]().As[Row]() } // after
```

A projection has `Where`, `Select`, `SelectExpr`, `OrderBy`, `Latest`,
`Oldest`, `GroupBy`, `Having`, `Limit`, `Offset`, `ForUpdate`, `ForShare`,
`All`, `First`, `Paginate`, `Count`, `Exists` and `SQL`. Move anything else
(a join, `With`, `Distinct`) before `As`, and build a subquery for
`orm.InQuery`, `orm.Sub` or `FromSub` from the query rather than from its
projection.

In return, the ORM compiles in a fraction of the time: each model costs about
a third of what it did and each projected row type about a seventh — on a
40,000-line repository package with 600 query types, the package compiles in
8.6 s instead of 46 s.

`lemmego gen repo Post` now writes `internal/repos/post/post_repo.go` in
`package post`, a package per resource; pass `--flat` for the old
`internal/repos/post_repo.go`. Repositories you already have stay where they
are. The `review-code` MCP tool accepts those nested repository packages, and
warns — in a new `warnings` list, apart from its findings — when one package
directly in `internal/repos`, `services`, `handlers` or `inputs` passes 50
files or 10,000 lines.

### CLI v0.8.1 — `lemmego dev` serves your application through a proxy

Nothing to change, but three things look different. `lemmego dev` now holds
`APP_PORT` itself and runs each build on a loopback port of its own, so the
application's own log line names that port rather than yours; open the address
`[go] Ready at …` prints, as before. Requests reach the application from
`127.0.0.1`, with `X-Forwarded-For`, `X-Forwarded-Host` and
`X-Forwarded-Proto` set. And when `APP_URL` is unset, `dev` sets it to that
address, which is what the application would have defaulted to. Run
`lemmego dev --proxy=false` to have the application listen on the address
itself again. The framework module is unchanged in v0.8.1; `go get
lemmego.org@v0.8.1` is optional.

### Framework v0.8.0 — upgrade the CLI and rewrite the agent guidance first

**Before anything else on this page, run `lemmego upgrade`, then
`lemmego mcp:install` in the project.** The `CLAUDE.md` and `AGENTS.md`
block, the `.ai/skills/*/SKILL.md` files and the MCP configuration are
written by the CLI from what the CLI binary carries, not from `go.mod`, so a
project upgraded with `go get` alone keeps the v0.7 guidance. That guidance
contradicts this release in places an agent acts on: it says provider order in
`LoadProviders` is load-bearing (v0.8 orders providers by what they declare
they need) and to write migrations with raw `tx.Exec` because of the schema
builder's sharp edges on Postgres (v0.8 fixes them and writes migrations with
`migration.Add`). An agent reading it undoes the steps below.

```sh
lemmego upgrade             # the CLI, to the latest release
lemmego --version           # v0.8.0
cd your-project
go get lemmego.org@v0.8.0
lemmego mcp:install         # rewrites the guidance block, skills and MCP config
```

`mcp:install` replaces only the marked block of `CLAUDE.md` and `AGENTS.md`,
so anything you wrote around it stays, and leaves `.ai/rules` alone.

### Framework v0.8.0 — Postgres connects through pgx

**lemmego opens Postgres through [pgx](https://github.com/jackc/pgx)'s
`database/sql` adapter, `github.com/jackc/pgx/v5/stdlib`, and no longer through
`github.com/lib/pq`.** There is no setting to choose between them. An
application on MySQL, MariaDB, SQLite or libSQL, or one that does not import
`lib/pq`, needs nothing.

A Postgres project generated before v0.8.0 imports `lib/pq` and must swap the
import, or boot fails with `Postgres is opened through pgx, which is not
registered`:

```go
// bootstrap/providers.go
_ "github.com/jackc/pgx/v5/stdlib" // was _ "github.com/lib/pq"

// internal/plugins/observe_driver.go, with the observe module
sql.Register(ObservedDriver, observe.Wrap(stdlib.GetDefaultDriver())) // was &pq.Driver{}
```

Then `go get github.com/jackc/pgx/v5@v5.12.0` and `go mod tidy`, which drops
`lib/pq`. Leaving the `lib/pq` import in place beside pgx is harmless — it is
never opened — but it is dead weight. With the Lemmego ORM you can delete
`observe_driver.go` instead of editing it, and give the connector
`Observe: true` — see the `Observe: true` entry below.

Nothing about configuration changes: `DB_*`, `DB_URL`, `DB_PARAMS` and
`DB_SSLMODE` mean what they did, both DSN forms are read, and the `PG*`
variables fill what a DSN leaves out. What does change:

- **Prepared statements are pgx's.** pgx prepares and caches every statement
  with arguments on each connection, so the ORM keeps no statement cache of
  its own on Postgres, and `DB_STATEMENT_CACHE` and `DB_STATEMENT_CACHE_SIZE`
  no longer apply there: set on a Postgres connection, either one fails
  `config:check` and the boot, so remove them from a Postgres `.env`. Behind
  PgBouncer in transaction mode before 1.21, or with
  `max_prepared_statements = 0`, add `default_query_exec_mode=exec` to
  `DB_PARAMS` — `DB_STATEMENT_CACHE=false` used to be the answer.
- **Arguments are bound by the parameter's type.** A Go `int`, `float64` or
  `bool` passed for a `text` parameter — `WHERE name = $1` with a number, or
  an untyped `SELECT $1` — is refused (`unable to encode 5 into text format`),
  where `lib/pq` sent its spelling. Pass a string. In return a `[]string` or
  `[]int64` binds as an array and a `map[string]any` as JSON, with no
  `pq.Array`.
- **Scanning into `any` hands over different Go types.** `numeric`, `uuid`,
  arrays (`{1,2}`), `interval`, `inet` and `money` arrive as a `string` where
  `lib/pq` gave `[]byte`; `json`, `jsonb` and `bytea` are still `[]byte`; `oid`
  is an `int64`; `time` and `timetz` are their text (`"03:04:05"`) where
  `lib/pq` gave a `time.Time`. Struct fields of a concrete type scan as before,
  and the ORM reads a `time` or `timetz` column into a `time.Time` field.
- **`timestamptz` comes back in the process's time zone** (`time.Local`)
  rather than the session's `TimeZone`. It is the same instant; it only
  formats differently when the two zones differ — call `.UTC()` before
  formatting, or run the process with `TZ=UTC`. `timestamp` and `date` come
  back as UTC where `lib/pq` used a nameless zero-offset zone.
- **Errors are `*pgconn.PgError`.** The ORM's `ConstraintError` and
  `ErrStatementTimeout` are unchanged; code that type-asserted `*pq.Error`
  reads `Code` from a `*pgconn.PgError` instead (`errors.As`). Messages read
  `ERROR: … (SQLSTATE 23505)` rather than `pq: …`.
- **DSN keywords only `lib/pq` knew** — `binary_parameters`,
  `disable_prepared_binary_result` — are sent to the server as settings, which
  refuses them as unrecognised configuration parameters. Remove them. An
  unset `sslmode` in a DSN of your own means pgx's `prefer` (TLS when the
  server offers it) rather than `lib/pq`'s `require`; the DSN lemmego builds
  from `DB_*` still says `sslmode=disable` unless `DB_SSLMODE` says otherwise.

### Framework v0.8.0 — the router is a concrete type, checked before it serves

**`app.Router` is `*app.HTTPRouter`, a pointer to the router itself, instead of
an interface.** Code that holds or passes an `app.Router` keeps compiling; only
a type of your own that implemented the interface breaks, and the fix is to
use the real router (in a test, boot an application with `apptest.New` and
use `a.App().Router()`). `Group` returns an `*app.Group` and `Get` and the other
methods an `*app.Route`, which were unexported types before; `Group.UseBefore`
and `Group.UseAfter` now return the group.

Two things the router did not check before now stop your application from
starting, both reported together before it serves its first request:

- **Two routes with the same [name](/docs/http/routing#naming-routes)**, and a
  `Where` on a parameter the path does not have. Neither existed before
  v0.8.0, so an application upgraded unchanged has neither.
- **Registering after serving panics.** A route, a route middleware or a
  `Router().Use` added after the application started serving was never run;
  now it panics with a message saying so. Register everything in a route
  callback or a provider's `Provide`.

`Handler()` panics with the routing table's problems, as it does with a boot
error, and `Run` prints them and exits with status 1.

### Framework v0.8.0 — `c` is a `context.Context`

**`*app.Ctx` now has `Deadline`, `Done`, `Err` and `Value`, so `c` can be
passed wherever a context is wanted** — replace `c.RequestContext()` with `c`
as you go; `c.RequestContext()` keeps working. Two things to check:

- **A type switch with a `context.Context` case** now takes that case for a
  `*app.Ctx`. Put an `app.Context` case first if the two should differ.
- **`SetRequest` refuses a request whose context is derived from `c`**, such as
  `c.SetRequest(c.Request().WithContext(context.WithValue(c, k, v)))`: `c`
  reads the request's context, so every lookup would loop. Derive it from
  `c.RequestContext()` instead. Code written before v0.8.0 cannot have done
  this.

### Framework v0.8.0 — SQLite date and time columns are declared without a precision

**On SQLite the schema builder now declares `DateTime`, `DateTimeTz`,
`Timestamp`, `TimestampTz`, `Date` and `Time` columns by their bare name —
`DATETIME`, not `DATETIME(6)`.** SQLite keeps no precision for a time, and its
Go drivers return a value as a `time.Time` only when the declared type is
exactly `DATE`, `DATETIME` or `TIMESTAMP`; a `DATETIME(6)` column came back as
text, which GORM refuses to scan (`storing driver.Value type string into type
*time.Time`), so a generated GORM project on SQLite could not read back a user
it had stored. MySQL and Postgres keep `DATETIME(6)` and `TIMESTAMP(6)`.

A SQLite database migrated before keeps its old declaration. A development
database is quickest rebuilt (`lemmego run migrate fresh`, or delete
`storage/database.sqlite` and migrate); a GORM application with data to keep
recreates the affected tables with the bare type.

### Framework v0.8.0 — `lemmego dev` builds the application itself

**`lemmego dev` no longer runs air.** It rebuilds the Go application itself,
one build at a time: a save during a build cancels it, compiler processes
included, and one build starts once the saves stop. Air started a new build on
each save without stopping the one in flight, so a large application ran
several at once. The running application is replaced only by a build that
succeeded, and the output says `Building…`, `Built in …` and `Ready at …`
rather than announcing the server before it was built.

`.air.toml` stays the configuration — `cmd`, `bin`, `args_bin`,
`exclude_dir`, `include_ext` and `exclude_regex` from `[build]` — so there is
nothing to change. Air can be uninstalled, and `make deps` no longer installs
it.

### Framework v0.8.0 — `lemmego new` writes the key first

`lemmego new` writes `APP_KEY` — and the OAuth2 keypair, with the oauth2
module — right after it copies `.env`, before `npm install` and `go mod tidy`.
Before, a command that failed ended `new` with `APP_KEY=` empty. A project
created that way gets a key with `lemmego run appkey`.

### Framework v0.8.0 — `app.App` has a clock

The application interface gains `Clock() *clock.Clock`. This affects only code
that implements `app.App` itself, which nothing outside the framework should;
see the additive notes for what the clock does.

### Framework v0.8.0 — hand-written SQL is written with `?` on every database

**`Raw`, `Exec`, `RawPredicate`, `Expr`, `SelectExpr`, `GroupByExpr` and
`RawOrdering` take `?` placeholders on every database.** On PostgreSQL each `?`
is numbered (`$1`, `$2`, …) just before the statement is sent; on MySQL,
MariaDB and SQLite the SQL goes out as written. A `?` inside a string, a quoted
name or a comment is left alone. See [Raw SQL](/docs/orm/raw-sql). Most code
needs nothing; check for these:

- **PostgreSQL jsonb operators are written `??`, `??|` and `??&`.** A single
  `?` outside quotes is now a placeholder, in `Raw` and `Exec` too, so
  `data ? 'key'` becomes `data ?? 'key'`. A statement still using one fails
  with `orm.ErrArgumentCount`, or `orm.ErrMixedPlaceholders` beside `$1`,
  before anything is sent — so you find them by running your tests. Search for
  `? '`, `?|` and `?&` in your SQL. `orm.Verbatim(sql)` sends a statement
  exactly as written.
- **A `RawOrdering` without arguments is no longer written as it is.** Its
  `?` is a placeholder like any other: `orm.RawOrdering("(meta ? 'pinned')
  DESC")` becomes `orm.RawOrdering("(meta ?? 'pinned') DESC")`.
- **Statements written with `$1`, `$2` keep working.** With no bare `?` they
  are sent as written. Mixing `$1` and `?` in one statement is refused.
- **Placeholders and arguments must agree in number.** A statement or fragment
  that passes more or fewer values than it has `?` fails with
  `orm.ErrArgumentCount` instead of reaching the driver. Before, a fragment
  on PostgreSQL also numbered a `?` inside a string literal — `'who?'` was sent
  as `'who$2'` — and code that worked around that by passing an extra argument
  now gets this error; drop the extra value.

Also new: `orm.InList(values)` spreads a slice into `IN (?)`, and `db.Rebind`
applies the same rules to SQL you run on the pool yourself.

### Framework v0.8.0 — job kinds carry the import path, and jobs are registered by type

**A job is registered by its type, and its kind is its import path and type
name.** `queue.Register[*jobs.SendDigest]()` registers a job, and it is written
to the queue as `example.com/app/internal/jobs.SendDigest` rather than
`*jobs.SendDigest`. `lemmego generate` writes those calls for every job in
`internal/jobs` (see [Registering jobs](/docs/queue#registering-jobs)).

What to do:

1. Move your job types into `internal/jobs` (or keep them where they are and
   register each with `queue.Register[*T]()` from code that runs in every
   process), delete the `queue.RegisterJob(fmt.Sprintf("%T", …), …)` lines
   for them, and run `lemmego generate`. Commit `jobs_gen.go`. A job that
   needs a dependency the payload does not carry reads it from `ctx` in
   `Handle` (`app.FromContext(ctx)`), or keeps a factory with
   `queue.WithFactory`.
2. Or change nothing: `queue.RegisterJob(name, factory)` keeps working, and a
   type registered that way is still dispatched with the name you gave it, so
   its jobs keep their old kind.
3. **Dispatching a job whose type is not registered is now an error** at the
   dispatch (`tasker.ErrUnregisteredJob`), where it used to queue a job that
   failed on the worker. Run your tests; a test that dispatches a job type of
   its own registers it with `queue.Register`.

**Jobs already queued keep running.** Through v0.8.x a worker also answers to
each registered type's old `*pkg.Type` kind, so the jobs queued before the
deploy drain. v0.9.0 removes those aliases: let the queue empty of old-kind
jobs before you upgrade to it. If two of your registered types had the same
old kind (`*jobs.Ping` in two packages named `jobs`), an old job of that kind
fails with an error naming both; drain the queue before deploying.

**Rolling deploys.** Workers still on v0.7 only understand the old kinds.
Upgrade and restart the workers first and then the web processes, or deploy
everything with `TASKER_LEGACY_KINDS=true` — new processes then write the old
kind, which both versions read — and remove it once no v0.7 worker is left.
Types registered with `queue.RegisterJob` write their old kind either way.

### Framework v0.8.0 — events are typed, and string events are deprecated

**Events are plain structs, and the listener's parameter type is the
subscription.** `event.Listen(a, func(ctx context.Context, e events.UserRegistered) error)`
replaces `a.On("user.registered", …)`, and `event.Dispatch(ctx, e)` replaces
`a.DispatchContext(ctx, "user.registered", payload)`. Dispatch returns the
listeners' errors, joined — every listener runs — where the string emitter
only logged them. See [Event System](/docs/core-concepts/event-system).

`On`, `Dispatch`, `DispatchContext`, `app.EventListener`, `app.EventEmitter`
and the lifecycle names (`app.ServerStarted`, `app.ServerStopping`, …) keep
working through v0.8.x and are marked `Deprecated`; v0.9.0 removes them. To
move a listener:

```go
// before
a.On("post.published", func(ctx context.Context, payload any) error {
    post := payload.(*models.Post)
    return reindex(ctx, post.ID)
})
a.DispatchContext(c, "post.published", post)

// after
type PostPublished struct{ PostID uint64 } // internal/events

event.Listen(l, func(ctx context.Context, e events.PostPublished) error {
    return reindex(ctx, e.PostID)
})
if err := event.Dispatch(c, events.PostPublished{PostID: post.ID}); err != nil {
    return err
}
```

A listener for `app.ServerStopping` becomes one for `app.ServerStoppingEvent`
(and `app.ServerStarted`, `app.ServerStartedEvent`); both are dispatched while
the string names exist. With `notify.Provider{Events: true}`, `notify.Sending`,
`notify.Sent` and `notify.Failed` reach typed listeners as well as the string
names. The application interface gains `Events() *event.Listeners`; this
affects only code that implements `app.App` itself.

`lemmego.org/event` used to hold an unused Observer example
(`ConcreteSubject`, `ConcreteObserver`); it is replaced by the typed events
package.

### Framework v0.8.0 — the scheduler reads the application's clock and keeps daylight saving straight

Nothing you wrote stops compiling: `queue.Provider.Schedule` and its
`[]scheduler.ScheduledJob` keep working, read in the server's local time zone
as before. What changes is how the scheduler runs them:

- **Around a daylight-saving change, a job at a fixed time runs exactly once.**
  On a server whose local zone changes its clocks, robfig/cron's runner ran
  a job at 01:30 twice on the night the clock went back and skipped a job at
  02:30 on the night it went forward. The scheduler now runs the first and
  catches the second up at the end of the gap (03:00). Interval schedules
  (every minute, hourly) are unchanged. A server in UTC sees no difference.
- **It reads the application's clock** (`a.Clock()`), not the system's: a test
  that freezes or travels it decides which tasks are due. Outside a test the
  two are the same.
- **`tasker:schedule` is `schedule:work` and `tasker:run` is
  `schedule:run-once`.** The old names still answer. `Scheduler.List()`
  returns the tasks in the order they were declared, and `Stop` waits for
  runs in flight.
- **`Provider.Schedule` is deprecated** and goes in v0.9.0. Declare tasks with
  `Tasks: schedule.Register` instead — see
  [Task Scheduling](/docs/scheduling/). To move one entry at a time, `s.Add`
  takes the `ScheduledJob` as it is:

```go
// before
&queue.Provider{Schedule: func(a app.App) []scheduler.ScheduledJob {
    return []scheduler.ScheduledJob{
        {ID: "prune-drafts", Schedule: "0 3 * * *", Job: &jobs.PruneDrafts{App: a}},
    }
}}

// after: bootstrap/providers.go
&queue.Provider{Tasks: schedule.Register}

// internal/schedule/schedule.go
func Register(s *scheduler.Schedule) {
    s.Job(&jobs.PruneDrafts{App: s.App()}).DailyAt("03:00").Name("prune-drafts")
}
```

A fluent task reads its times in **UTC** unless it names a zone with
`Timezone`; a `ScheduledJob` keeps `time.Local`. If your servers run in a
local zone and you move `"0 3 * * *"` to `DailyAt("03:00")`, add
`.Timezone(...)` to keep the hour. Keep the old ID with `Name` so the queue
dashboard and logs carry on under it.

### Framework v0.8.0 — disks take a context, and uploads go through `c.Store`

Every disk method takes a `context.Context` first, so a cancelled request or
a deadline cancels the S3 or GCS call it started. The compiler finds every
call to change:

| Before | After |
|---|---|
| `disk.Read(path)` | `disk.Read(ctx, path)` |
| `disk.Write(path, data)` | `disk.Put(ctx, path, data)` — `Write(ctx, path, r)` now takes an `io.Reader` and streams it |
| `disk.Delete(path)`, `disk.Exists(path)` | `disk.Delete(ctx, path)`, `disk.Exists(ctx, path)` |
| `app.FileSize(disk, path)`, `app.Sizer` | `disk.Size(ctx, path)` |
| `disk.Rename(a, b)` | `disk.Move(ctx, a, b)` |
| `disk.Copy(a, b)` | `disk.Copy(ctx, a, b)` |
| `disk.CreateDirectory(path)` | nothing: a write creates what it needs |
| `disk.GetUrl(path)` | `disk.URL(ctx, path)` for a public URL, `disk.TemporaryURL(ctx, path, ttl)` for a link that expires |
| `disk.Open(path)` (an `*os.File`, downloaded to a temporary file on S3) | `disk.Read(ctx, path)` |
| `c.Upload`, `c.UploadOn`, `c.StoreUpload`, `c.StoreUploadOn` (an `*os.File`) | `c.Store(field, disk, dir, rules...)` and `c.StoreFile(header, disk, dir, rules...)`, which return `app.Stored{Path, URL, …}` |
| `a.FileSystem().Disk(name)` | still works; `c.Disk(name)` in a handler, `fs.Use(ctx, name)` elsewhere |
| `media.Manager.Remove(paths...)` | `Remove(ctx, paths...)` |

In a handler the context is `c`; in a job, its `ctx`.

Three behaviours change with it:

- **Deleting a file that is not there is not an error** on any driver, as it
  never was on S3. Code that relied on the local driver's error to learn the
  file was missing should ask `Exists`.
- **`URL` answers a real URL or an error.** `GetUrl` on a local disk returned
  a filesystem path and on S3 a fifteen-minute presigned link after a `HEAD`
  request. `URL` on the served `public` disk is `APP_URL` + `/storage/` + the
  path; on a bucket it is the bucket's public address (`AWS_URL`, `R2_URL`);
  anywhere else it is an error, and `TemporaryURL` is the call you want.
- **Paths are checked the same way on every disk**: a leading slash is
  dropped, and `..`, `.` or an empty segment is refused.

Disks are now built when first used rather than at boot; nothing to change.

**A driver of your own** implements `fsys.Driver` — `Open`, `Write`, `Delete`
and `Stat`, each taking a context — in place of the twelve-method `fsys.FS`,
and its factory returns one: `func(fsys.Settings) (fsys.Driver, error)`. The
rest is optional (`fsys.Copier`, `fsys.Mover`, `fsys.URLer`,
`fsys.TemporaryURLer`), and `fsystest.Driver` checks it against the contract
the built-in drivers pass. See [Writing a driver](/docs/filesystem/#writing-a-driver).
A test double that implemented `app.Disk` implements its new method set, or is
replaced by `storagetest.Fake(a, "disk")`.

### Framework v0.8.0 — providers start after what they declare they need

**The framework's providers declare what they need from one another, and the
configure phase starts each after what it needs, whatever order
`LoadProviders` lists them in.** A list that already put every provider after
what it needs — every generated project's — starts exactly as before; nothing
to change.

A list that did not now works. The list is walked in order, and when a
provider needs something a provider listed below it provides, that supplier —
and first whatever it needs, in list order — is pulled forward to start just
before it. Nothing else moves, and providers that declare nothing keep their
order relative to each other:

- A database connector listed below the queue, the session provider,
  observe, OAuth2, search or the MCP server is pulled forward to start just
  before the first of them. The queue used to open a pool of its own there,
  and the session provider with `SESSION_DRIVER=database` refused to boot.
- `&inertia.Provider{}` listed below `&i18ninertia.Provider{}` is pulled
  forward to start just before it.
- In the same way the session provider is pulled ahead of auth and the MCP
  server, the ORM connector ahead of tenancy, auth ahead of broadcast, and
  `fs.Provider` ahead of media.

A supplier that is pulled forward installs its middleware, routes and
commands at its new position, so its middleware now runs ahead of the
providers listed between it and the provider that needs it.
`LEMMEGO_BOOT_TRACE=1` prints the order your providers start in, and
`(listed N)` beside each one the sort moved; if one that installs middleware
moved, list it where it starts and the order is what you wrote.

**A provider of your own that resolves another's service in `Provide`
without declaring it still depends on where it is listed**: nothing pulls its
supplier forward. If yours reads the connection, say, declare it:

```go
func (p *ReportsProvider) Needs() []app.Key {
    return []app.Key{app.KeyOf[db.Connection]()}
}
```

Declare only what its `Provide` really depends on: a need, even an optional
one, on a provider listed below pulls that provider — and its middleware —
ahead of every provider listed between the two.

Two new boot failures come with it. A required need nothing registered stops
the boot before that provider's `Provide` runs, with `app.MissingNeedError`
naming the provider to add. Providers whose needs form a cycle are a
configuration problem, reported with the rest by the boot and by
`config:check`. See
[Declaring what a provider needs](/docs/core-concepts/provider-plugin-system#declaring-what-a-provider-needs).

Each provider's `LoadConfig` also runs in the sorted order, so `app.ConfigOf`
in one provider's `LoadConfig` sees the configuration of a provider it needs
whichever was listed first.

### Framework v0.8.0 — `c.Store` refuses files over 10 MB and types outside a safe list by default

**A `c.Store` or `c.StoreFile` call that sets no rules now applies the
application's upload limits:** files up to 10 MB, of the types `image/jpeg`,
`image/png`, `image/gif`, `image/webp` and `application/pdf`. Before, such a
call stored any file of any size. Anything else is refused with the
validator's 422 under the field's name, as a broken rule always was.

If a call should take more, say so on the call or for the whole application:

```go
// before: stored any file
stored, err := c.Store("attachment", "public", "attachments")

// after: the same call takes up to 10 MB of images and PDFs. To keep a wider
// rule, write it on the call —
stored, err := c.Store("attachment", "public", "attachments",
    app.MaxSize(50<<20), app.FileTypes("image/*", "application/pdf", "text/plain"))
// — or take any type on this call
stored, err := c.Store("backup", "", "restores", app.AnyType())
```

```bash
# or change the defaults for every call
UPLOAD_MAX_SIZE=50MB
UPLOAD_ALLOWED_TYPES=image/*,application/pdf,text/plain
```

`app.MaxSize` replaces the size limit and `app.FileTypes` the type list, each
leaving the other default in place; a call that already set both is
unchanged. A size that cannot be read or is `0`, and a type that is not
`type/subtype` or `type/*`, stop the boot with the other configuration
problems.

SVG is left out of the default on purpose: an SVG can carry `<script>`, and
served from your own origin — the public disk, `/storage/` — it runs as your
application with the visitor's cookies. If you accept SVG, serve it from
another origin or sanitise it first. Files taken with `AnyType` are still
named by their sniffed type, so HTML is stored as `.html`; serve those from
another origin or as downloads.

See [File System → Uploads](/docs/filesystem/#uploads).

### Framework v0.8.0 — errors with a status have built-in answers, and `bootstrap/errmap.go` can go

**An error with a status that your error map has no entry for gets a
built-in answer:** a `303` redirect back with the message under
`errors.message` for an Inertia request, `templates/<status>.page.gohtml` for
a browser (plain text when there is no such page), and `{"message": …}` JSON
or plain text otherwise. An unexpected error is a 500 showing
`Internal Server Error` in production and the error's text elsewhere. New
projects have no `bootstrap/errmap.go` and no `ErrMap` in `bootstrap.App()`.

Your existing `bootstrap/errmap.go` keeps working: an entry answers its error
before the built-in answer is considered. To use the built-in answers instead,
delete the file and its `ErrMap: LoadErrMap()` (or `WithErrMap(...)`) line.
The pages are rendered when your `cmd/app/main.go` imports `lemmego.org/res`,
which every generated project's does to load its templates.

What a client sees changes in two ways if you delete it:

- **The message** is the HTTP status text translated into the request's
  locale (`Not Found`), or the message your own error type carries. The old
  generated handler showed the error's own message only with `APP_DEBUG` on.
- **The JSON body** is `{"message": "Not Found"}`. The old generated handler
  sent `{"error": …, "status": …}`; a client that reads `error` needs to read
  `message`.

**This includes a path no route matches.** It is answered as a handler
returning `app.ErrNotFound` is: your error map's entry while you keep one, and
otherwise `templates/404.page.gohtml` for a browser and `{"message": "Not
Found"}` for JSON. v0.7.0 answered it from the error map or else with
net/http's plain-text `404 page not found`, so before this release deleting
`errmap.go` turned an unknown URL's 404 page into that text.

See [Error handling](/docs/http/error-handling#the-built-in-answers).

### Framework v0.8.0 — `Observe: true` replaces `internal/plugins/observe_driver.go`

**With the Lemmego ORM, observe records statements once the connector is
given `Observe: true`**, and new projects with observe no longer have an
`internal/plugins/observe_driver.go`. Your existing driver file keeps working,
and you can replace it:

```go
// before: internal/plugins/observe_driver.go registered a wrapped driver
// under ObservedDriver, and bootstrap/providers.go opened it
&ormconnector.Provider{Driver: plugins.ObservedDriver},

// after: delete observe_driver.go
&ormconnector.Provider{Observe: true},
```

The connector wraps the driver `DB_DRIVER` names, registered once per process
as `lemmego-observed-<driver>`, and the dialect still comes from `DB_DRIVER`.
Keeping both is harmless: a driver that is already wrapped is not wrapped
again, so each statement is recorded once. GORM and Bun still take a driver
you wrap yourself. See [Record your queries](/docs/observe/#record-your-queries).

### Framework v0.8.0 — Inertia redirects return an error

**`inertia.Redirect`, `inertia.Back` and `inertia.Location`, and the same
methods on `*inertia.Inertia`, return an `error`.** It is nil on success,
`inertia.ErrNotRegistered` when the application has no Inertia provider (they
used to panic there), and an error naming the problem for an empty URL.

A call written as a statement still compiles — Go lets you drop a result — but
drops the error, and a handler that then returns `nil` answers an empty 200.
Return the call instead:

```go
// before
inertia.Redirect(c, "/posts")
return nil

// after
return inertia.Redirect(c, "/posts")
```

`grep -rn "inertia\.\(Redirect\|Back\|Location\)(" internal/` finds them. Code
that assigned one of these functions to a variable of type
`func(app.Context, string)` no longer compiles; change the variable's type to
return `error`. `inertia.RedirectRoute(c, name, params...)` is new. See
[Inertia → Redirects](/docs/frontend/inertia#redirects).

### Framework v0.8.0 — auth finds users through `Users`, and signs in with `auth.Attempt`

**The auth provider takes a `Users` — two lookups, by id and by login — and
your model implements nothing.** `auth.Attempt` signs somebody in from what
they typed. `Opts.UserLoader`, `auth.LoaderFrom`, `auth.Login` and
`auth.UserProvider` keep working, and are removed in v0.9.0. A project that
keeps `UserLoader` can still authenticate requests, but `auth.Attempt` answers
it with `auth.ErrNoLogin`, because a `UserLoader` cannot find a user by
login. To move over:

**1. Give the provider a `Users`.** With the Lemmego ORM:

```go
// before
&auth.Provider{Opts: &auth.Opts{
    UserLoader: func(c app.Context, id string) (any, error) {
        return repos.User(c.App()).FindByID(c, id)
    },
}}

// after
&auth.Provider{Users: ormauth.Users[models.User]()}
```

`ormauth` finds users by primary key and by the `email` column, against the
`password` column; `ormauth.Login("username")` and
`ormauth.Password("password_hash")` name others. With GORM or Bun, run
`lemmego gen auth-adapter --orm gorm` (or `bun`) and use
`&auth.Provider{Users: repos.AuthUsers{}}`. Anything else implements
`ByID(ctx, id) (auth.Account, error)` and `ByLogin(ctx, login)
(auth.Account, error)` with the error contract your `UserLoader` already
kept. Keep any other `Opts` fields — `JwtClaims`, the social settings — where
they are.

**2. Replace the login handler.** `Attempt` does the lookup, the comparison,
the decoy comparison for an unknown email, and the session, JWT and
remember-me work:

```go
// before (internal/routes/api.go as v0.7.0 generated it)
account, err := repos.User(a).ForLogin(c.RequestContext(), input.Email)
if err != nil {
    return err
}
result := auth.Login(c, account, input.Email, input.Password)
if result.Err != nil {
    return c.Error(http.StatusUnprocessableEntity, errInvalidCredentials)
}
return app.M{"message": "login successful", "token": result.JwtToken, "user": account}

// after
if err := auth.Attempt(c, input.Email, input.Password, auth.Remember(input.Remember)); err != nil {
    return err
}
user, _ := auth.UserAs[*models.User](c)
return c.JSON(app.M{"message": "login successful", "token": auth.Token(c), "user": user})
```

Keep the user in the answer. `account` is gone, and `auth.UserAs` reads back
the user `Attempt` signed in; a v0.7.0 project's own
`TestARegistrationIsStampedInUTC` reads `user.created_at` from the login
answer and fails without it. Delete `errInvalidCredentials` and the `errors`
and `net/http` imports, which nothing else in the generated file uses.

A failed sign-in is now a 422 validation error on `email` saying "These
credentials do not match our records." — `{"errors": {"email": [...]}}` in
JSON — where your handler may have answered something else.
`auth.Field("username")` and `auth.Message("…")` change the field and the
message. Add `Remember bool` to your login input for the "Remember me" box.

**3. Remove the auth methods from your model.** Delete `GetID`,
`GetUsername` and `GetPassword`, and the repository's `ForLogin` and any
`FindByID` that only the loader called. Keep them if you use social sign-in:
its `SocialStore` still returns `auth.UserProvider`. Code that called
`user.GetID()` elsewhere reads `auth.UserID(c)`, which returns
`(string, bool)`, or formats the key itself.

A project with the OAuth2 module calls `GetID` in
`internal/plugins/oauth2.go`, and stops compiling when it goes. Its
`ResourceOwner` returns the id auth verified instead:

```go
// before
ResourceOwner: func(c app.Context) (string, bool) {
    user, ok := auth.UserAs[*models.User](c)
    if !ok {
        return "", false
    }
    return user.GetID(), true
},

// after
ResourceOwner: func(c app.Context) (string, bool) {
    if _, ok := auth.UserAs[*models.User](c); !ok {
        return "", false
    }
    return auth.UserID(c)
},
```

`grep -rn 'GetID()' --include='*.go' .` finds any other caller.

**4. Add the `remember_tokens` table**, if you use remember-me. Generate the
migration with the table's name — the generator adds `create_` and `_table`
itself, so `create_remember_tokens_table` as the argument would create a table
of that name:

```sh
lemmego g migration remember_tokens
```

It writes `internal/migrations/<timestamp>_create_remember_tokens_table.go`
with a `migration.Create("remember_tokens", …)` step holding only `t.ID()`,
and `migration.Drop("remember_tokens")` as its down. Replace both with the DDL
auth gives you for the database being migrated, keeping the name the generator
wrote:

```go
package migrations

import (
    "lemmego.org/auth"
    "lemmego.org/migration"
)

var _ = migration.Add("20261226120000_create_remember_tokens_table", // your timestamp
    migration.SQLFor(auth.RememberTokensTable),
    migration.SQL(`DROP TABLE IF EXISTS remember_tokens`),
)
```

Then run `lemmego run migrate up`.

Without the table, `auth.Remember(true)` fails when it saves the token; with
no database connector at all it returns `auth.ErrRememberUnavailable`.

**`auth.LoginAs` takes `(c, user any, opts ...auth.Option)`.** It accepts your
model when your `Users` can tell its id (`ormauth`'s can), an `auth.Account`,
or a `UserProvider` as before, so existing calls compile; a method value of
the old type `func(app.Context, auth.UserProvider) *auth.LoginResult` does
not. See [Authentication](/docs/security/authentication).

### Framework v0.8.0 — database sessions need no store import

**`SESSION_DRIVER=database` keeps sessions with `lemmego.org/session/sqlstore`
on SQLite, libSQL, MySQL, MariaDB and PostgreSQL, with nothing to import.**
Remove the blank import:

```go
// delete this line
import _ "lemmego.org/providers/session/postgresstore" // or mysqlstore, sqlite3store
```

The import still compiles: the three packages are deprecated and do nothing,
and they are removed in v0.9.0. The `sessions` table is unchanged — the same
columns, and `expiry` in the same type on each database — so sessions written
before the upgrade are read after it and nobody is signed out. Expiry is now
judged by the application's clock rather than the database server's, which
matters only when the two disagree.

`session.RegisterDatabaseStore` is deprecated; a store registered with it is
still used for its dialect until v0.9.0. To use a store of your own, set
`&session.Provider{Store: myStore}` instead. See
[Session → database](/docs/session#database).

### Framework v0.8.0 — an error map entry matches its error wrapped

**An `ErrMap` entry answers its error wrapped as well as bare.** The error's
chain is walked from the outside in, as `errors.Is` does, and at each error
the entry that is that error answers, or else an entry of its type. So
`fmt.Errorf("saving: %w", app.ErrForbidden)` now reaches your
`app.ErrForbidden` entry, where it used to get the built-in answer.

**Errors made with `errors.New`, `fmt.Errorf` and `errors.Join` match by
identity only.** These all share one Go type, and entries used to be matched
by type, so an entry keyed by one `errors.New` sentinel answered every
`errors.New` error your handlers returned — including unrelated ones. Each
such entry now answers only its own sentinel. If you have an entry keyed by an
`errors.New` value, check that the errors it should answer are that value
(or wrap it), not merely another error made the same way. Entries keyed by
typed errors such as `app.ErrNotFound` or `&PaymentError{}` behave as before.
See [Error handling](/docs/http/error-handling#how-an-error-finds-its-entry).

### Framework v0.8.0 — the schema builder's DDL for `ForeignID`, `Enum` on SQLite and long index names

Three declarations now render differently. A database migrated before keeps
what it has — a migration that has run is not run again — so these change
what a **fresh** database gets: a new install, a test's scratch database, a
`migrate fresh`. Review them where your test databases and production must
agree.

**`ForeignID` declares a plain `BIGINT` on PostgreSQL.** It used
`BigIncrements`' type, a `BIGSERIAL`: a column with a sequence of its own and
a `nextval()` default, so a row inserted without the column took the next
number and pointed at whichever row had it, and `Nullable()` could not make it
nullable. MySQL, MariaDB (`BIGINT UNSIGNED`) and SQLite (`INTEGER`) are
unchanged. To bring an existing PostgreSQL column in line with what a fresh
database gets, drop the default and the sequence in a new migration:

```go
var _ = migration.Add("20261226130000_posts_user_id_without_sequence",
    migration.Func(func(tx *sql.Tx) error {
        if migration.RunningDialect() != migration.DriverPostgres {
            return nil // MySQL, MariaDB and SQLite already have the plain column
        }
        _, err := tx.Exec(`ALTER TABLE posts ALTER COLUMN user_id DROP DEFAULT`)
        if err == nil {
            _, err = tx.Exec(`DROP SEQUENCE IF EXISTS posts_user_id_seq`)
        }
        return err
    }),
    nil,
)
```

The sequence is named `<table>_<column>_seq`; `\d posts` in `psql` shows the
default that uses it. After this, a row without `user_id` is refused, as it
is on a fresh database. Check first that nothing inserts without it.

**A `ForeignID` that is never constrained is only a column.** It was rendered
as a foreign key with no table, `REFERENCES (id)`, which every database
refuses — so no migration that applied had one. A `Foreign(...)` with no table
is now an error from `Validate` rather than that SQL, and so is
`NullOnDelete()` on a column that is not `Nullable()`.

**`Enum` adds a `CHECK` on SQLite.** Its column was a bare `TEXT` and held any
string; PostgreSQL's `CHECK` and MySQL's native `ENUM` are unchanged. A fresh
SQLite database now refuses a value outside the list, so a test that stored
one fails where it used to pass. SQLite cannot add a constraint to an existing
table; rebuild a development database (`lemmego run migrate fresh`) to have it
there too.

**A derived index or unique-key name over 63 bytes is shortened.** It is cut
to 54 bytes and given eight hex digits of its SHA-256. PostgreSQL used to
truncate such a name to 63 bytes silently — two of them sharing their first 63
bytes became one name and failed the run — and MySQL and MariaDB refused it
(`Error 1059`). Names that fit are unchanged, and names set with `Name(...)`
are never touched. A PostgreSQL database migrated before holds the truncated
name while a fresh one holds the shortened one; if a later migration drops
such an index by name, pin it in the migration that created it with
`.Name("<the first 63 bytes>")`, which is what PostgreSQL stored.

**`DateTimeTz` and `TimestampTz` with a precision render
`TIMESTAMP(p) WITH TIME ZONE` on PostgreSQL.** They rendered
`TIMESTAMP WITH TIME ZONE(p)`, which PostgreSQL refused, so no existing schema
has one.

**`Create` and `Alter` run their callback when the schema is rendered**, not
when they are called. Inside a migration, which builds and executes in one
place, nothing changes. A schema built outside a migration and rendered later
reads `DB_DRIVER` at `Build`, not at `Create`.

### Framework v0.8.0 — `app.Translator` has `Choice`, and `c.T()` is never nil

**`c.T().Choice(key, n)` picks a plural**, so the plural that needed
`i18nprovider.From(c).Choice(…)` is `c.T().Choice("posts.count", len(posts))`.
`app.Translator` gains the method:

```go
Choice(key string, n int, repl ...map[string]any) string
```

The i18n provider's translator already has it. Only a translator of your own —
an implementation of `app.Translator`, usually a test double — must add it; the
compiler names each one.

**`c.T()` is never nil.** Without the i18n provider it is a translator that
answers every key with the key itself and has no messages (`Has` is false), so
the validator and the HTTP messages keep the framework's English as before. A
`if t := c.T(); t != nil` check still compiles and still works; code that
treated nil as "no i18n" should ask `Has` instead. See
[Localization](/docs/localization/#your-first-message).

### Framework v0.8.0 — returning an `app.M` as a handler's error is deprecated

**Answer with `c.JSON`.** `app.M` implements `error`, so a handler could
`return app.M{"ok": true}` and get `200` with the map's JSON. That still works
in v0.8, wrapped or not, but the first such answer in a process now logs a
warning naming the route:

```
WARN a handler returned app.M as its error, which is deprecated: return c.JSON(m) instead; app.M stops implementing error in v0.9.0 method=GET path=/api/ping
```

v0.9.0 removes `app.M`'s `Error` method, and every `return app.M{…}` left in a
function returning `error` stops compiling. Change them now:

```go
return app.M{"message": "pong"}          // before
return c.JSON(app.M{"message": "pong"})  // after
```

A function returning `(app.M, error)` is not affected — only an `app.M` in the
place of the error. A project generated before v0.8.0 has four in
`internal/routes/api.go` when it was generated with authentication (one
without). See [Error handling](/docs/http/error-handling#returning-an-appm-deprecated).

### Framework v0.7.0 — the APIs deprecated in v0.6.0 are removed

**`c.Input`, `c.SessionString`, `c.PopSessionString` and
`App.GetHealthChecker` are gone**, as v0.6.0 announced. `Input`,
`SessionString` and `PopSessionString` also leave the `app.InputDecoder` and
`app.SessionGetSetter` interfaces, so a test double implementing either may
drop them. Code still calling one no longer compiles; each has a replacement:

| Removed | Use |
| --- | --- |
| `in := c.Input(&CreateUserInput{}).(*CreateUserInput)` | `in, err := c.Validate[CreateUserInput]()` to bind and validate, or `var in CreateUserInput; err := c.ParseInput(&in)` to bind alone — both return the decode error `Input` discarded |
| `s := c.SessionString("key")` | `s, ok := c.SessionAs[string]("key")` |
| `notice := c.PopSessionString("notice")` | `notice, ok := c.PopSessionAs[string]("notice")` |
| `a.GetHealthChecker()` | `a.HealthChecker()` |

`SessionAs` and `PopSessionAs` report `false` where the old methods returned
`""` — for a missing key, a value that is not a string, or an application
without a session — so `s, _ := c.SessionAs[string]("key")` behaves as
`SessionString` did. Search for `.Input(`, `SessionString(` and
`GetHealthChecker(`; a project generated before v0.6.0 calls
`GetHealthChecker` in `internal/routes/health.go`.

### Framework v0.7.0 — `Table` names the table every write goes to

**`Create`, `CreateBatch`, `CreateIf`, `Upsert`, `UpsertExpr`,
`UpsertBatch`, `InsertIgnore`, `Update`, `Delete`, `ForceDelete` and
`Restore` ignored `Table(name)`** and wrote to the model's own table, while
the reads, `UpdateAll`, `DeleteAll` and `InsertSelect` honoured it. They now
write to the named table, so a model can stand for several tables of one
shape. Search for `.Table(` on a chain that ends in one of those methods: if
the code relied on the write landing in the model's table, drop the
`Table` call. Code that declared one model per table to work around it can
use one model. A write on a `FromSub` query is now refused rather than sent
to the model's table. See
[One model, several tables](/docs/orm/writes#one-model-several-tables).

**`Update`, `Delete`, `ForceDelete` and `Restore` on an unbound handle for a
tenant-scoped model return `orm.ErrNoTenant`.** The reads and `Create`
already did; these four addressed the row by its key alone and changed it in
whichever tenant it belonged to. Open the write inside `db.TenantTx`, as
every other terminal requires.

### Framework v0.7.0 — a join leaves a soft-deletable model's trashed rows out

**`Join[U]`, `LeftJoin[U]`, `JoinAs[U]` and `LeftJoinAs[U]` used no filter
for `U`.** The query's own model's `deleted_at IS NULL` was in the `WHERE`,
as it still is, but a soft-deletable joined model's trashed rows matched like
any other. They are now left out by a condition in the join's `ON`:

- an inner join no longer returns a row joined to a trashed one, so a
  `Count`, `Paginate` or `UpdateAll`/`DeleteAll` with such a join can come
  back smaller;
- a left join still returns the row, with `NULL` for the joined model's
  columns where its row is trashed — the condition is in the `ON`, so the
  base row is kept as one with nothing to join is.

Where a query must still match trashed rows — a comment by a user deleted
since, a report over every order's customer — use `JoinWithTrashed[U]`,
`LeftJoinWithTrashed[U]`, `JoinAsWithTrashed[U]` or
`LeftJoinAsWithTrashed[U]`. A join by table name (`JoinTable`,
`JoinTableAs`) adds no filter and is unchanged, so code that switched to one
to see trashed rows can go back to the typed join with `WithTrashed` in its
name. Search for `Join[`, `LeftJoin[`, `JoinAs[` and `LeftJoinAs[` whose
joined model has a `DeletedAt`, and for a hand-written
`deleted_at IS NULL` on a joined table, which is now said twice and can go.
See [Joining a soft-deletable model](/docs/orm/queries#joining-a-soft-deletable-model).

### Framework v0.7.0 — a derived table's row type adds no soft-delete filter

**`FromSub` filtered the derived table on its row type's `DeletedAt`.** In
`db.Model[Row]().FromSub("t", sub)`, a `Row` with a nullable `DeletedAt` put
`WHERE deleted_at IS NULL` on the derived table, as though `Row` were a model
of a table: a trashed row the subquery chose — with `WithTrashed`, say — never
came back, so every `DeletedAt` read through it was `nil`, and a subquery that
did not select `deleted_at` failed to run. `Count`, `Exists`, `Pluck` and
`Paginate` on such a query were filtered the same way.

The row type of a `FromSub` is now a shape, and its `DeletedAt` a column like
any other: the outer query adds no filter and takes no `WithTrashed` or
`OnlyTrashed`. Which rows the derived table holds is the subquery's to say —
a subquery on a soft-deletable model still leaves its trashed rows out unless
it says `WithTrashed`. Search for `FromSub(` whose outer type has a
`DeletedAt`: if the subquery reads a table without its model's filter (a
`Table`-only query, or `WithTrashed`) and the outer filter was relied on, add
`orm.IsNull("deleted_at")` to the outer query's `Where`. A `DeletedAt` on an
`As[R]` or `Raw[T]` row type was, and stays, read without a filter; `As[R]`
keeps the source model's. See
[Soft deletes](/docs/orm/writes#soft-deletes).

### Framework v0.7.0 — shared props keep their wrappers, and `Prepend()` prepends

**A wrapper on a shared prop used to be ignored.** A value wrapped in
`inertia.Optional`, `Defer`, `Always`, `Once`, `Merge` or `Scroll` and passed
to `ShareProp`, `SetProps` or `SetProp` was resolved as a plain value: sent
on every visit and dropped from every partial reload that did not name it.
It now behaves as it does among a page's props:

- a shared `Optional` is no longer sent on a full visit, only when a partial
  reload asks for it, and a shared `Defer` is loaded after the page;
- a shared `Always` is sent with every partial reload;
- a shared `Once` is left out of partial reloads, and a shared `Merge` or
  `Scroll` is merged rather than replaced.

If a page reads a shared `Optional` or `Defer` prop on its first render,
share the plain value instead, or handle its absence.

**`inertia.Merge(v).Prepend()` with no path appended the prop.** It now puts
the whole value before the client's, as the name says. `Prepend("path")` and
`Append` are unchanged.

### Framework v0.7.0 — timestamps are stored in UTC

**A scaffolded `models.User` stamped its timestamps in the machine's zone.**
Every project generated so far sets `CreatedAt` and `UpdatedAt` to
`time.Now().Format(time.RFC3339)`: a string with the local offset in it. The
users table's `created_at` and `updated_at` columns hold no zone — `timestamp
without time zone` on Postgres, `DATETIME` on MySQL — so the offset was lost
on the way in:

- **Postgres** dropped it and kept the wall clock of the machine running the
  application, which reads back as UTC. On a machine at +06:00, a
  registration answered `"created_at":"…T19:54:17+06:00"` and the login after
  it `"…T19:54:17Z"`, six hours late.
- **MySQL** converted the value into its own session time zone, so what was
  stored is the wall clock of the *database server's* zone, read back as UTC.
- **SQLite and libSQL** kept the string as written, offset included. The
  instants are right, they read correctly into the new fields, and nothing
  needs correcting.

A new project's `User` has `time.Time` fields. The lemmego ORM stamps them
itself, in UTC, and the GORM and Bun variants stamp `time.Now().UTC()` in
`BeforeCreate`. Its JSON is RFC 3339 in UTC, with fractional seconds:
`"created_at":"2026-12-23T13:54:17.406127Z"`, where it was
`"2026-12-23T19:54:17+06:00"`.

To fix an existing project, make the two fields `time.Time` in
`internal/models/user.go`:

```go
CreatedAt time.Time `json:"created_at" db:"created_at" orm:"column:created_at"`
UpdatedAt time.Time `json:"updated_at" db:"updated_at" orm:"column:updated_at"`
```

With the lemmego ORM, delete the `if u.CreatedAt == ""` and
`if u.UpdatedAt == ""` blocks from `BeforeCreate`; the ORM fills both, in
UTC. With GORM or Bun, whose model has no `orm` tags, replace them with:

```go
now := time.Now().UTC()
if u.CreatedAt.IsZero() {
    u.CreatedAt = now
}
if u.UpdatedAt.IsZero() {
    u.UpdatedAt = now
}
```

Adding `.UTC()` and keeping the string is not enough: MySQL refuses the `Z`
that RFC 3339 writes for UTC, and converts any other offset into its session
zone. A client that compares `created_at` as text, or expects whole seconds,
now gets fractional seconds and a `Z`.

**Then correct the rows already stored.** Nothing in a row says which zone
wrote it, so the shift cannot be worked out from the data: a row written while
the zone was UTC is already right, a zone with daylight saving shifted rows
by different amounts in summer and winter, and a row written by the old code
can hold the same value as one the new code wrote hours later. So find the
zone, and the last row the old code wrote:

- **Postgres:** the zone of the machine or container that ran the
  application — its `TZ`, or `date +%Z` there.
- **MySQL:** the database server's zone — `SELECT @@global.time_zone,
  @@system_time_zone;`, where `SYSTEM` means the second value.
- **Either:** register an account with the old code and compare its
  `created_at` with the real time in UTC. The difference is the offset.
- **The cut-off** is an `id`, not a time: the highest `id` in `users` just
  before the fixed code was deployed.

If the zone is UTC, there is nothing to correct. Otherwise back up the table
and, on Postgres, name the zone, which also gets daylight saving right:

```sql
UPDATE users SET
  created_at = (created_at AT TIME ZONE 'Asia/Dhaka') AT TIME ZONE 'UTC',
  updated_at = (updated_at AT TIME ZONE 'Asia/Dhaka') AT TIME ZONE 'UTC'
WHERE id <= 1234;  -- the last row the old code wrote
```

On MySQL, give the offset, or the zone's name if the server has its time zone
tables loaded (without them `CONVERT_TZ` answers NULL for a name):

```sql
UPDATE users SET
  created_at = CONVERT_TZ(created_at, '+06:00', '+00:00'),
  updated_at = CONVERT_TZ(updated_at, '+06:00', '+00:00')
WHERE id <= 1234;  -- the last row the old code wrote
```

Run it once: a second run shifts the same rows again.

**GORM stamps and reads in UTC, and Bun writes MySQL times in UTC.** Three
connector changes, so that every variant stores UTC in a column without a
zone, as the lemmego ORM already did:

- The GORM connector and the GORM GPA adapter set GORM's `NowFunc` to UTC.
  GORM's default is local time, so a `CreatedAt` or `UpdatedAt` that GORM
  filled — on every update, too — was stored off by the machine's offset on
  Postgres.
- The MySQL connection string they build from `DB_HOST` and the rest says
  `loc=UTC` where it said `loc=Local`, as the lemmego ORM's connector and
  `apptest`'s scratch databases already did. The driver writes a time, and
  reads a `DATETIME` back, in that location, so with `loc=Local` the stored
  value was the machine's wall clock.
- Bun's MySQL dialect, in the Bun connector and the Bun GPA adapter, writes a
  time in the zone the driver reads it in — UTC, or the `loc` of a `DB_URL`
  you set. It wrote the value's own wall clock, so a local time came back
  shifted.

A `DB_URL` you set yourself is used as it is. On a server whose zone is UTC —
most production hosts — none of this changes anything. On one that is not,
rows GORM wrote to MySQL, rows Bun wrote to MySQL from a local time, and
timestamps GORM filled on Postgres hold that machine's wall clock: correct
them as above, with the application machine's zone. To keep reading MySQL
in local time with GORM, put `loc=Local` in a `DB_URL` of your own.

### Framework v0.7.0 — a limit on a bulk write is applied

**`UpdateAll` and `DeleteAll` used to ignore `Limit` and `OrderBy`, and now
apply them.** `Limit(5000).DeleteAll(ctx)` deleted every matching row; it now
deletes 5,000, the first in the query's order. MySQL and MariaDB take the
limit natively. PostgreSQL, SQLite and libSQL select the rows by primary key —
`WHERE id IN (SELECT id … ORDER BY … LIMIT n)` — so a limited bulk write on a
model with no primary key is now an error. Search for `.Limit(` on a chain
that ends in `UpdateAll`, `DeleteAll` or `ForceDeleteAll`: if the code relied
on the limit being ignored, remove it.

**A join on a bulk write narrows it.** It was dropped, so a `Join` meant to
narrow a `DeleteAll` widened it to every row matching the remaining
predicates. Each database's joined `UPDATE` and `DELETE` is now written for
you; a `LeftJoin` on PostgreSQL, and in a SQLite update, and `OrderBy` or
`Limit` on a joined write in MySQL, return an error. **A `GroupBy`, `Having`
or `Offset` on a bulk write is an error**; they were dropped too.

**Beside a join, the soft-delete filter names its table** —
`"orders"."deleted_at" IS NULL` — as the tenant filter already did, so a
joined table with a `deleted_at` of its own no longer makes it ambiguous.

`DeleteInBatches(ctx, size)` is new: it deletes `size` rows per statement until
a batch comes back short. See [Bulk writes](/docs/orm/writes#bulk-writes).

### Framework v0.7.0 — `Count` of a grouped or distinct query

**`Count`, and `Paginate`'s `Total`, count the rows a grouped or `Distinct`
query returns.** A grouped query rendered `SELECT COUNT(*) … GROUP BY`, which
answers one count per group, and `Count` returned the first group's; a
`Distinct` one rendered `SELECT DISTINCT COUNT(*)`, which counts every row.
Both are now counted as a derived table, so `GroupBy("status").Count` is the
number of statuses and a grouped `Paginate` reports as many pages as there
are groups. Code that read a per-group count through `Count` should select it
instead — `SelectExpr(orm.Expr("COUNT(*) AS total"))` with `As[R]()` — and a
test that pinned the old number changes.

**`Sum`, `Min` and `Max` of a grouped query cover every group it keeps.** They
returned the first group's value. `Avg` of a grouped query now returns an
error: the average of the groups' averages is not the average of their rows,
so select `AVG(…)` per group through `SelectExpr` and `As`, or divide a `Sum`
by a `Count`. **`Sum` and `Avg` of a `Distinct` query count each distinct
value once**; they counted every row.

### Framework v0.7.0 — GPA locks, Bun ids, and connection strings

**`gpa.Lock` is applied by every SQL adapter.** The GORM and Bun adapters
ignored it, so a read asked to lock its rows ran unlocked; the ORM adapter
refused it as unsupported. All three now lock on PostgreSQL and MySQL — and
all three refuse a lock outside `Transaction` with `ErrorTypeTransaction`,
and on SQLite with `ErrorTypeUnsupported`. A call that passed `gpa.Lock`
outside a transaction, and worked because the lock was dropped, now fails:
move it into `Transaction`, where the lock means something, or remove it.

**A scaffolded Bun project's `User.ID` needs its key tag.** Without
`bun:"id,pk,autoincrement"`, Bun did not know the field was the generated
key: on MySQL a registration answered `"id":0`, and on PostgreSQL it stored
`0` in the column, so the second registration failed on the primary key. Add
the tag in `internal/models/user.go`:

```go
ID uint64 `json:"id" db:"id,omitempty" bun:"id,pk,autoincrement"`
```

On PostgreSQL, an account already stored with `id` 0 keeps it; give it a
real one from the sequence if you need to — `UPDATE users SET id =
nextval('users_id_seq') WHERE id = 0;` — and update anything that refers to
it.

Nothing else here needs action:

- **A PostgreSQL DSN built from `DB_*` keeps an empty password whole.** The
  GORM connector wrote `password= dbname=app`, which libpq reads as the
  password `dbname=app`, and connected to a database named after the user.
  Values with spaces, quotes or backslashes are quoted now, and the Bun
  connector escapes `@`, `/`, `#` and `%` in its URL.
- **New migrations are versioned in UTC.** `make:migration` and `migrate
  create` used the local clock. Existing versions stay as they are, and
  `migrate up` still runs every migration not yet applied, whatever its place
  in the order.

### Framework v0.7.0 — `orm.Page` encodes with snake_case keys

**`orm.Page` has JSON tags.** Encoded as JSON it was
`{"Items":…,"Page":…,"PerPage":…,"Total":…,"TotalPages":…}`, the Go field
names; it is now `{"items":…,"page":…,"per_page":…,"total":…,"total_pages":…}`.
A handler that returns a `Page` as it is — `c.JSON(page)` — answers the new
keys, so update the client that reads them, or copy the fields into a map of
your own with the old names. A page you build your own response from is
unaffected. The new `SimplePaginate` returns a `SimplePage` with the same
keys and `has_more` instead of the totals.

### Framework v0.7.0 — a column argument must be a column

**The ORM's string arguments are column names, and only column names.** Each
of these used to write its string into the SQL as it was whenever it did not
look like a column, so `orm.Asc(sort)` with `sort` read from a request was an
injection:

- the column of a predicate — `orm.Eq`, `orm.Gt` and the rest, and both sides
  of `orm.ColEq`;
- `Select`, `GroupBy`, `orm.Asc` and `orm.Desc`;
- `Pluck`, `Sum`, `Avg`, `Min` and `Max`;
- the keys of `UpdateAll`.

Each now takes `email` or `users.email`, quoted, and refuses anything else —
a function call, an operator, a space, a semicolon — with an error matching
`orm.ErrInvalidIdentifier` that names the method to use instead. Write the
expression with that method:

| Refused now | Write instead |
| --- | --- |
| `Having(orm.Gt("COUNT(*)", 5))` | `Having(orm.RawPredicate("COUNT(*) > ?", 5))` |
| `Where(orm.Eq("lower(email)", e))` | `Where(orm.RawPredicate("lower(email) = ?", e))` |
| `Select("count(*) AS n")` | `SelectExpr(orm.Expr("count(*) AS n"))` |
| `GroupBy("date(created_at)")` | `GroupByExpr(orm.Expr("date(created_at)"))` |
| `OrderBy(orm.Desc("lower(name)"))` | `OrderBy(orm.RawOrdering("lower(name) DESC"))` |
| `Pluck[string](ctx, "lower(email)")` | `SelectExpr(orm.Expr("lower(email) AS email"))` + `As[Row]().All(ctx)` |
| `Sum[int64](ctx, "price * qty")` | `SelectExpr(orm.Expr("SUM(price * qty) AS total"))` + `As[Row]().First(ctx)` |
| an `UpdateAll` key that is not a column | the column as the key and the expression as its value: `UpdateAll(ctx, map[string]any{"views": orm.Expr("views + ?", 1)})` |

Three forms of `Select` still work as they did: a column renamed with `AS` —
`Select("users.email AS contact")`, both names quoted — and `Select("*")` and
`Select("users.*")` (`"u.*"` for an alias), every column or every column of
one table, with the table quoted. A star is `Select`'s alone: `Asc("*")`,
`GroupBy("users.*")` and `Pluck(ctx, "*")` are refused, and so is anything
beside it, such as `Select("users.*, 1")`.

**Through GPA's ORM adapter, the same strings reach the same methods.**
`gpa.Fields` and `gpa.Select` become `Select`, `gpa.GroupBy` becomes
`GroupBy`, `gpa.OrderBy` becomes `orm.Asc` or `orm.Desc`, and the field of
`gpa.Where` and of every condition becomes a predicate's column — each after
a Go field name is mapped to its column, and as written otherwise. So
`gpa.Fields("count(*) AS n")`, `gpa.OrderBy("lower(name)", gpa.OrderAsc)` or
`gpa.Where("lower(email)", gpa.OpEqual, e)` now fails where it used to run,
with a GPA error whose cause matches `orm.ErrInvalidIdentifier` under
`errors.Is`; `gpa.Fields("*")` and `gpa.Fields("users.*")` still work. GPA's
options have no expression form, so write such a query as SQL with the
repository's `RawQuery(ctx, sql, args)`, or with the lemmego ORM directly.
GPA's `Having("count(*)", …)` keeps working: the adapter accepts an
aggregate of a column or of `*` there, checked, and nothing else. The GORM
and Bun adapters are unaffected.

To find the calls, search for `Having(orm.`, and for the methods above — and
`gpa.Fields`, `gpa.Select`, `gpa.GroupBy`, `gpa.OrderBy` and `gpa.Where` —
given a string with a parenthesis, a space or an operator in it. A test suite
that runs those queries reports each one, by name, the first time it runs.

### Framework v0.7.0 — `lemmego cache-clean` and `LEMMEGO_SCAFFOLD_SOURCE` are removed

**The CLI has no scaffold cache, so the command that cleared it is gone.**
`lemmego new` generates from the scaffold compiled into the CLI, and has
since v0.2.1; the code that once downloaded a newer scaffold into
`~/.cache/lemmego/scaffold` had not run since, and is removed with
everything that served it:

- `lemmego cache-clean` is an unknown command. Remove it from any script
  that calls it. To reclaim the space an older CLI used, delete
  `~/.cache/lemmego/scaffold` yourself.
- `LEMMEGO_SCAFFOLD_SOURCE` is no longer documented or set anywhere. Nothing
  read it, so setting it changed nothing before and changes nothing now;
  drop it from your scripts and CI.

A new scaffold reaches you with a new CLI: `lemmego upgrade`.

### Framework v0.7.0 — a suspended or archived tenant answers 404

**A tenant whose status does not serve was still served from its host.**
`Status.Serves` was checked only when `Scoped` authorised a caller, so a
`suspended` or `archived` tenant's subdomain or verified customer domain
answered every route outside `Scoped` — its sign-in page, its public pages,
anything reading `provider.Selected` — and where `Scoped` did refuse it, it
answered 400 rather than the 404 of a missing tenant.

Now the provider refuses such a tenant when it resolves the request — from
its host, a customer domain or a header — with the same 404 as a tenant that
does not exist, and `tenancy.Select` returns `tenancy.ErrUnavailable` for it
as `Confirm` and `Authorize` do. `active`, `delinquent` and `provisioning`
tenants are served as before.

If something of yours must still reach such a tenant:

- **A page on the tenant's own host** — the owner's reactivation or billing
  page — set `AdmitUnavailable` on the provider to admit it. `Scoped` still
  checks membership.
- **Anything that does not arrive on the tenant's host** — an operator
  console, a deletion job, a billing webhook — and that called
  `tenancy.Select` or `Authorize`, call `tenancy.SelectAnyStatus` and
  `tenancy.ConfirmAnyStatus` instead. Code that calls your `Registry`'s
  `Lookup` directly is unaffected.
- **A test that expected 400 from `Scoped`** for a suspended tenant now gets
  404.

See [Suspended and archived tenants](/docs/tenancy/#suspended-and-archived-tenants).

### Framework v0.7.0 — `UpdateAll` reads the old row on MySQL too

**On MySQL and MariaDB an `UpdateAll` expression could read a value the same
statement had just written.** MySQL applies assignments left to right and the
ORM wrote them alphabetically, so in
`{"n": orm.Expr("n + 40"), "status": orm.Expr("CASE WHEN n = 2 …")}` the
`CASE` saw the new `n` on MySQL and the old one on PostgreSQL and SQLite.

Every database now reads the row as it was: on MySQL, an assignment that
reads another assigned column is written before it. Two assignments that read
each other — `{"a": orm.Expr("b"), "b": orm.Expr("a")}` — cannot be ordered
that way, and now return an error on MySQL instead of running; split them
into two statements. If you relied on MySQL reading the new value, write the
new value's expression out instead. `UpdateSet` is the same.

### Framework v0.7.0 — a MariaDB server needs `DB_DRIVER=mariadb`

**If your database is MariaDB, set `DB_DRIVER=mariadb` in the same deploy
that brings v0.7.0.** With `DB_DRIVER=mysql` the ORM writes MySQL 8's SQL,
and this release adds statements MariaDB does not accept in that form:

- `orm.Inserted(column)` in `UpsertBatch` and `UpsertExpr` names the
  incoming row through MySQL's row alias, `INSERT … AS orm_new ON DUPLICATE
  KEY UPDATE`, which MariaDB refuses as a syntax error (1064). Every upsert
  that uses it fails.
- `ForShare()` writes `FOR SHARE`, and `ForUpdateOf` writes `FOR UPDATE OF`;
  MariaDB has neither.
- `MaxExecutionTime` puts a `MAX_EXECUTION_TIME` hint on the `SELECT`.
  MariaDB ignores the hint, so the statement runs for as long as it takes.

With `DB_DRIVER=mariadb` the connector uses `orm.MariaDB()`, which writes
`VALUES(column)`, `LOCK IN SHARE MODE` and `SET STATEMENT
max_statement_time=… FOR`, and refuses `ForUpdateOf` with
`orm.ErrUnsupported`. Nothing else changes: the queue, sessions, OAuth2 and
the scratch databases of `apptest.WithScratchDB()` treat `mariadb` as MySQL.
The MariaDB dialect needs MariaDB 10.6 or later for `SkipLocked`, which the
queue's SQL driver uses to claim jobs; it is tested against MariaDB 10.11.

### Framework v0.7.0 — the database server is checked against `DB_DRIVER` at boot

**An application on MariaDB with `DB_DRIVER=mysql` no longer boots.** It used
to boot and then fail on the particular queries above; now every connector —
the ORM's, GORM's and Bun's, and the GORM and Bun GPA adapters — asks the
server what it is when it opens its pool, one `SELECT VERSION(),
@@version_comment` per boot, and refuses a driver that does not match:

```text
ormconnector: connection "mysql": the database server is MariaDB 10.11.20,
but DB_DRIVER is mysql; set DB_DRIVER=mariadb. MariaDB refuses the SQL the
MySQL dialect writes for upserts (INSERT … AS orm_new) and shared locks
(FOR SHARE, FOR UPDATE OF), and ignores its statement time limit
(MAX_EXECUTION_TIME)
```

`DB_DRIVER=mariadb` against a MySQL server is refused the same way, naming
`DB_DRIVER=mysql`. So is a server older than the dialect needs: MySQL 8.0.19,
the first with the row alias the upserts write, and MariaDB 10.6, the first
with `SKIP LOCKED`. The error matches `dbserver.ErrMismatch` or
`dbserver.ErrTooOld` from `lemmego.org/db/dbserver`.

Set `DB_DRIVER` to what the server is, and run `go run ./cmd/app
config:check` against each environment before the deploy: it now asks the
server too, and reports a mismatch as a `DB_DRIVER` problem. A server it
cannot reach is a warning there, not a failure, and the boot check does not
refuse one either — the database being down is not a configuration to fix,
and every query reports it — so it logs a warning and checks again on the
next boot. `migrate` checks before it migrates, so a deploy that migrates
first stops there, with the same instruction.

Nothing else here needs action:

- **`migrate` opens `DB_DRIVER=mariadb`.** It passed the driver to
  `database/sql` as written, and no driver registers `mariadb`, so it exited
  with `unknown driver`; an alias opens through its dialect's driver now.
- **The GORM and Bun connectors and GPA adapters open `DB_DRIVER=mariadb`.**
  They refused it as an unsupported driver. On MariaDB a `gpa.LockForShare`
  read is `LOCK IN SHARE MODE` through both adapters; the Bun adapter wrote
  `FOR SHARE`, which MariaDB refuses.

### Framework v0.7.0 — `UpsertBatch` refuses a repeated key when an assignment reads the stored row

**Combine the rows that share a key before an `UpsertBatch` whose
assignments read the stored row.** A batch collapses rows with the same
conflict values into the last one, which an overwriting assignment —
`orm.Inserted`, a constant — makes harmless. An assignment such as
`orm.Expr("hits + ?", 1)` is not overwriting: the collapsed batch applied
the last row only, and the others' contributions were lost without a word.
When any assignment reads the stored row — `orm.Added`, or an expression
naming one of the model's columns — a batch repeating a key now returns an
error matching `orm.ErrDuplicateConflictKeys` and writes nothing. Sum the
rows per key first; see
[Adding to what is stored](/docs/orm/writes#adding-to-what-is-stored).

### Framework v0.7.0 — name the connector and GPA adapter imports

**Import `lemmego.org/connectors/orm` as `ormconnector`.** Its package name
is not its path's last element, and goimports treats an unnamed import as
`orm`: in a file that also imports `lemmego.org/orm` it adds a second, named
import of the connector beside the first, and the file no longer compiles.
Write the name on each of these, in your own code and in anything you
generated from the scaffold:

```go
ormconnector "lemmego.org/connectors/orm"
gormconnector "lemmego.org/connectors/gorm"
bunconnector "lemmego.org/connectors/bun"
gpaorm "lemmego.org/gpa/adapters/orm"   // and gpagorm, gpabun, gpamongo, gparedis
```

A project generated with GORM or the ORM through GPA has an unnamed one in
`internal/repos/repo.go`. `review-code` lists every unnamed import as
`import-name`, with the line to write.

### Framework v0.6.0 — a smaller `App`, and `c.Validate` is generic

**`PopulateRoutes` moved from `app.App` to `app.AppEngine`.** Building the
routing table is part of the application's lifecycle, with `Boot` and
`Shutdown`; a handler, route callback or provider holding an `app.App` has no
reason to call it. The engine `app.Configure` returns still has it, so
`engine.PopulateRoutes()` compiles as before.

What breaks is a call on an `app.App` — in practice a console command that
lists routes, since that is what a command is handed. Ask the application
behind it:

```go
// Before
a.PopulateRoutes()

// Now
if p, ok := a.(app.RoutePopulator); ok {
    p.PopulateRoutes()
}
```

A new project, and an existing one that never called it, has nothing to do.
A test double implementing `app.App` may drop its `PopulateRoutes` method.

**`c.Validate` takes a type, not a value.** `c.Validate(&body) error` is now
`c.Validate[T]() (T, error)`, short for `c.Inputs().Validate[T]()`, and
`app.RequestBodyValidator` declares only `Validator()`. An input whose
`Validate` takes no context — the `req.Validator` the old method took — is
still accepted:

```go
// Before
var body CreatePostInput
if err := c.Validate(&body); err != nil {
    return err
}

// Now
body, err := c.Validate[CreatePostInput]()
if err != nil {
    return err
}
```

`c.Inputs().Validate[T]()` is unchanged.

**`App` loses `Session()`, `Bootstrapped()` and `Env(name)`.** Nothing outside
the framework called them. Their replacements:

| Before | Now |
| --- | --- |
| `a.Session()` | `sess, ok := app.Lookup[*session.Session](a)` — or `app.Get`, which panics as `Session()` did when there is none |
| `a.Env("staging")` | `a.Config().Env == "staging"` |
| `a.Bootstrapped()` | nothing: `Boot` returning nil is the answer |

A test double implementing `app.App` may drop all three.

**`GetHealthChecker()` is now `HealthChecker()`.** The old name still works on
`app.App` in v0.6.0 and is deprecated; v0.7.0 removes it. Rename the
call in `internal/routes/health.go`:

```go
checker := a.HealthChecker() // was a.GetHealthChecker()
```

A type implementing `app.App` needs both methods for v0.6.0.

**`app.Get`, `app.Lookup` and `app.RequireConfig` take an
`app.ServiceSource`** — anything with `Services()` — rather than an `app.App`.
Every call compiles as before, and passing a Context now compiles too:
`app.Lookup[*session.Config](c)`. Only a reference to one of them as a function
value of type `func(app.App) …` needs a wrapper. Likewise
`observeevents.Watch` takes the `app.EventEmitter` it registers on.

### Framework v0.5.0 — database sessions import their store

With `SESSION_DRIVER=database`, the store for your database is now its own
package, registered by importing it, so an application links only the store it
uses. Add the one for your dialect next to your database driver's import, in
`bootstrap/providers.go`:

| Database | Import |
| --- | --- |
| PostgreSQL | `_ "lemmego.org/providers/session/postgresstore"` |
| MySQL | `_ "lemmego.org/providers/session/mysqlstore"` |
| SQLite or libSQL | `_ "lemmego.org/providers/session/sqlite3store"` |

Without it the application fails to boot with an error naming the package to
import. Nothing else changes: the table, the settings and the provider order
are the same. See [the database driver](/docs/session#database).

### Framework v0.5.0 — `app.Context` is a concrete type

`app.Context` was an interface with one implementation. It is now an alias for
a pointer to that implementation, `*app.Ctx`:

```go
type Context = *Ctx
```

Handlers, middleware, `app.Handler`, `func(c app.Context) error` values and
every method call compile and behave as before. What breaks, and the fix:

- **A type that implements `app.Context`** — in practice a test double that
  embeds it and overrides a few methods — no longer compiles, because there is
  no interface to implement. Build a real request instead:

  ```go
  // Before
  type fakeContext struct {
      app.Context
      values map[string]any
  }
  func (f *fakeContext) Get(key string) any { return f.values[key] }

  // Now: a real context over a recorder
  r := httptest.NewRequest(http.MethodGet, "/", nil)
  c := app.NewContext(application, httptest.NewRecorder(), r)
  c.Set("user", user)
  ```

  Give `NewContext` an application with a session registered, and a request
  whose context `session.Load` returned, when the code under test reads the
  session. For a whole request, an `apptest` route test is simpler still.
- **`c.(T)` or a type switch on a Context** does not compile: it is not an
  interface value. Drop the assertion; the methods are on `*app.Ctx`.
- **`Context` embedded in an interface of your own** does not compile. Embed
  the smaller interfaces it was made of — `app.GetSetter`, `app.HttpProvider`,
  `app.HttpResponder` and the rest — which remain, and which `*app.Ctx`
  satisfies.
- **A nil check** reads the pointer: a nil `app.Context` is nil. (A typed nil
  could not reach you before, since the implementation was unexported.)

Nothing new is callable on a context beyond what the interface offered: the
handful of helpers the implementation had besides are no longer exported.

### Framework v0.5.0 — a missing record is a 404, a login does not say which emails have accounts, and `c.JSON` takes any value

**`orm.ErrNotFound` answers 404.** A handler that returns it — as it is, or
wrapped with `%w` — gets your error map's 404 handler, exactly as if it had
returned `app.ErrNotFound`: the 404 page, the JSON body or the Inertia
redirect, by content negotiation. It used to be a 500, logged as a failed
request. Any error with a `NotFound() bool` method returning true is treated
the same way; one that already carries a status (`app.ErrForbidden`) keeps
it. If a test asserts a 500 for a missing record, it now gets 404; a handler
that checks `errors.Is(err, orm.ErrNotFound)` itself behaves as before.

**A login no longer says which emails have accounts.** The `POST /api/login`
a project is scaffolded with answered an unknown email differently from a
wrong password — a 500, which would be a 404 after the change above — and
said why a login failed. A new project answers both with the same 422,
`{"message":"login failed: invalid credentials"}`, and `auth.Login` spends
the same password comparison on either, so the response time does not tell
them apart either. An existing project keeps its old login until you change
the handler — it answers early, before `auth.Login` can spend that
comparison — so change it to hand `Login` a nil account:

```go
// internal/repos/user_repo.go — nil for an email nobody has
func (r *UserRepository) ForLogin(ctx context.Context, email string) (auth.UserProvider, error) {
    user, err := r.FindByEmail(ctx, email)
    switch {
    case errors.Is(err, orm.ErrNotFound): // gorm.ErrRecordNotFound, sql.ErrNoRows, gpa.IsNotFound(err)
        return nil, nil
    case err != nil:
        return nil, err
    }
    return user, nil
}

// internal/routes/api.go
account, err := repos.User(a).ForLogin(c.RequestContext(), input.Email)
if err != nil {
    return err
}
result := auth.Login(c, account, input.Email, input.Password)
if result.Err != nil {
    return c.Error(http.StatusUnprocessableEntity, errors.New("login failed: invalid credentials"))
}
```

`auth.Login` now accepts a nil `UserProvider`, or a typed nil such as a
`(*models.User)(nil)` a repository returned, and fails it with
`ErrUsernameMismatch` after a comparison against a decoy hash made at
`BCRYPT_ROUNDS`; a typed nil used to panic. Once the handler answers with
one message, a client that read the reason out of the old one
(`password mismatch`, `username mismatch`) no longer gets it.

`orm.ErrNotFound` is no longer an `errors.New` value but one of its own type.
`errors.Is` and `==` match it as before; only `%T` prints differently.

**`c.JSON` takes `any`.** `JSON(body app.M)` is now `JSON(body any)`, on
`app.Context` and on `app.HttpResponder`, so a struct or a slice can be
written without copying it into a map. Every call compiles as it is and
writes the same bytes and headers. What breaks is code that implements
`app.HttpResponder` itself, or uses the method value as a
`func(app.M) error`: change the parameter to `any`.

### Framework v0.4.0 — typed configuration, and applications that share a process

Configuration is typed and belongs to the application. Every framework module
reads its own environment variables into a typed `Config` once, at startup,
before any provider opens a connection, and every variable that is missing or
cannot be read is reported together. Your application's own settings are one
typed struct, `configs.Settings`. There is no string-keyed configuration map
any more, and nothing configuration-related is process-wide, so two
applications in one process — every test suite — do not share settings, and
route tests can run in parallel.

Read [Configuration](/docs/configuration) for the model this section moves you
to. Then work through the steps below in order. If you tracked the framework's
main branch before this release and adopted `configs.All()`,
`config.FromContext`, `c.Config().String(...)` or `apptest.WithConfig(...)`,
those are gone too, and the same rows apply to them.

#### Before you deploy

Behaviour your production environment can notice, even when the code compiles:

- **Run `go run ./cmd/app config:check` against each environment** —
  production, staging, CI — before you deploy. It reads everything, opens
  nothing, and exits 1 with the full list of problems.
- **A value that cannot be read stops the boot.** Logging, mail, media,
  Inertia, observe and i18n used to warn and fall back; a bad `LOG_LEVEL`,
  `MAIL_PORT`, `MEDIA_MAX_BYTES`, `INERTIA_SSR` or `OBSERVE_SAMPLE` now
  refuses to start. A module's parsing cannot be relaxed
  from your application; fix the value.
- **An empty value is unset.** `FOO=` gives `FOO`'s default. If you set a
  variable to empty to turn a non-empty default off — `CACHE_PREFIX=`,
  `MAIL_FROM_NAME=` — it no longer does; use a `Configure` hook.
- **Every other value is literal.** `null` and `none` are strings, not unset:
  `CACHE_PREFIX=null` is the prefix `null`.
- **The database defaults to SQLite.** With neither `DB_CONNECTION` nor
  `DB_DRIVER` set, the application opens `./storage/database.sqlite`. Make sure
  production sets them; `config:check` cannot tell an intended SQLite from a
  forgotten variable.
- **The pool settings are applied.** The connectors ignored
  `DB_MAX_OPEN_CONNS`, `DB_MAX_IDLE_CONNS` and `DB_CONN_MAX_LIFETIME`; they, and
  the new `DB_CONN_MAX_IDLE_TIME`, now size the pool. Check the values in your
  environment are ones you want enforced. On Postgres the defaults are 100 open, 10 idle and a two-hour
  lifetime.
- **A `Configure` hook beats `MEDIA_DISK`.** The media disk set in code used to
  lose to the environment; it now wins, as every hook does. `INERTIA_SSR` still
  beats code, and server-side rendering is on unless `INERTIA_SSR=false`.
- **Session defaults are the scaffold's:** a 120-minute lifetime, a cookie
  named `lemmego_session`, the file driver. An application that never
  configured sessions used a cookie named `session` and a 24-hour lifetime;
  set `SESSION_COOKIE` and `SESSION_LIFETIME` to keep them, or everybody is
  signed out once.
- **`SESSION_LIFETIME`** takes a duration (`120m`) or bare minutes (`120`).
  The queue's `TASKER_*_SEC` and `_HOURS` variables keep their units.
- **The Vite hot file is still refused in production.** A deployed
  application with `public/hot` does not boot; a test App does.

#### Step 1: delete the module configuration files

The framework's modules read their own variables, so
`internal/configs/app.go`, `database.go`, `session.go`, `filesystems.go`,
`cache.go`, `tasker.go`, `keyvalue.go`, `mail.go`, `search.go` and any config
file you published from a module (`publish --tags=cache-config`,
`queue-config`, `search-config`, `oauth2-config`) go, with the `config.Set`
calls in their `init` functions. Those tags no longer exist.

For each value one of those files set:

- a value read from a variable with a default — `MustEnv("CACHE_TTL", 3600)` —
  needs nothing: the module reads the same variable. Check the variable name
  and default on the module's page;
- a literal that differs from the module's default goes in `.env`, or in a
  [`Configure` hook](/docs/configuration#changing-a-modules-configuration-in-code)
  when it is a decision rather than a fact about the machine;
- a key your own code read — `app.test_mode`, `app.domain` — becomes a field of
  `configs.Settings` in step 2.

`.env.example` is now the catalogue of every variable your project can set.
Copy the lines for the modules you use from a freshly generated project
(`lemmego new`).

#### Step 2: your settings in `configs.Settings`

Create `internal/configs/configs.go` with your application's settings, and
turn every `config.MustEnv` your code relied on into a field:

```go
// Before — internal/configs/app.go
func init() {
    config.Set("app", config.M{
        "name":      config.MustEnv("APP_NAME", "Lemmego"),
        "domain":    config.MustEnv("APP_DOMAIN", "localhost"),
        "test_mode": config.MustEnv("TEST_MODE", false),
    })
}

// Now — internal/configs/configs.go
type Settings struct {
    AppDomain string
    TestMode  bool
}

func New(env *config.Env) Settings {
    return Settings{
        AppDomain: env.String("APP_DOMAIN", "localhost"),
        TestMode:  env.Bool("TEST_MODE", false),
    }
}

func From(ctx context.Context) *Settings { return app.GetFrom[*Settings](ctx) }
```

`APP_NAME`, `APP_URL`, `APP_ENV` and the other `APP_*` variables are the
framework's, in `app.Config`; do not copy them. A variable that must be set is
`env.Require("STRIPE_SECRET_KEY")`, reported with every other problem.

#### Step 3: `main` and the provider list

```go
// Before
import _ "example.com/my-project/internal/configs"
webApp := app.Configure(app.WithConfig(config.GetAll()))

// Now
import "example.com/my-project/internal/configs"
webApp := app.Configure(app.WithSettings(configs.New))
```

A provider built from an environment variable in `LoadProviders` reads it in
the configure phase instead:

```go
// Before
if config.MustEnv("APP_ENV", "development") != "production" {
    providers = append(providers, &lemmegomcp.Provider{})
}
&pay.Provider{Gateway: stripe.New(stripe.Config{SecretKey: config.MustEnv("STRIPE_SECRET_KEY", "")})}

// Now
app.When(func(c *app.ConfigContext) bool { return !c.App().InProduction() }, &lemmegomcp.Provider{}),
app.Lazy(func(c *app.ConfigContext) app.Provider {
    return &pay.Provider{Gateway: stripe.New(stripe.Config{SecretKey: c.Env().String("STRIPE_SECRET_KEY", "")})}
}),
```

A module configured through a provider field moves to its `Configure` hook:

| Before | Now |
|---|---|
| `&cache.Provider{Config: &cache.Config{...}}`, and the same `Config` field on the queue, search and OAuth2 providers | `Configure: func(cfg *cache.Config, c *app.ConfigContext) { ... }` |
| `cache.DefaultConfig()`, `queue.DefaultConfig()`, `oauth2.DefaultConfig()` returning a pointer | they return a value |
| `&logger.Provider{Options: log.Options{...}}` | `LOG_*`, or `Configure func(*logger.Config, …)`; `Console`, `Colour` and `Extra` stay fields |
| `&mail.Provider{From: ..., Templates: ...}` | `MAIL_FROM_ADDRESS`, `MAIL_FROM_NAME`, `MAIL_TEMPLATES`, or `Configure func(*mail.Config, …)`; `MAIL_MAILER` names a transport registered by a blank import of `lemmego.org/mail/transports` |
| `auth.Opts{JwtSecret, JwtExpiration, LoginRoute, HomeRoute, AppURL, DisableSession}` | `auth.Config`: `JWT_SECRET` (default `APP_KEY`), `JWT_EXPIRATION`, `AUTH_LOGIN_ROUTE`, `AUTH_HOME_ROUTE`, `AUTH_DISABLE_SESSION`, or `auth.Provider.Configure`; `Opts` keeps `JwtClaims`, `UserLoader` and the social sign-in fields |
| the broadcast provider's `AllowedOrigins` | `BROADCAST_ALLOWED_ORIGINS` (default `APP_URL`), or `Configure func(*provider.Settings, …)` |
| the observe provider's `Enabled`, `RoutePrefix`, `Retention`, `Profile`, `Source`, `IgnorePaths`, `RecordBodies`, `RecordDashboard`, `MaxBodyBytes` | `OBSERVE_*`, or `Configure func(*provider.Config, …)`; `Store`, `DashboardAuth`, `Sampler`, `Sinks` and `Options` stay |
| the i18n provider's `Supported`, `Path`, `CookieName`, `QueryKey`, `CountryHeader` | `I18N_*`, or `Configure func(*provider.Config, …)` |
| the media provider's `Disk`, `MaxPixels`, `MaxBytes`, `Quality` | `MEDIA_*`, or `Configure func(*provider.Config, …)` |
| `inertia.WithSSR()` in the Inertia provider's `Options` | nothing: rendering is on by default; `INERTIA_SSR=false` turns it off |
| `inertia.Config` (the option set) | renamed `inertia.Setup`; `inertia.Config` is the provider's configuration, `INERTIA_*` |
| a connector's `Config gpa.Config` | `DB_*`, or `Configure func(*db.Config, …)`; `Connection` picks a named connection; `ormconnector.Connect` takes a `db.ConnectionConfig` |
| `fs.NewFileSystem()` | `fs.NewFileSystem(cfg *fs.Config)`; an S3 disk is `s3.DiskFromEnv(c.Env(), "AWS")` in the fs provider's `Configure` |
| `seo.Defaults` registered by value | `*seo.Defaults`, starting from `APP_URL`, `APP_NAME` and `APP_ENV` |
| queue intervals in seconds and hours as `int` | `time.Duration` fields on `queue.Config`; `TASKER_WORKERS` takes `3` or `default=3,mail=2` |

#### Step 4: reading configuration at runtime

| Before | Now |
|---|---|
| `config.Get("app.name", "Lemmego")`, `a.Config().Get("app.url")` | `c.Config().Name`, `a.Config().URL` — `app.Config` is typed |
| `config.Get("app.test_mode", false)` in a handler | `configs.From(c.RequestContext()).TestMode` |
| `config.Get(...)` in a model hook, job or command | `app.ConfigFrom(ctx)`, `configs.From(ctx)`, or `app.GetFrom[*cache.Config](ctx)` for a module's |
| `a.Config().Get("app.domain")` in a provider | `app.Lookup[*configs.Settings](pc)` |
| `config.Get("session.cookie")` and other module keys | `app.Lookup[*session.Config](a)` |
| `app.InProduction()`, `app.Env("production")` | `a.InProduction()`, `c.Config().InProduction()`, `c.Config().Env` |
| `utils.ModelPath()` and the other path helpers, `app.ResolvedPaths()` | `a.Config().Paths.ModelPath` |
| `os.ReadFile("resources/...")` relative to the working directory | `os.ReadFile(app.ConfigFrom(ctx).Path("resources/..."))` |

`configs.From`, `app.GetFrom` and `app.ConfigFrom` panic on a context with no
application on it. Pass the context you were given — `c.RequestContext()`, a
job's or command's `ctx`, `a.Ctx()` in a test — not `context.Background()`.

The package-level helpers that reach a service now take, or use, the
application on the context:

| Before | Now |
|---|---|
| `cache.Tags("users")` | `cache.Tags(ctx, "users")` |
| `cache.NewLock("report", time.Minute)` | `cache.NewLock(ctx, "report", time.Minute)` |
| `mail.Global()`, `notify.Global()`, `pay.Global()` in request code | `mail.From(ctx)`, `notify.From(ctx)`, `pay.From(ctx)` |
| `observe.Default()` | `observe.RecorderFor(ctx)` |

`cache.Put`, `mail.Send`, `queue.Dispatch`, `notify.Send` and
`i18n.FromContext` keep their signatures and use the context's application
first, falling back to the process default.

#### Step 5: tests

| Before | Now |
|---|---|
| `apptest.WithConfig(config.GetAll())` and the blank import of `internal/configs` | `apptest.WithSettings(configs.New)` |
| `config.Set("app.test_mode", true)` | `apptest.WithEnv(map[string]string{"TEST_MODE": "true"})` or `apptest.Override(func(s *configs.Settings) { s.TestMode = true })` |
| `t.Setenv("CACHE_DRIVER", "memory")` | `apptest.WithEnv(map[string]string{"CACHE_DRIVER": "memory"})` |
| `config.Set(...)` before calling a hook or a job directly | `a.Ctx()` of an App booted with the settings you want |
| `apptest.WithWorkingDir(dir)` | `apptest.WithProjectRoot(dir)` |
| `apptest.WithoutChdir()` | nothing: `New` no longer changes the working directory; `apptest.WithChdir()` opts back in |
| `os.ReadFile("../../public/...")` in a test | `os.ReadFile(a.App().Config().Path("public/..."))` |

`New` finds the project root from `go.mod` once and gives every App
`app.Config.Root`, migrates a scratch database for its own dialect rather than
setting `DB_DRIVER`, and boots each App with `app.WithSharedProcess()`, so an
App does not replace another's process-wide defaults. That makes `t.Parallel()`
safe for route tests; see
[Running tests in parallel](/docs/testing#running-tests-in-parallel) for what
still keeps a test sequential.

`apptest.Override` that nothing resolves, and any configuration problem, fails
the test at boot.

#### Other changes

- **`req.BodyLimiter`** is `MaxBodyBytes(ctx context.Context) int64`, called
  with the request's context, so an input's limit can be one of your settings:
  `return configs.From(ctx).ReplayMaxBytes`. Add the parameter to every
  implementation.
- **A provider wrapping another** — holding a module's provider and calling its
  `Provide` — implements `Unwrap() app.Provider` returning it, or forwards
  `LoadConfig`. Otherwise the wrapped module's configuration is never resolved
  and its `Provide` fails with `app.ErrConfigNotResolved`. A module provider of
  your own reads its configuration with `app.RequireConfig[T](a, "name")`.
- **Module authors** resolve a configuration with `app.ResolveConfig` in a
  `LoadConfig(c *app.ConfigContext)` method; see
  [Configuration for module authors](/docs/configuration#configuration-for-module-authors).
- **`migration.Migrate(db, dialect)`** runs `Init` and `Up` as one step that
  concurrent callers take turns at, and `migration.CreateFor`, `AlterFor` and
  `DropFor` render for a named dialect. A migration of your own that reads
  `DB_DRIVER` to choose its DDL reads `migration.GetMigrator().Dialect()`
  instead. Observe's published migration does; a copy you published earlier
  reads `DB_DRIVER` in `recordedAtPrecision`, which matters only to a test
  migrating a scratch database of another dialect. Change your copy as the new
  one is written if you have such a test; it has already run everywhere else.
- **`inertia.SetStrictSSR` and `inertia.StrictSSR`** are methods on
  `*inertia.Inertia`; `apptest.WithStrictSSR()` sets an App's own.
- **`inertia.Config.AllowHotFile`** lets a production application boot with
  `public/hot` present. Only apptest sets it.
- **The MCP `config` tool** reports every resolved configuration keyed by its
  type, such as `session.Config.Cookie.Name`, with secrets withheld.
- **`config:check` and `config:paths`** run without starting any provider.

**Removed:** `config.Configuration`, `config.M`, `config.New`,
`config.NewContext`, `config.FromContext`, `config.MustEnv`, `config.Set`,
`config.Get`, `config.GetAll`, `config.GetInstance`, `app.WithConfig`,
`apptest.WithConfig`, `apptest.WithWorkingDir`, `apptest.WithoutChdir`,
`app.InProduction`, `app.Env`, `app.ResolvedPaths`, `utils.ConfigPath` and the
other path helpers, the package-level `inertia.SetStrictSSR` and
`inertia.StrictSSR`, and the `ConfigStub`/`TagConfig` config publishables of
cache, queue, search and OAuth2.

**Also new in v0.4.0: `BCRYPT_ROUNDS`.** `utils.Bcrypt` called without a cost
reads it from `BCRYPT_ROUNDS` — 10 when unset, so nothing changes unless you
set it, and clamped to 4..31 — and a test binary importing `apptest` sets it to
4 when nothing else has, which makes password hashing in tests about 60 times
cheaper. Existing hashes keep verifying. Check that `.env` does not set it if
your tests read `.env`; see [Testing](/docs/testing#password-hashing-is-cheap-in-tests).

## Additive changes

### Framework v0.8.0 — typed abilities, console helpers and the broadcast heartbeat setting

- **Typed abilities**: `var PostUpdate = authz.Define("post.update", rule)` and
  `authz.DefineGate`, asked through the value —
  `policies.PostUpdate.Authorize(c, post)`, `Can`, `Explain`; `Allowed` for a
  gate — with the resource type checked by the compiler. A defined ability
  needs no registration, and its name keeps working with the string functions,
  `Gated` and `Owns`. `authz.Register`, `Gate` and the string checks are
  unchanged. A project generated before can move
  `internal/policies/policies.go` to `Define` as a new project has it: replace
  each `authz.Register(r, Name, rule)` with `var Name = authz.Define("name", rule)`
  and the calls `authz.Authorize(c, policies.Name, x)` with
  `policies.Name.Authorize(c, x)`. See [Authorization](/docs/authz/#define-an-ability).
- **Console helpers**: `console.From(cmd)` (`lemmego.org/cmder/console`) gives
  a command `Success`, `Info`, `Warn`, `Error`, `Table`, `Confirm`, `Ask`,
  `Choose` and `Progress`, coloured only on a terminal. `lemmego gen command`
  writes commands that use it. See [the CLI](/docs/cli/#lemmego-gen-command-name).
- **`BROADCAST_HEARTBEAT`** sets how often an idle broadcast connection is
  written to (default `15s`, at least `1s`); `broadcast.Config.Heartbeat` in
  code still wins. A stream that ends is no longer logged as a failed request
  with a superfluous `WriteHeader`. See [Broadcasting](/docs/broadcast/#choosing-a-transport).

### Framework v0.8.0 — `broadcast.Publish`, events that broadcast themselves, presence channels, notification defaults and the migration timeout

- **`broadcast.Publish(c, channel, event)`** publishes through the
  application's hub found from the context, under the event's type name
  (`BroadcastAs` overrides) with its JSON as the payload (`BroadcastWith`
  overrides); `broadcast.PublishAs(c, channel, name, payload)` names it.
  `broadcastprovider.Get` with `NewEvent` and `hub.Publish` keep working. See
  [Broadcasting](/docs/broadcast/#publish-an-event).
- **Events that broadcast themselves**: an event type with
  `BroadcastOn() []broadcast.Channel` is published to those channels whenever
  it is dispatched, after its listeners, and inside an `orm.Transaction` only
  once it commits.
- **Presence channels**: `presence-…` channels, authorized by the provider's
  `Presence(pattern, func(c, params) (broadcast.Member, error))`, with `here`,
  `joining` and `leaving` in the client and `usePresence` for React and Vue.
  Members are shared between replicas on the redis bus. Copy
  `broadcast/client/broadcast.ts` and `useBroadcast.ts` (or
  `useBroadcastVue.ts`) from the module over `resources/js/lib/` to use them.
- **`broadcasttest.Fake(a)`** records publishes: `AssertBroadcast[E]`,
  `AssertBroadcastTimes[E]`, `AssertNotBroadcast[E]`, `AssertNothingBroadcast`.
- **`&notifyprovider.Provider{}`** with no `Channels` builds the database
  channel and its inbox, mail and broadcast from the services registered, and
  `notifyprovider.Inbox(a)` returns the inbox. A project generated before can
  replace `internal/plugins/notifications.go` and `&plugins.NotificationsProvider{}`
  with it, and read the inbox with `notifyprovider.Inbox` instead of
  `plugins.Inbox`; the provider it has keeps working, since `Channels` set
  explicitly replace the defaults. The mail channel now sends to a
  recipient's `Email` field when it has no `MailAddress` method. See
  [Notifications](/docs/notifications/#wire-it-up).
- **The migration timeout** is `MIGRATION_TIMEOUT` (or `--timeout` on `up`,
  `down` and `fresh`; `0` for none), and its default is ten minutes rather
  than the 30 seconds it was fixed at. A deployment that relied on a run
  failing after 30 seconds sets `MIGRATION_TIMEOUT=30s`. See
  [The timeout](/docs/migrations/running-migrations#the-timeout).

### Framework v0.8.0 — `migration.Add`, steps and schema shortcuts

- **`migration.Add(name, up, down)`** registers a migration from a
  package-level `var _ =`, the name written once; its leading digits are the
  version. `migration.AddIn(path, …)` registers in a migration set.
  `lemmego g migration` and `migrate create` write this shape. See
  [Writing migrations](/docs/migrations/writing-migrations).
- **Steps**: a `*Schema` from `Create`, `Alter` or `Drop` is one, and so are
  `migration.SQL(statements…)`, `migration.SQLFor(fn)`, `migration.Steps(…)`
  and `migration.Func`. `Migration.Name` holds the full name.
- **Shortcuts**: `t.ID()`, `t.Timestamps()` and `t.SoftDeletes()`;
  `ForeignID(...)` returns a `*migration.ForeignKey` with `Nullable()`,
  `Constrained(table)`, `CascadeOnDelete()`, `NullOnDelete()`,
  `RestrictOnDelete()` and `CascadeOnUpdate()`. See
  [Schema builder](/docs/migrations/schema-builder).

Migrations registered with `migration.GetMigrator().AddMigration` keep
working; nothing needs rewriting. To rewrite one, keep its version as the
name's prefix — `Version: "20250706000001"` in a file named
`20250706000001_create_users_table.go` becomes
`migration.Add("20250706000001_create_users_table", up, down)` — and a
database that applied it recognises it as applied. An up function you already
have is a step as `migration.Func(mig_20250706000001_create_users_table_up)`.

A project generated before keeps its sessions, remember-me and notifications
migrations as written for the database chosen then; regenerated ones choose
their DDL when they run, with `migration.SQLFor`.

### Framework v0.8.0 — flash messages, remember-me, sign-in events and `RestartBrowser`

- **Flash messages**: `c.Flash(key, value)` for the next request,
  `c.Flashed[T](key)` to read one, `c.FlashNow` for the page this request
  renders, `c.Reflash()` to carry one over another redirect, and
  `app.FlashTo(ctx, key, value)` and `app.Flashes(ctx)` for code holding a
  context. An Inertia page receives the flash as `page.flash` and a `res`
  template as `.flash`; `inertia.SetFlashValue` writes to the same place
  (`session.FlashKey`). See [Session → Flash messages](/docs/session#flash-messages).
- **Remember me**: `auth.Remember(true)` on `Attempt` or `LoginAs`, the
  `remember_token` cookie, `AUTH_REMEMBER_LIFETIME` (30 days),
  `auth.RememberTokensTable(dialect)`, `auth.Forget(c, id)`,
  `auth.Provider.RememberTokens` and the `auth.RememberStore` interface. See
  [Authentication → Remember me](/docs/security/authentication#remember-me).
- **Typed sign-in events**: `auth.LoggedIn`, `auth.LoginFailed` and
  `auth.LoggedOut`.
- **`auth`**: `auth.Users`, `auth.Account`, `auth.Attempt`, `auth.Token`,
  `auth.Using`, the optional `auth.Identifier` and `auth.Rehasher`,
  `auth.IDOf`, `auth.UsersFrom`, and `lemmego.org/auth/ormauth`.
  `lemmego gen auth-adapter --orm gorm|bun` writes the GORM or Bun adapter.
- **`apptest`**: `a.RestartBrowser()` drops the session and JWT cookies and
  keeps the rest, as a restarted browser does; `a.ForgetCookies(names...)`
  drops the cookies you name. `a.ActingAs(user)` reads a model's id through
  the application's `Users`.
- **`orm.ParseKey[T](raw)` and `orm.FormatKey(row)`** read and write a model's
  single-column primary key as a string, as a session or a token keeps it.
- **`inertia.RedirectRoute(c, name, params...)`** redirects to a named route.
- **`session.Provider.Store`** takes any `scs.Store`, and
  `lemmego.org/session/sqlstore` is usable on its own:
  `sqlstore.New(conn, opts...)`, `sqlstore.NewPool(pool, dialect, opts...)`,
  `sqlstore.Table` and `sqlstore.CleanupInterval`.

### Framework v0.8.0 — provider dependencies, the boot trace, error pages and upload limits

- `app.Needer` (`Needs() []app.Key`) and `app.Supplier`
  (`Provides() []app.Key`) on a provider; `app.KeyOf[T]()` names the service
  registered under `T`, and `Key.Optional()` orders without requiring.
  `app.ProvidedBy[T](what)`, from a package's `init`, says what provides a
  `T` for the error a missing one causes. `app.MissingNeedError` and
  `app.ProviderCycleError` are the two failures. See
  [Declaring what a provider needs](/docs/core-concepts/provider-plugin-system#declaring-what-a-provider-needs).
- `LEMMEGO_BOOT_TRACE=1` (`app.BootTraceEnv`) prints each provider's
  configuration and `Provide` time in start order, to stderr.
- `&ormconnector.Provider{Observe: true}` opens the connection through
  `observe.Wrap`.
- `search/provider.Provider.DB` left nil searches the application's
  connection when no `*sql.DB` or `search.Querier` is registered.
- `app.RegisterErrorPages(page)` and `app.ErrorPage` for HTML error pages;
  `res.ErrorPage` renders `templates/<status>.page.gohtml` and is registered
  when `lemmego.org/res` is imported.
- `app.Config.Upload` (`app.UploadConfig`), read from `UPLOAD_MAX_SIZE` and
  `UPLOAD_ALLOWED_TYPES`, with `app.DefaultUploadMaxSize` and
  `app.DefaultUploadTypes`; `app.AnyType()` for a `c.Store` call that takes
  any type; `config.Bytes` reads sizes such as `"10MB"`, `"512KB"` and
  `"1.5GB"`.

### Framework v0.8.0 — storage URLs, temporary links, `c.Store` and the disk fake

- `disk.URL(ctx, path)` and `fs.URL(ctx, disk, path)`: a served local disk's
  files under `APP_URL/storage/`, a bucket's under its `url` setting
  (`AWS_URL`, `R2_URL`, `GCS_URL`).
- `disk.TemporaryURL(ctx, path, ttl)` and `fs.TemporaryURL(...)`: presigned
  on S3-compatible storage and GCS, and a link to the signed storage route
  (`/storage/signed/<disk>/<path>`, signed with `APP_KEY`) on any other disk.
- `c.Store(field, disk, dir, app.MaxSize(n), app.FileTypes("image/*"),
  app.StoreAs(name))`, `c.StoreFile` and `c.Disk(name)`; the validator's
  `FileTypes` accepts `"image/*"`.
- `*fs.Disk` with `Get`, `Put`, `Write` (streamed), `Read`, `Stat`, `Size`,
  `Copy`, `Move`; `fs.Use(ctx, name)`; disks built on first use.
- `storagetest.Fake(a, "public")` with `AssertExists`, `AssertMissing`,
  `AssertCount`, `AssertEmpty`, `Get`, `Put`, deterministic `URL` and
  `TemporaryURL`, and `Expired` by the application's clock; `File` and
  `Field` on an apptest request build a multipart body.
- `fsystest.Driver` for a driver's own tests.

### Framework v0.8.0 — the fluent scheduler: commands, closures, overlap and one runner

- `queue.Provider.Tasks` takes `func(*scheduler.Schedule)`, and new projects
  with a queue declare their tasks in `internal/schedule`. `s.Job[*jobs.X]()`,
  `s.Command("name", args...)` and `s.Call("name", fn)` schedule a queued job,
  a console command and a closure.
- Frequencies: `EveryMinute`, `EveryFiveMinutes` and the other minute steps,
  `EveryNMinutes`, `Hourly`, `HourlyAt`, `EveryNHours`, `Daily`, `DailyAt`,
  `TwiceDaily`, `Weekly`, `WeeklyOn`, `Monthly`, `MonthlyOn`, `Quarterly`,
  `Yearly`, `Weekdays`, `Weekends`, `Days`, `At`, and `Cron` for anything
  else; `Timezone` per task.
- `Between`, `UnlessBetween`, `When`, `Skip` and `Environments`;
  `WithoutOverlapping` and `OnOneRunner`, both locking through the queue's
  driver; `Before`, `After`, `OnSuccess` and `OnFailure`; `OnQueue` to run a
  command or closure on a worker; `Name`.
- The typed events `scheduler.TaskFinished`, `TaskFailed` and `TaskSkipped`.
- `schedule:list` and `schedule:run`.
- `scheduletest.RunDue(a)` and `AssertScheduled[J](a, "daily at 03:00")`
  for tests that travel the clock. See [Task Scheduling](/docs/scheduling/).
- `tasker.ReleaseLockWhenDone(key, owner)` has the worker that finishes a job
  release a lock taken when it was queued — and a cancel, or the reaper
  failing a last attempt whose worker died, releases it too (a driver of
  your own gets this from `Manager.Cancel`, and can read the lock with
  `tasker.LockToRelease`); `app.LookupCommand(a, name)` builds
  a fresh copy of one of the application's commands.

### Framework v0.8.0 — the jobs generator, queued listeners and the event fake

- `lemmego generate` runs its first generator, `jobs`: a `jobs_gen.go` in each
  package under `internal/jobs` that has jobs, registering them from `init`.
  `lemmego gen jobs` runs it alone. New projects with a queue get an example
  job, `internal/jobs/hello.go`.
- `event.ListenQueued(l, func(e E) *jobs.J { … })` turns an event into a job
  on the queue; the job type is registered with the listener.
- `event.DispatchAfterCommit(tx, ctx, e)` dispatches once a transaction
  commits, and never if it rolls back. `event.Muted(ctx)` silences events in
  a seeder. `Listener.StopOnError()` skips later listeners when one fails.
- `eventtest.Fake(a)` records the events a test dispatches, with
  `AssertDispatched[E]`, `AssertDispatchedTimes`, `AssertNotDispatched` and
  `AssertNothingDispatched`; `eventtest.Only[E]()` and `Except[E]()` fake
  some types and let others run. See [Testing](/docs/testing).
- `app.Bundle` has `Listeners`, and new projects register theirs from
  `internal/listeners` (`Register`), with an example event in
  `internal/events`. `apptest.WithListeners` adds listeners in a test.
- `observeevents.WatchEvent[E](a, recorder)` records a typed event in the
  observe dashboard.

### Framework v0.8.0 — one-line test boot, factories, database assertions and `ActingAs(user)`

Nothing you have written changes behaviour. New:

- **`app.Bundle` and `app.Run(b)`.** A new project's `bootstrap/app.go`
  returns one `app.Bundle` of its settings, providers, routes, middleware,
  commands and error map; `cmd/app/main.go` is `app.Run(bootstrap.App())`.
  The `app.Configure(...).With…` chain keeps working. To adopt it, add
  `bootstrap/app.go` as [Testing](/docs/testing#boot-the-application-in-one-line)
  shows and replace the chain in `main`.
- **`apptest.WithBundle(bootstrap.App())`** boots that bundle in a test, and a
  new project's `internal/testapp.New(t)` adds its scratch database, so a
  full-stack test is one line. The individual `apptest.With…` options stay.
- **Database assertions** on the App: `AssertDatabaseHas`,
  `AssertDatabaseMissing`, `AssertDatabaseCount`, `AssertSoftDeleted`,
  `AssertNotSoftDeleted`.
- **`a.ActingAs(user)`** signs a user in for every later request.
  `Request.ActingAs` now takes `any` — a user or its id — so
  `ActingAs("42")` compiles and behaves as before; `ActingAs(nil)` sends one
  request as a guest.
- **Factories and fake data**: `lemmego.org/factory` and `lemmego.org/fake`,
  `a.Make`, `a.Create`, `a.MakeMany`, `a.CreateMany`, `a.Faker()` seeded from
  the test's name, and `lemmego gen factory <Model>`. Each database connector
  registers the persister factories save through; a new project with
  authentication gets `internal/factories/user.go`. See
  [Testing](/docs/testing#factories).
- **`orm.Create(ctx, entity any)`** inserts a pointer to any model, as
  `orm.Model[T]().Create` does where `T` is written.
- The GPA adapters expose the handle they work through:
  `gpagorm.Provider.Gorm()` and `gpabun.Provider.Bun()`.

### Framework v0.8.0 — the application clock and fakes for the queue, mail and notifications

Nothing you have written changes behaviour. New:

- **`lemmego.org/clock`**, and a clock on every application: `a.Clock()`,
  `app.Now(ctx)` and `c.Now()`. Until a test adjusts it, it reads the system
  clock for one atomic load. The ORM's and GORM's timestamps, signed links,
  rate-limit windows, memory and file session and cache expiry, the Faker's
  `Past` and `Future` and the queue fake read it. In a test, `a.FreezeTime`,
  `a.TravelTo` and `a.Travel` adjust this App's clock and put it back at the
  end. See [Testing](/docs/testing#time). The scaffolded GORM and Bun user
  models stamp `app.Now(ctx).UTC()`; change `time.Now().UTC()` to that in
  yours for a frozen clock to reach them.
- **`queuetest.Fake(a)`, `mailtest.Fake(a)` and `notifytest.Fake(a)`** record
  jobs, mail and notifications for one App, with generic assertions —
  `q.AssertPushed[*jobs.X](pred)`, `mails.AssertSent[*mailables.Welcome]()`,
  `sent.AssertSentTo[notifications.Y](user)` — and `q.RunPushed()` to run the
  pushed jobs on the spot. See [Testing](/docs/testing#fakes).
- The extension points they use are public: `tasker.Manager.SwapDriver` and
  `Execute`, `mail.Mailer.Intercept`, `notify.Notifier.Intercept`, and
  `SetClock` on the memory and file session and cache stores.
- `apptest`: `a.T()` is the test an App was booted for.

### Framework v0.8.0 — the connection and transaction travel in the context

**`orm.Model[T]()` builds a query with no handle; it runs on the connection,
replica or transaction the context you pass carries.** The ORM connector puts
the default connection into every request's, job's, command's and apptest's
context, so `orm.Model[Post]().All(c)` works with nothing else to set up.
`db.Model[T]()` is unchanged and still ignores the context. See
[Connections and transactions](/docs/orm/connections). Nothing you have
written changes behaviour; three things are worth knowing:

- **`orm.Transaction(ctx, func(ctx context.Context) error)` nests as a
  savepoint.** An inner failure rolls back only the inner work and leaves the
  outer transaction to commit; inner work is committed with the outer
  transaction, never before. Called with the request's `c`, it also switches
  `c` to the transaction while the function runs, so a query made with a
  captured `c` joins it, and puts `c` back before the commit or rollback. `db.Transaction` keeps working as it did — code
  inside it that takes only a context joins it once you pass
  `orm.WithTx(ctx, tx)`.
- **Tenancy's `Scoped` makes the tenant transaction ambient**, so
  `orm.Model[T]()` queries made with `c` inside it run in that transaction.
  `provider.Tx(ctx)` is unchanged.
- **The scaffolded ORM `UserRepository` keeps no handle.** Its methods query
  through `orm.Model` with the context they are given. Yours keeps working
  as it is; `lemmego gen repo <Model>` scaffolds new ones in the new shape.

Also new: `Latest()` and `Oldest()`, `c.Page()`, `orm.FromRoute[T](c, "id")`,
`orm.Raw` and `orm.Exec` without a handle, `orm.Relation`,
`ProviderContext.SetContextValue` for a value every context of the
application should carry, and `app.CtxKey` with `app.NewCtxKey` for a key
`c` answers from a field of its own. The key type is declared in the leaf
package `lemmego.org/ctxkey` (`ctxkey.Key`, `ctxkey.New`), which a package
that must not import the framework uses instead; `app.CtxKey` is an alias for
it. v0.7.0 had neither. Development snapshots of v0.8.0 declared it at
`lemmego.org/app/ctxkey`, which no longer exists: code built against one
imports `lemmego.org/ctxkey`, or names `app.CtxKey`.

### Framework v0.7.0 — `INERTIA_SSR_PORT` moves the application's renderer too

**The application renders against `127.0.0.1:$INERTIA_SSR_PORT`.** A new
project's `.env.example` says the standalone renderer is on
`INERTIA_SSR_PORT`, and `bootstrap/ssr/ssr.js` and `lemmego dev` both honour
it, but the application read only `INERTIA_SSR_URL` and otherwise rendered
against 13714. A project that set another port and no URL fell back to client
rendering: an error in the log, and a page that still answered 200 with an
empty container. The provider now reads `INERTIA_SSR_PORT` into
`inertia.Config.SSRPort`, default 13714, and renders against it when no
`INERTIA_SSR_URL` is set and no Vite dev server has published itself in
`./public/hot`; `INERTIA_SSR_URL`, set, still names the whole address and
wins. A value that is not a port from 1 to 65535 stops the boot with the
other configuration problems. A project on 13714, or with
`INERTIA_SSR_URL` set, sees no change. See
[Which renderer answers](/docs/frontend/inertia#which-renderer-answers).

### Framework v0.7.0 — a bare column in an upsert's expression reads the stored row

- **A bare column in an upsert's expression means the stored row on every
  database.** `orm.Expr("consecutive_failures + 1")` in `UpsertExpr`,
  `UpsertExprWhere` or `UpsertBatch` failed on PostgreSQL as ambiguous, and on
  MySQL beside `orm.Inserted` (error 1052), so it had to be written
  `integration_health.consecutive_failures + 1`. The ORM now names the table
  itself; a qualified name still works, and `orm.Inserted` still means the
  incoming value. See [Upserts](/docs/orm/writes#upserts).

### Framework v0.7.0 — `<html lang>` prints the locale

**`{{ .htmlLang }}` printed an address.** The datum `i18ninertia` shares is
an `*i18ninertia.Lang`, and printed on its own — `{{ .htmlLang }}`, or behind
`with` or `or` — html/template wrote the struct inside it:
`<html lang="{0x6068c28df7b0}">`. It now prints the locale, as
`{{ .htmlLang.Lang }}` always did. A `Lang` holding no translator, and the
datum on a page rendered where the provider's middleware did not run, read
the configured default locale; the first returned `""` and the second was
missing.

**A new project's root template prints it.** The `resources/views/root.html`
`lemmego new` wrote said `lang="en"` whatever the locale. In an existing
project with `i18ninertia`, write:

```html
<html lang="{{ or .htmlLang "en" }}"{{ with .htmlLang }} dir="{{ .Dir }}"{{ end }}>
```

A middleware of your own that set `htmlLang` to `c.Locale()` can go: one
that skipped some requests, such as those preferring JSON, is what left them
printing the address. Such a request — `Accept: application/json` and no
`X-Inertia` — is answered the HTML page, as before; see
[A request that asks for JSON](/docs/frontend/inertia#a-request-that-asks-for-json).

### Framework v0.7.0 — typed page and shared props, in one order

- **`inertia.Respond` takes a struct** — or a pointer to one — as well as a
  map: `inertia.Respond(c, "Articles/Show", ShowPage{...})`. Its `json` tags
  are the page's top-level props, read as `json.Marshal` reads them, and a
  field holding `inertia.Optional`, `inertia.Defer`, `inertia.Always`,
  `inertia.Once`, `inertia.Merge`, `inertia.Scroll` or a function behaves as
  that value does under the same key in a map: lazy until asked for, and
  selected by partial reloads, merged under shared props and given
  validation errors the same way. The props parameter is now `any`, so every
  existing call compiles and renders unchanged; only a function value of
  `inertia.Respond`'s old type, assigned somewhere, needs its type updated.
  `Respond` no longer writes `errors` into the map it was given. See
  [Typed props](/docs/frontend/inertia#typed-props).
- **`inertia.SetProps` takes a struct** as well as a map, as `Respond` does.
  Props it cannot read fail the request's page render with the error
  `Respond` would return. See [Shared props](/docs/frontend/inertia#shared-props).
- **A page's prop lists are sorted.** `mergeProps`, `prependProps`,
  `deepMergeProps`, `matchPropsOn` and each group of `deferredProps` came out
  in map order, so one page could render to different bytes each time; they
  are sorted by key. The client reads each as a set, so nothing changes in
  the browser.

### Framework v0.7.0 — response DTOs, and a comparison with a subquery

- **`lemmego gen dto <name>`** writes a JSON-tagged response struct into
  `internal/dto/<resource>/` with `--dir`, its fields from `--field
  name:type`, and with `--model` constructors that copy them from the model.
  `DTO_PATH` moves the directory. `review-code` treats `internal/dto` as a
  standard layer with a package per resource, where it used to report it as
  a custom directory. See [`lemmego gen dto`](/docs/cli/#lemmego-gen-dto-name).
- **`orm.Eq(column, orm.Sub(q))`** — and `Ne`, `Gt`, `Gte`, `Lt`, `Lte` —
  compares a column with a subquery's value, or with any `orm.Expr`, in a
  `Where` or a join's condition. The expression is written in parentheses,
  so it is compared whole. See [Subqueries](/docs/orm/queries#subqueries).
- **An upserting `InsertSelect` on MySQL takes two `orm.Expr("?")` values.**
  It failed with "Duplicate column name '?'"; each value is now named after
  the column it fills.

### Framework v0.7.0 — bulk writes without a model, and orderings with arguments

- **`Model[struct{}]().Table(name)`** is a table-only query: `Count`,
  `Exists`, `Pluck`, `UpdateAll`, `DeleteAll` and `DeleteInBatches` run on
  it with no struct for the table, where a struct with no fields used to be
  refused with "has no mappable fields" by every method. Reads into the
  struct are still refused. If you added a placeholder field to name a table
  for a bulk write, you can drop it. See [Without a model](/docs/orm/writes#without-a-model).
- **`orm.RawOrdering(sql, args...)`** binds arguments —
  `orm.RawOrdering("(slug = ?) DESC", slug)` — numbered in statement order on
  every database. Existing calls compile and render unchanged. See
  [Column names and expressions](/docs/orm/queries#column-names-and-expressions).

### Framework v0.7.0 — typed bulk updates

- **`Field.Set(v)` and `Field.SetExpr(e)`** build an `orm.Assignment` from a
  field descriptor, and **`UpdateSet(ctx, assignments...)`** applies them as
  `UpdateAll` does, with the value's type and the model checked at compile
  time. See [Updating with them](/docs/orm/field-descriptors#updating-with-them).

### Framework v0.7.0 — `make test` and the SQLite file in a new project

- **A new project's `make test` names `.env.test`.** It told you to export
  `APPTEST_POSTGRES_DSN`, which nothing reads: a test that needs a database
  gets it from the server your configuration names — `.env.test` under a
  test binary, `.env` when there is none — and fails rather than skips when
  that server is down. In an existing project, delete the
  `APPTEST_POSTGRES_DSN` lines from the `test` target of your `Makefile`. See
  [A database per test](/docs/testing#a-database-per-test-on-postgres-or-mysql).
- **`lemmego new` creates `storage/database.sqlite` for a SQLite project
  only.** A MySQL, PostgreSQL or libSQL project got an empty one, which
  nothing reads; delete it if yours has it.

### Framework v0.7.0 — grouping by an expression

- **`GroupByExpr(orm.Expr(…))`** groups by an expression —
  `GroupByExpr(orm.Expr("date(created_at)"))` — where `GroupBy` takes column
  names only. Its arguments are bound like any `orm.Expr`'s. See
  [Column names and expressions](/docs/orm/queries#column-names-and-expressions).

### Framework v0.7.0 — pages without a count

- **`SimplePaginate(ctx, page, perPage)`** returns an `orm.SimplePage`: one
  page and whether another follows, read as `perPage+1` rows with no `COUNT`,
  for a "previous / next" pager over a table too big to count on every
  request. It encodes as JSON with `items`, `page`, `per_page` and
  `has_more`. See [Pagination](/docs/orm/queries#pagination).

### Framework v0.7.0 — deleting in batches

- **`DeleteInBatches(ctx, size)`** deletes the matching rows `size` at a time,
  in the query's order, one statement per batch, until a batch comes back
  short, and returns how many it deleted. Outside a transaction each batch
  commits as it goes, so no lock is held across the whole delete; it stops
  between batches when the context is done. A soft-deletable model is
  soft-deleted, as with `DeleteAll`. See [Bulk writes](/docs/orm/writes#bulk-writes).

### Framework v0.7.0 — table aliases

- **`Alias(name)`, `JoinAs[U](alias, on)`, `LeftJoinAs[U]`, `JoinTableAs(table,
  alias, on)` and `LeftJoinTableAs`** name a table in a query, so a table
  can be joined to itself; the tenant and soft-delete filters follow the
  alias. See [Results that change type](/docs/orm/queries#results-that-change-type).
- `Alias` is for reads: `UpdateAll` and `DeleteAll` return an error on a
  query that has one. Name the table itself there; a join on a bulk write is
  still taken.

### Framework v0.7.0 — time budgets

- **`MaxExecutionTime(d)`** on a query or a raw query stops its statement
  once it has run for `d`, on the server where the database allows it, with
  an error matching `orm.ErrStatementTimeout`. See
  [Time budgets](/docs/orm/queries#time-budgets).
- **On MySQL a budget on anything but a `SELECT` is refused**, before the
  statement runs: MySQL's only per-statement limit is the
  `MAX_EXECUTION_TIME` hint, which it honours on a `SELECT` alone. So a
  budgeted `UpdateAll`, `UpdateSet`, `DeleteAll` or `DeleteInBatches`, and a
  budgeted raw query — `db.Raw[T](sql).MaxExecutionTime(d)` — whose SQL does
  not begin with `SELECT`, a `WITH …` query included, return an error there;
  give such a statement a context deadline instead. MariaDB, PostgreSQL and
  SQLite take a budget on any statement.

### Framework v0.7.0 — upserting a batch

- **`UpsertBatch(ctx, entities, conflict, assignments)`** upserts many rows
  in one statement, and **`orm.Inserted(column)`** names the incoming row's
  value in each database's spelling — on MySQL through a row alias rather
  than the deprecated `VALUES()`. It works in `UpsertExpr` too. See
  [Upserts](/docs/orm/writes#upserts).
- Unlike `CreateBatch`, `UpsertBatch` does not write generated keys back
  onto the entities: a row may have been updated rather than inserted, so
  there is no new key to report. Read the rows back by their conflict
  columns if you need their ids.
- **`orm.Added(column)`** adds the incoming row's value to the stored one —
  `hits = hits + EXCLUDED.hits` in each database's spelling — so a roll-up
  of many rows' counts is one statement, in `UpsertBatch` and `UpsertExpr`.
  See [Adding to what is stored](/docs/orm/writes#adding-to-what-is-stored).
- **`orm.Inserted(column)` is an argument to `orm.Expr`**, written in place
  of its `?` rather than bound, so an assignment combines the incoming value
  with the stored one — `orm.Expr("GREATEST(last_seen, ?)",
  orm.Inserted("last_seen"))`, `orm.Expr("COALESCE(?, message)",
  orm.Inserted("message"))` — with ordinary arguments bound around it.
  `orm.Added` is accepted the same way; any other expression as an argument
  is refused. See
  [Combining the incoming value with the stored one](/docs/orm/writes#combining-the-incoming-value-with-the-stored-one).

### Framework v0.7.0 — copying rows with a query

- **`orm.InsertSelect(ctx, target, columns, source, conflict...)`** inserts the
  rows a query selects, in one statement, with an optional
  `OnConflictDoNothing` or `OnConflictUpdate`. See
  [Copying rows with a query](/docs/orm/writes#copying-rows-with-a-query).

### Framework v0.7.0 — subqueries

- **`orm.InQuery`, `orm.NotInQuery`, `orm.ExistsQuery` and
  `orm.NotExistsQuery`** put a query inside a `Where`; **`orm.Sub(q)`** is a
  query as a value for `SelectExpr` or an `UpdateAll` value, and
  **`SQLExpr.As(alias)`** names a projected expression; **`FromSub(alias, q)`**
  reads from a derived table. See [Subqueries](/docs/orm/queries#subqueries).
  MySQL's restrictions on a `LIMIT` under `IN` and on reading the table being
  changed are rewritten for you.

### Framework v0.7.0 — row locks

- **`ForUpdate()`, `ForShare()`, `SkipLocked()`, `NoWait()`,
  `ForUpdateOf(tables...)` and `ForShareOf(tables...)`** on `Query[T]` lock the
  rows a read returns until the transaction ends, on `All`, `First`, `Find`,
  `Pluck`, `Exists`, `Paginate`, `Count` and the other aggregates. See
  [Locking rows](/docs/orm/writes#locking-rows). A locking read outside a
  transaction returns `orm.ErrLockOutsideTransaction`, and SQLite and libSQL
  return `orm.ErrUnsupported`.
- On PostgreSQL a locking read with a `LeftJoin` must name the tables it
  locks — `ForUpdateOf("orders")` or `ForShareOf(…)` — because PostgreSQL
  cannot lock the nullable side of an outer join; a plain `ForUpdate()` there
  returns an error.
- **`orm.MariaDB()`** is MySQL's dialect with MariaDB's locking clause, and the
  connector uses it for `DB_DRIVER=mariadb`. Its `Name()` is still `mysql`, so
  nothing that branches on the dialect's name changes.
- `orm.Dialect` is unchanged. A dialect of your own takes part by
  implementing the optional `orm.LockingDialect`; without it a lock is refused.

### Framework v0.6.0 — typed reads on a request

`app.Context` became a concrete type in v0.5.0, so it can carry generic
methods. Each replaces a type assertion or a hand-written parse:

| Instead of | Write |
| --- | --- |
| `c.Get("user").(*User)` | `user, ok := c.GetAs[*User]("user")` |
| `c.Session("cart_id").(int64)` | `id, ok := c.SessionAs[int64]("cart_id")` |
| `c.PopSessionString("notice")` | `notice, ok := c.PopSessionAs[string]("notice")` |
| `strconv.ParseInt(c.Param("id"), 10, 64)` | `id, err := c.ParamAs[int64]("id")` |
| `strconv.Atoi(c.Query("page"))` | `page, err := c.QueryAs[int]("page")` |
| `strconv.Atoi(c.Query("limit"))` with a default | `limit, err := c.QueryOr[int]("limit", 20)` |
| `uuid.Parse(c.Param("id"))` | `id, err := c.ParamText[uuid.UUID]("id")` |
| `c.Inputs().Validate[X]()` | `x, err := c.Validate[X]()` |
| `app.Memo(c, key, load)` | `v, err := c.Memo[T](key, load)` |

The reads report `false` for a missing key or a value of another type, where
the assertion panicked. `ParamAs` and `QueryAs` read strings, booleans,
integers and floats, and types defined on them; anything else does not
compile. `ParamText` and `QueryText` read any type with `UnmarshalText`. A
missing, empty or malformed value is an `*app.ParamError` that answers **400**
with a message naming the parameter; a missing one also matches
`errors.Is(err, app.ErrMissingParam)`. See
[Context](/docs/http/context#url-parameters-and-query-strings).

A new project generated by v0.6.0 binds its input with `c.Validate[T]()`
rather than `c.Inputs().Validate[T]()`. Both work; an existing project need
not change.

**A queued job on MySQL is no longer failed while it waits for its lock.**
The SQL queue driver's reap of stale jobs deadlocked on MySQL with a worker
putting back a job that was waiting for its lock
([`ShouldLock`](/docs/queue#jobs-that-must-not-overlap)). When the worker lost, the job stayed `running` with nobody renewing
it, and the next reap failed it as a dead worker's — the log said `failed to put
back a job waiting for its lock … Error 1213` and `requeue stale jobs failed …
Deadlock found`. The reap now locks one job at a time, by key, in the order
every other write takes. Postgres and SQLite were not affected. Nothing to
change.

These were deprecated in v0.6.0 and are removed in v0.7.0 (see
[the removals](#framework-v070--the-apis-deprecated-in-v060-are-removed)):
`c.Input` (use `c.Validate[T]()`, or `c.ParseInput(&x)` to bind without
validating — both return the decode error `Input` discards),
`c.SessionString` and `c.PopSessionString` (use `SessionAs[string]` and
`PopSessionAs[string]`), and `App.GetHealthChecker` (use `HealthChecker`).
The free functions — `app.Memo`, `auth.UserAs`,
`authz.Can` — stay as they are.

### Framework v0.5.0 — prepared statements, faster reads, and cheaper page renders

None of these needs a change in code. Three things got faster:

- **The ORM keeps prepared statements.** A query with arguments runs on a
  statement prepared once per pool connection rather than once per call — a
  round trip or two saved per query on PostgreSQL and MySQL. See
  [Prepared statements](/docs/orm/#prepared-statements).
- **Rows are read through a plan** built once per model and column list, so
  a page of 100 rows allocates about a third of what it did.
- **A page renders on a template copy an earlier request prepared**, instead
  of copying and re-escaping the whole template set on every request. A render
  with `WithFuncMap` still prepares its own.

Before you deploy, check:

- **Behind a connection pooler in transaction mode** — PgBouncer before 1.21,
  or with `max_prepared_statements = 0`, or any pooler that does not keep
  prepared statements — set `DB_STATEMENT_CACHE=false`. Without it the first
  query that meets a lost statement turns the cache off for that process and
  runs again, but a transaction that meets one fails once.
- **MySQL** counts prepared statements across all clients against
  `max_prepared_stmt_count` (16382 by default). Each process may now hold up
  to `DB_STATEMENT_CACHE_SIZE` (64) times its open connections (100 by
  default). With more than two processes on one server, lower the cache size
  or the pool, or raise the server's limit. Running out turns the cache off for
  that process; it does not fail requests from it.
- **A migration run by another process** — a deploy — can change a table under
  a statement a running process kept. On PostgreSQL that statement fails with
  "cached plan must not change result type": outside a transaction the query
  is run again and succeeds; inside one, the transaction fails once and the
  statement is dropped. A migration run in the same process clears the cache
  itself.
- **`DB_STATEMENT_CACHE_SIZE=0` stops the boot**, as any unreadable value does;
  turn the cache off with `DB_STATEMENT_CACHE=false`.

Smaller changes you may notice:

- **A new project's own `go test ./...` passes on Postgres and MySQL.** Its
  route tests did not import `internal/migrations`, so `WithScratchDB` refused
  to run with nothing to migrate (and SQLite tested an empty database). In an
  existing project, add the import `cmd/app/main.go` has to
  `internal/routes/routes_test.go`:
  `_ "<your module>/internal/migrations"`.
- **`{{ t }}` and `{{ choice }}` work in pages `res.LoadTemplates` loads.**
  Only `{{ csrf }}` was registered when a page was parsed, so a page using
  either failed to load.
- **`middleware.RequestLogger` does nothing above info level.** Its lines go
  through `log`, which slog drops at `LOG_LEVEL=warn`; they used to be
  formatted first, headers and all. When info is on the lines are the same.
  When it is off, the response writer is no longer wrapped either.
- **`ormconnector.Provider.Shutdown` closes the `*orm.DB`**, statements first,
  where it closed the `*sql.DB`.
- **A MySQL DSN with `interpolateParams=true`** keeps the cache off: it asks for
  no server-side statements.

### Framework v0.4.1 — a long job runs once

- **A job running longer than `TASKER_REQUEUE_SEC` is no longer run again
  while it is still running.** The worker process put back every job that had
  been running for longer than that — a minute by default — whether or not its
  worker was alive, so any job over a minute ran up to its attempt limit
  times, all at once. Now a worker renews the lease of the job it runs, and
  only a job whose worker crashed or hung is put back. See
  [Long jobs and crashed workers](/docs/queue#long-jobs-and-crashed-workers).
- **A run that lost its job cannot overwrite the run that has it now.** Its
  `ctx` is cancelled with `tasker.ErrLeaseLost` and its outcome is discarded.
- **A job lost at its last attempt fails** with a `lease expired` error. It
  used to be put back where no worker would claim it, and sat in the queue for
  good.
- **`ShouldLock` is enforced.** It was declared and never checked. Two jobs
  with the same `LockKey` now never run at the same time, and one that finds
  the key taken waits five seconds and tries again, without using an attempt.
  See [Jobs that must not overlap](/docs/queue#jobs-that-must-not-overlap).
- **`tasker:work` reads your `TASKER_*` timings.** It ran on the built-in
  defaults whatever `TASKER_REQUEUE_SEC`, `TASKER_REQUEUE_INTERVAL_SEC` or
  `TASKER_HEARTBEAT_SEC` said.
- **The S3 driver recognises a missing object however the store says so.**
  `Exists` answers false for `NoSuchKey` and any 404, not only `NotFound`, and
  `Size` and `Read` of a missing object return an error that
  `errors.Is(err, os.ErrNotExist)` reports, as the local and memory drivers
  do. A missing bucket is still an error.

**When upgrading:**

- **If you raised `TASKER_REQUEUE_SEC` to stop long jobs running twice, set it
  back.** It never reached `tasker:work`, so it did not help; from this
  release it does, and it means how long a crashed worker's job waits before
  it runs again — an hour, if you set 3600. The default of 60 seconds is right
  for most applications.
- **Old and new workers can run side by side during a rolling deploy**, with
  two limits while the rollout lasts. A worker on the old version renews
  nothing and finishes a job without checking it is still its own, so a job it
  claimed can still be put back after a minute and run twice. And its reaper
  runs on the 60-second default whatever you set, so it respects a new
  worker's renewals only if they come more often than once a minute: with a raised
  `TASKER_REQUEUE_SEC`, a new worker renews every third of it, and an old
  worker puts the new worker's long jobs back. Keep the rollout short, and
  either stop the old workers before starting new ones or leave
  `TASKER_REQUEUE_SEC` at its default for the deploy.
- **A job with `ShouldLock` may now wait.** If yours relied on running
  alongside another with the same key, give it a different key.
- No schema change and no migration.

### Framework v0.3.36 — when a token was last used, and the provider in the container

- **`ratelimit.ClientIPFromRequest(r)`** is `ClientIP` for code holding an
  `*http.Request`, with the same trusted-proxy rules. The OAuth2 registration
  limit now reads the client IP through it, so behind proxies named with
  `ratelimit.TrustProxies` a `Provider.ClientIP` hook is no longer needed.
- **The OAuth2 provider registers itself in the container.** `oauth2.Get(a)`
  (or `app.Lookup[*oauth2.Provider](a)`) resolves it in a route file. An
  application that registered it itself, by wrapping `Provide`, must stop:
  registering `*oauth2.Provider` twice fails the boot with a duplicate
  service error.
- **Access tokens record when they were last used**, at most once per token
  every five minutes (`oauth2.LastUsedInterval`), through `Verify`,
  `VerifyFor` and `Protect`. It shows as `AccessToken.LastUsedAt` on personal
  access tokens and `Authorization.LastUsedAt` on connected applications. A
  custom `Store` records it by implementing `oauth2.AccessTokenToucher`.
- **A revoked refresh token says it was revoked.** Refreshing after
  `RevokeAuthorization` answers `invalid_grant` with `this refresh token has
  been revoked`; only a spent token presented again keeps the reuse message.
- **`reuse_grace_period` works.** It was read but never consulted, so every
  second presentation of a refresh token revoked its family whatever it was
  set to. Now a spent token presented again within the period, if it is the
  immediate predecessor of the live one, gets a new pair and the family keeps
  one live refresh token. At the default `0s` nothing changes.
- **`revocation: cached` behaves like `always`.** That was already true; the
  documentation now says so.

**Action for an existing oauth2 database:** add the column **before**
deploying, because every read of the access token table now selects it and a
missing column fails every token's verification.

```sql
-- MySQL
ALTER TABLE oauth_access_tokens ADD COLUMN last_used_at DATETIME(6) NULL;
-- PostgreSQL
ALTER TABLE oauth_access_tokens ADD COLUMN last_used_at TIMESTAMP(6) NULL;
-- SQLite
ALTER TABLE oauth_access_tokens ADD COLUMN last_used_at DATETIME(6) NULL;
```

### Framework v0.3.35 — an authorization server a remote MCP client can use

- **One issuer per host.** `Provider.Issuer` names the issuer from the
  request, so one process can be the authorization server of many hosts (a
  workspace per subdomain, say). A token from one issuer is refused by
  another, and a host the resolver doesn't know has no OAuth endpoints at all.
- **Resource indicators (RFC 8707).** A `resource` parameter becomes the
  token's `aud`; `Server.VerifyFor` and `ProtectWith{Audience}` accept only
  tokens issued for that resource.
- **Dynamic client registration (RFC 7591)** at `{prefix}/register`, off
  until `Registration.Enabled`: public clients only, rate limited per address,
  bound to the issuer they registered on, and pruned by `Server.Prune` when
  never used.
- **Protected resource metadata (RFC 9728)** through
  `Provider.ProtectedResourceHandler`, and challenges that carry
  `resource_metadata` and `scope`; a 403 for a missing scope now has a
  `WWW-Authenticate` header too.
- **`LoopbackLocalhost`** accepts `http://localhost` on any port as a loopback
  redirect, `iss` rides on every authorization response (RFC 9207),
  `DefaultScopes` apply when none are asked for, and `DisableDeviceFlow`
  unmounts the device flow.
- **`Provider.Owner` and `Provider.ConsentPage`.** Owner tells a signed-in
  user who may not authorize (403) from one who must sign in, and the login
  redirect remembers the authorize URL for `auth.Intended`. ConsentPage renders
  the screen your own way, Inertia included.
- **Personal access tokens for a resource, and connected apps.**
  `IssuePersonalAccessToken`, `PersonalAccessTokens`,
  `RevokePersonalAccessToken`, `Authorizations` and `RevokeAuthorization`.

**Action for an existing oauth2 database:** the new columns and an index are
not added for you, because the published migration is your project's own.

```sql
ALTER TABLE oauth_clients        ADD COLUMN dynamic BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE oauth_clients        ADD COLUMN issuer VARCHAR(255) NULL;
ALTER TABLE oauth_auth_codes     ADD COLUMN resource TEXT NULL;
ALTER TABLE oauth_access_tokens  ADD COLUMN audience TEXT NULL;
ALTER TABLE oauth_refresh_tokens ADD COLUMN audience TEXT NULL;
CREATE INDEX oauth_refresh_tokens_user_id_index ON oauth_refresh_tokens (user_id);
```

A custom `oauth2.Store` also needs `RefreshTokensForUser`.

### Framework v0.3.34 — a bulk statement no longer costs you its neighbours' entries

- **A statement's entry has a size limit.** It keeps the statement's first
  8KB, its first 100 bound parameters (each up to 512 bytes) and a count of
  the rest, in `args_omitted`. Recorded whole, a bulk insert's entry ran to
  megabytes.
- **The SQL store cuts what still wouldn't fit.** The published migration
  makes the text columns `TEXT`, which holds 64KB on MySQL and MariaDB, and
  one entry larger than that failed the write of its whole batch of up to 64.
  If a bulk job logged `observe: a batch of entries could not be stored ...
  Error 1406 (22001): Data too long for column 'data'`, that was this, and
  those entries are now kept. No action is needed.

### Framework v0.3.33 — one URL for the build, preloads, and a quieter session

- **Build tags name `/build/`.** The default build URL was `/public/build/`,
  but `@lemmego/vite` builds for `/build/`, and Vite's runtime fetches a lazy
  chunk's dependencies from that base: each one was downloaded twice, once
  under each URL. Both URLs are still served, so pages cached before the
  upgrade keep working. If you set `WithBuildDir`, it should match your Vite
  base.
- **Preloads.** `viteTags` adds a `modulepreload` for each file a script
  imports, and the new `vitePreload` does the same for an entry that loads
  later, such as the current page (`.inertiaComponent` in the root template).
  To use it, follow the [root layout](/docs/frontend/vite/#root-layout): one
  `viteTags` call in `<head>` for the stylesheet and the script, so a
  stylesheet both name is linked once, and a `vitePreload` line.
- **The manifest is parsed once per build,** not on every `viteTags` call.
- **Reading a page no longer rewrites the session.** `VerifyCSRF` stored the
  CSRF token on every GET, which wrote the session and set its cookie on
  every response. It stores a token only when it is new.

### Framework v0.3.32 — MCP servers your users name, and guarded outbound requests

- **`netguard` keeps requests to user-given URLs off your own network.**
  `netguard.Client` checks every address it dials, after DNS, and refuses
  loopback, private, link-local and reserved ranges; `netguard.CheckURL`
  checks a URL as it is entered. `webhook` and `seo/opengraph` now share its
  rules, so both also refuse the reserved ranges only one of them did before.
  See [Outbound requests](/docs/security/outbound-requests).
- **`aimcp.Connect` reaches a remote MCP server safely.** It goes through
  `netguard`, sends your headers, and falls back to HTTP+SSE for older
  servers.
- **Review and pin MCP tools.** `aimcp.Snapshot` lists a server's tools with a
  `Fingerprint` each; `aimcp.Import` with `OnlyTools` and `PinnedTo` imports
  only the reviewed ones and reports any that changed or went missing.
- **Bound and gate each MCP call.** `WithCallTimeout`, `WithMaxResultBytes`
  (cut rather than fail) and `WithApproval` (decide per tool). See
  [MCP tools](/docs/ai/mcp-tools).

### Framework v0.3.31 — approval decided at run time, and a failed run's usage

- **`Tool.With` applies options to a tool you already built.** When whether a
  tool waits for a person is your user's setting, mark a copy with
  `tool.With(ai.WithApprovalRequired())` at run time; the original is
  unchanged. Give `Resume` the same marked tools the run paused with. See
  [Deciding at run time](/docs/ai/tools/#deciding-at-run-time).
- **A run that fails still reports what it used.** `Run`, `Stream` and
  `Resume` returned an empty `Response` with any error, so the tokens a run
  had already spent — on `ai.ErrMaxSteps`, a tool's error or a cancelled
  context — could not be billed. The response now holds the usage and the
  turns taken so far alongside the error. Code that ignored the response on
  error is unaffected. See [When a tool fails](/docs/ai/tools/#when-a-tool-fails).

### Framework v0.3.30 — the client's real address, and a favicon at the root

- **`ratelimit.TrustProxies` reads the client's address past your proxies.**
  Behind a load balancer or Cloudflare, every request's peer is the proxy, so
  `ClientIP` was one address for everybody and every per-IP limit one shared
  limit. Name your proxies' networks at boot and `ClientIP` reads
  `X-Forwarded-For` from the right, past them, to an address a client cannot
  choose. `PrivateNetworks` and `CloudflareNetworks` are provided. See
  [Trusting a proxy](/docs/ratelimit/#trusting-a-proxy).
- **`/favicon.ico` is served at the site's root.** Browsers ask for it there
  without being told, and Brave and Safari show nothing else when a page names
  no icon; `public/` answered only under `/public/`. `favicon.ico`,
  `favicon.svg` and the Apple touch icons in `public/` are served at the root
  now, unless your app routes one itself.

### Framework v0.3.29 — server rendering in `lemmego dev` follows your code

- **`lemmego dev` keeps the server renderer's bundle current.** It runs
  `vite build --ssr --watch` beside the renderer and the renderer under
  `node --watch`, so a component change reaches the server-rendered HTML a few
  seconds after it reaches the browser. Until now the bundle stayed as it was
  last built: every page changed since rendered one version on the server and
  another in the browser, and React threw the server's markup away with a
  "Hydration failed" error for each. Update the CLI with `lemmego upgrade`; a
  project needs no change. See [Inertia](/docs/frontend/inertia/).

### Framework v0.3.28 — API keys and described operations

- **`lemmego.org/apikey` lets your users create API keys** to call your API:
  shown once, stored only as a SHA-256 hash, scoped (usually to a tenant),
  limited to abilities such as `read` and `write`, revocable, and remembering
  when each was last used. Create its table in a migration from
  `sqlstore.SchemaStatements`. See [API keys](/docs/security/api-keys/).
- **`apikey.Middleware` authenticates a request by its
  `Authorization: Bearer` key**, answering `401` to a missing, unknown,
  revoked or other tenant's key, and `apikey.Require("write")` answers `403`
  to a key without that ability. See
  [Protect your API's routes](/docs/security/api-keys/#protect-your-apis-routes).
- **`openapi.Describe` documents what an operation takes and answers**: its
  summary, query parameters, request and response bodies, and its success and
  error statuses. See
  [Describe an operation](/docs/http/api-docs/#describe-an-operation).
- **`openapi.SchemaOf` reads a body's schema from a Go type**, as
  `encoding/json` encodes it: every field without `omitempty` is required,
  and a pointer is nullable. A `doc:"..."` tag describes a field. See
  [Types become schemas](/docs/http/api-docs/#types-become-schemas).
- **The provider documents where the API is and how to authenticate**, with
  `Servers`, `ServersFor`, `BearerAuth` and `BearerDescription`. See
  [Document authentication and servers](/docs/http/api-docs/#document-authentication-and-servers).
- **`openapi.Described` lets a test require every route to be described.**
  See [Keep the docs honest](/docs/http/api-docs/#keep-the-docs-honest).
- **A form or query string binds the fields of an embedded struct**, as a
  JSON body already did, so inputs can share one paging struct. See
  [Fields shared between inputs](/docs/http/request-handling/#fields-shared-between-inputs).

Check one thing when you upgrade: an input whose `form:`-tagged fields sit in
an embedded struct without a tag of its own now binds them from a form or
query string. They were left at their zero values before. If a field there
should never be set by a request, tag the embedded field `form:"-"`. The
OpenAPI document also no longer lists the provider's own two docs routes.

New CLI scaffolds pin the framework at v0.3.28:

```sh
go get lemmego.org@v0.3.28
```

### Framework v0.3.27 — audit subjects named after their route

- **An audit entry's subject type is the route parameter's own name**, so
  `/admin/categories/{category}` records a `category`; it was `categorie`.
  A generic parameter such as `{id}` or `{slug}` takes the path word before
  it, made singular. See
  [How actions are named](/docs/security/audit-log/#how-actions-are-named).

Check one thing when you upgrade: if you filter the log by `SubjectType`,
entries recorded before the upgrade keep the old type.

New CLI scaffolds pin the framework at v0.3.27:

```sh
go get lemmego.org@v0.3.27
```

### Framework v0.3.26 — an audit log

- **`lemmego.org/audit` keeps an audit log** in your own database: who did
  what to which record, and when, scoped by tenant, listed newest first and
  filtered by actor, action or subject. Create its table in a migration from
  `sqlstore.SchemaStatements`. See
  [Audit log](/docs/security/audit-log/#create-the-table).
- **`audit.Middleware` records every successful change** — a `POST`, `PUT`,
  `PATCH` or `DELETE` under the paths you name — after its handler, named
  after its route, with the fields it was sent and secrets left out. See
  [Record every change in your admin](/docs/security/audit-log/#record-every-change-in-your-admin).
- **`audit.PruneJob` deletes entries older than a retention period**, run
  daily from the scheduler. See
  [Keep entries for a limited time](/docs/security/audit-log/#keep-entries-for-a-limited-time).

Nothing needs changing when you upgrade.

New CLI scaffolds pin the framework at v0.3.26:

```sh
go get lemmego.org@v0.3.26
```

### Framework v0.3.25 — missing static files are never cached

- **A missing file under `/static/`, `/public/` or `/build/` is answered with
  `Cache-Control: no-store`.** During a rolling deploy, a page from the new
  release can ask an instance still on the old release for an asset only the
  new one has. That brief 404 carried no caching header, so a CDN or browser
  could keep it for hours. See
  [Static files and caching](/docs/deployment/#static-files-and-caching).
- **A file under an `assets/` directory is cached for a year**, with
  `public, max-age=31536000, immutable`: it is a bundler's content-hashed
  output, renamed whenever it changes.

Nothing needs changing when you upgrade. If a CDN sits in front of your
application, check that it respects the origin's `Cache-Control` rather than
overriding it with its own browser-cache or edge-cache TTL.

New CLI scaffolds pin the framework at v0.3.25:

```sh
go get lemmego.org@v0.3.25
```

### Framework v0.3.24 — outbound webhooks

- **`lemmego.org/webhook` sends your events to URLs your users give**, signed
  the [Standard Webhooks](https://www.standardwebhooks.com) way
  (`webhook-id`, `webhook-timestamp`, `webhook-signature`), so receivers can
  check them with any Standard Webhooks library or with `webhook.Verify`. See
  [Webhooks](/docs/security/webhooks/).
- **`webhook.Sender` refuses private addresses** — loopback, private networks,
  link-local and carrier-grade NAT — checked on the address it actually
  dials. It follows no redirects, ignores proxy environment variables, and
  requires `https` unless `AllowHTTP` is set. See
  [Private addresses](/docs/security/webhooks/#private-addresses).
- **`Send` makes one attempt and says whether another could help.** Retry
  from a queued job while `Result.Retryable` is true. See
  [Retry from a queued job](/docs/security/webhooks/#retry-from-a-queued-job).

Nothing needs changing when you upgrade.

New CLI scaffolds pin the framework at v0.3.24:

```sh
go get lemmego.org@v0.3.24
```

### Framework v0.3.23 — `${NAME}` in the environment

- **A variable's value can name another as `${NAME}`**, and it is expanded at
  startup over the whole environment. A container given `.env` as Docker's
  `env_file` receives each value as written, so `MAIL_FROM_NAME=${APP_NAME}`
  reached every recipient as that literal text. See
  [Configuration](/docs/configuration/#where-values-come-from).

Check one thing when you upgrade: a value that contains `${…}` and was meant
literally is now expanded, if a variable of that name is set.

New CLI scaffolds pin the framework at v0.3.23:

```sh
go get lemmego.org@v0.3.23
```

### Framework v0.3.22 — load once per request

- **`app.Memo` loads something once per request.** Every `Context` built from
  the request shares it, which `c.Set` cannot do. See
  [Load something once per request](/docs/http/context/#load-something-once-per-request).
- **The signed-in user is loaded once per request.** i18n's late locale hook
  builds a `Context` of its own to read the reader's language, and auth's
  per-request memo lived on that `Context`, so the route's `Protected` loaded
  the user a second time on every signed-in page. It now goes through
  `app.Memo`.

Nothing needs changing when you upgrade.

New CLI scaffolds pin the framework at v0.3.22:

```sh
go get lemmego.org@v0.3.22
```

### Framework v0.3.21 — a test package migrates once

- **`apptest.Main` shares migrated scratch databases** across a package's
  tests. Each test still has a database to itself: a copy of a template on
  Postgres, and on MySQL a database emptied after the last test with the
  migrations' rows put back. A package of seventy route tests went from 155s
  to 42s. See [Testing](/docs/testing/#migrate-once-per-package).

Nothing changes until a package adds
`func TestMain(m *testing.M) { os.Exit(apptest.Main(m)) }`. When it does, a
MySQL test that expected an auto-increment id to start at 1 needs to stop
expecting it.

New CLI scaffolds pin the framework at v0.3.21:

```sh
go get lemmego.org@v0.3.21
```

### Framework v0.3.20 — an input raises its own body limit

- **An input can take a body larger than 1 MiB** by implementing
  `MaxBodyBytes() int64`. The decoder's fixed limit refused a large JSON batch
  even when the route's own middleware allowed it. See
  [JSON body decoding](/docs/http/request-handling/#json-body-decoding).
- **A body past the limit is a 413** saying the limit. It was a 400 carrying
  net/http's own wording, `http: request body too large`.
- **`c.Error` names its Content-Type**, `text/plain; charset=utf-8`, when it
  writes plain text. net/http sniffed it on the wire, so middleware reading
  the header saw none.
- **observe reads a response with no Content-Type** as net/http sends it, so
  such an error's text is recorded, not noted as unreadable.

Check one thing when you upgrade: a client that branched on a 400 for an
oversized body now gets a 413.

New CLI scaffolds pin the framework at v0.3.20:

```sh
go get lemmego.org@v0.3.20
```

### Framework v0.3.19 — unknown JSON fields are ignored, and a failed request keeps its bodies

- **A JSON body's unknown fields are ignored**, as a form's and an XML body's
  already were. Refusing them answered 400 to any client that sent one field
  more than the input declared, which a frontend posting its whole form state
  does all the time. An input that wants the old refusal implements
  `RejectUnknownFields() bool`; see
  [JSON body decoding](/docs/http/request-handling/#json-body-decoding).
- **A failed request keeps its response.** The 4xx or 5xx it answered is
  recorded when it is JSON (redacted) or plain text, so the request view says
  why the request failed.
- **Production records a failed request's bodies.** `OBSERVE_RECORD_BODIES`
  now also takes `failed`, which is production's default; development still
  records every request's.
- **The request view shows them**: the response, the query string, the body
  and the headers, none of which it showed before.

Check one thing when you upgrade: a test that expected an unknown field to be
refused now sees it accepted. If the refusal was deliberate, add
`RejectUnknownFields` to that input.

New CLI scaffolds pin the framework at v0.3.19:

```sh
go get lemmego.org@v0.3.19
```

### Framework v0.3.18 — observe leaves paths out, records bodies, and filters requests

- **The dashboard no longer records itself.** Reading it filled it with the
  requests reading it made. Its own paths are left out by default;
  `OBSERVE_RECORD_DASHBOARD=true` puts them back, and `OBSERVE_IGNORE_PATHS`
  leaves out more, such as `/readyz,/build/*`. An ignored request's queries
  and log lines are left out with it.
- **Request bodies are recorded**, JSON and form only, with secret keys
  withheld at any depth: on in the development profile, off in production,
  and `OBSERVE_RECORD_BODIES` decides either way.
- **Requests can be filtered by method and status.** Each is tagged with its
  status class, such as `status:5xx`, and the Requests panel has method and
  status dropdowns.

Check one thing when you upgrade: if you run the development profile
anywhere real data passes, set `OBSERVE_RECORD_BODIES=false` there. See
[Observe](/docs/observe/#what-a-request-records).

New CLI scaffolds pin the framework at v0.3.18:

```sh
go get lemmego.org@v0.3.18
```

### Framework v0.3.17 — to-many relations into slices of pointers, and the memory session store

Two fixes, neither needing a change to your code:

- **Eager-loading a to-many relation declared as `[]*T` panicked.** A
  `hasMany` or `many2many` field holding pointers failed in `reflect.Append`
  with `value of type T is not assignable to type *T`, nested paths
  included. It loads like a slice of values now.
- **The memory session driver raced on shutdown.** scs's memstore assigns its
  stop channel inside its cleanup goroutine, so stopping an application soon
  after booting it, as every test does, was a data race. The driver uses
  lemmego's own `session.MemoryStore` now.

New CLI scaffolds pin the framework at v0.3.17:

```sh
go get lemmego.org@v0.3.17
```

### Framework v0.3.16 — Typesense collections, and agents with more than 20 tools

- **Typesense can create its own collections.** `TypesenseConfig` has
  `Collections`, each collection's schema keyed by its unprefixed name. A
  write that finds its collection missing creates it from there and is sent
  again. Before, a fresh Typesense answered every write with
  `typesense answered 404: Not Found`, and nothing created the collections.
  See [Choosing an engine](/docs/search/#choosing-an-engine).
- **An agent with more than 20 tools failed on Anthropic.** Every tool was
  sent as strict, and Anthropic refuses more than 20 strict tools in one
  request. Past 20 none is sent as strict now; each tool's validation still
  checks its arguments. See [Tools](/docs/ai/tools/#behaviour-and-limits).

Check one thing when you upgrade: if you run Typesense, give it
`Collections`, unless you create the collections some other way.

New CLI scaffolds pin the framework at v0.3.16:

```sh
go get lemmego.org@v0.3.16
```

### Framework v0.3.15 — test writes to another host, and the scaffold's app test

Two fixes to tests, neither needing a change to your application code:

- **A write sent with `Host(...)` was answered 419.** With no session yet,
  the harness took the CSRF token from the base URL, whatever host the
  request went to; the token cookie names no domain, so a request to a
  tenant's subdomain carried none. The token now comes from the target host.
- **The scaffolded `TestTheApplicationBootsWithEveryProvider` ran without
  your middleware.** It passed config, providers and routes, but not
  `LoadHTTPMiddlewares`, `LoadMiddlewares` or `LoadErrMap`, so it ran
  without the CSRF check and the error pages. New projects wire all three.

Check one thing when you upgrade: if your own tests call `apptest.New` with
only config, providers and routes, add the three options so they test the
application that ships. See [Testing](/docs/testing/).

New CLI scaffolds pin the framework at v0.3.15:

```sh
go get lemmego.org@v0.3.15
```

### Framework v0.3.14 — `Services().Get[T]()`, and Inertia fixes for tests and `Back`

`ServiceView` has `Get[T]()`, so a handler reads a service as
`c.Services().Get[*orm.DB]()` — the same lookup as `app.Get[*orm.DB](c.App())`
without passing the application in. `apptest.App` has `Services()` too, so a
test reads the container the way the handler under test does. See
[The service container](/docs/core-concepts/service-container/) and
[Testing](/docs/testing/#escape-hatches).

Two fixes, neither needing a change to your code:

- **Every Inertia request in a test answered 409 when `/` redirects.** The
  harness learned the asset version by rendering `/`; an application whose
  root redirects to a login or a tenant rendered nothing there, so the
  harness sent no version. It now asks the application's Inertia instance,
  which has a new `Version()` method.
- **`inertia.Back` without a `Referer` went to a path nothing serves.**
  `/roadmaps/main/edit` was sent to `/roadmaps/main/`. It now goes to `/`.

New CLI scaffolds pin the framework at v0.3.14:

```sh
go get lemmego.org@v0.3.14
```

### Framework v0.3.13 — scratch databases on MySQL

`apptest.WithScratchDB()` and `WithScratchDBNoMigrate()` now work when the
configured connection is MySQL, not only Postgres: a scratch database is
created beside the one `.env.test` names, migrated, and dropped when the test
ends. See [Testing](/docs/testing/#a-database-per-test-on-postgres-or-mysql).

Check one thing when you upgrade:

- **`WithScratchDB()` fails when no migration is registered.** Import your
  migrations package in the test, as `cmd/app` does; before, such a test ran
  against an empty schema and failed somewhere unrelated.

New CLI scaffolds pin the framework at v0.3.13:

```sh
go get lemmego.org@v0.3.13
```

### Framework v0.3.12 — flash messages survive a redirect, and `/docs/api`

A flash set before a redirect is shown by the page the redirect lands on
again. The default flash store kept it in memory, keyed by a value nothing
set, so behind a session every flash was dropped. When the application
registers a session, Inertia now keeps flash data, redirected validation
errors and the clear-history flag in it: they are shown once, survive a login
that renews the session id, and work behind several instances. See
[Inertia](/docs/frontend/inertia/#where-flash-data-is-kept).

Check one thing when you upgrade:

- **List the session provider before Inertia's** in `LoadProviders`, so the
  session is registered when Inertia sets up. Without one, the in-memory store
  remains.

New: `openapi.Provider` serves an OpenAPI 3.1 description of your routes at
`/docs/api.json` and a page to browse it at `/docs/api`, outside production.
See [API documentation](/docs/http/api-docs/).

New CLI scaffolds pin the framework at v0.3.12:

```sh
go get lemmego.org@v0.3.12
```

### Framework v0.3.11 — a sitemap per host, and tool results as they happen

`seo.Sitemap.BaseURL` builds each request's sitemap against its own base, so
a multi-tenant application serves every tenant's crawler its own pages, and
`robots.txt` names that host's sitemap. See
[SEO](/docs/seo/#a-sitemap-per-host).

`ai.Request.OnToolResult` is called after each tool the model invoked has
run, while the run goes on, so an application can show what an agent is
doing. See [Tools](/docs/ai/tools/#run-it).

Both are additive; nothing changes unless you set them.

### Framework v0.3.10 — signed-out browsers are sent to sign in

`WantsJSON` now means the client *prefers* JSON, the conventional test for
answering with JSON rather than a page: the type it ranks first in `Accept`
is JSON, or it is an XHR (`X-Requested-With: XMLHttpRequest`) that accepts
anything. It used to mean
the client would *accept* JSON, and every browser does, because it ends its
`Accept` with `*/*;q=0.8`. So `auth.Protected` answered a signed-out browser
401 even with `LoginRoute` set, and `c.Error`, validation errors outside
Inertia and the OAuth2 authorize page answered browsers in JSON.

Check one thing when you upgrade:

- **An API client that sends only `Accept: */*`**, as curl does, now gets the
  HTML behaviour: a protected route redirects it to `LoginRoute`, and an error
  comes back as text. Send `Accept: application/json`, or
  `X-Requested-With: XMLHttpRequest`, to keep JSON. `WantsHTML` and `WantsXML`
  are unchanged.

`migration` no longer prints a database password: the `DSN:` line it writes
on connecting hides it, in URL, MySQL and key=value DSNs alike.

New CLI scaffolds pin the framework at v0.3.10:

```sh
go get lemmego.org@v0.3.10
```

### Framework v0.3.9 — Inertia DevTools and `app.ObserveRoute`

The server side of the [Inertia DevTools](https://inertiajs.com/docs/devtools)
browser extension is built in. It records every request in development and is
off in production; `INERTIA_DEVTOOLS_ENABLED` or
`inertia.Provider{DevTools: inertia.DevToolsOptions{...}}` overrides that. The
extension needs `@inertiajs/*` 3.6 or newer in your frontend. See
[Inertia](/docs/frontend/inertia/).

`app.ObserveRoute` lets HTTP middleware learn which route served a request. See
[Routing](/docs/http/routing/).

Check two things when you upgrade:

- **Add `INERTIA_DEVTOOLS_ENABLED=` to your `.env.example`** if you want it
  listed beside the other Inertia settings, as new projects have it. Empty
  keeps the default.
- **bun moves to v1.3, whose `Limit` and `Offset` take `int64`.** If your own
  code calls `SelectQuery.Limit` or `Offset` with an `int` variable, convert it
  with `int64(n)`. The framework's own bun adapter already does.

New CLI scaffolds pin the framework at v0.3.9:

```sh
go get lemmego.org@v0.3.9
```

### Framework v0.3.8 — `lemmego upgrade`

`lemmego upgrade` replaces the CLI with the latest release, or with the one you
name with `--version`; `lemmego update` is an alias. See [CLI](/docs/cli/).

If your CLI reports `upgrade` as an unknown command, re-run the installer once
to get a CLI that has it:

```sh
curl -fsSL https://get.lemmego.org | sh
```

New CLI scaffolds pin the framework at v0.3.8:

```sh
go get lemmego.org@v0.3.8
```

### Framework v0.3.7 — `viteReactRefresh`, country locales, Traefik routes and file sizes

This release adds:

- `{{ viteReactRefresh }}` for the React refresh preamble — see
  [Vite](/docs/frontend/vite/);
- `Provider.CountryLocales` and `provider.Remember` in i18n — see
  [Localization](/docs/localization/);
- the `X-CSRF-TOKEN` header and `middleware.CSRFToken` — see
  [CSRF protection](/docs/security/csrf/);
- `useBroadcastState` in the broadcast clients — see
  [Broadcasting](/docs/broadcast/);
- `app.FileSize` and `Size` on every fsys driver — see
  [Filesystem](/docs/filesystem/);
- `lemmego run tasker:run` — see [Queue](/docs/queue/);
- `Provider.Import` for search — see [Search](/docs/search/);
- Traefik routes for custom domains in `tenancy/customdomain/traefik` — see
  [Multi-tenancy](/docs/tenancy/);
- Paddle catalogue reads with `Gateway.Product` and `ProductPrices` — see
  [Payments](/docs/payments/);
- the serving function in `app.RouteInfo.Handler`, which the MCP server's
  `list-routes` now shows.

It also changes some behaviour:

- `orm.In` and `orm.NotIn` given one slice, such as `orm.In("id", ids)`, spread
  it into one placeholder per element. A `[]byte` stays one value.
- A `GET`, a `HEAD` or a request with a zero length binds from its query
  string, whatever its `Content-Type` says.
- A broadcast connection that names no channel gets `400` instead of `500`.

Check one thing when you upgrade:

- **Replace the hard-coded React refresh block in `root.html`.** A React
  project generated earlier imports `http://localhost:5173/@react-refresh`
  inside an `{{if eq .env "development"}}` block, which breaks whenever Vite
  runs on another port. Replace that whole block with `{{ viteReactRefresh }}`,
  placed before `{{ viteTags ... }}`.

New CLI scaffolds pin the framework at v0.3.7:

```sh
go get lemmego.org@v0.3.7
```

### Framework v0.3.6 — third-party OAuth, signed URLs, login redirect and Brevo

This release adds:

- `lemmego.org/oauth2/client`, for calling a third-party API on a user's
  behalf — see [Calling third-party APIs](/docs/oauth2/third-party-apis/);
- `lemmego.org/signedurl`, for links that expire and can't be altered — see
  [Signed URLs](/docs/security/signed-urls/);
- `auth.Opts.LoginRoute` and `auth.Intended`, which send a signed-out browser to
  your login page and back — see [Authentication](/docs/security/authentication/);
- named subdomains with `hostname.Config.Named` — see
  [Multi-tenancy](/docs/tenancy/);
- `lemmego.org/mail/brevo`, a Brevo transport — see [Mail](/docs/mail/).

Jobs in `queue.Provider.Schedule` now have their kinds registered for you in
every process, workers included, so you no longer need to pass them to
`queue.RegisterJob`. A kind you register yourself keeps your factory.

Check one thing when you upgrade:

- **A scheduled job must be a non-nil pointer to a struct.** Anything else in
  `queue.Provider.Schedule` now stops startup with an error, because a worker
  could never decode it. Schedule `&MyJob{}` rather than `MyJob{}`.

An empty `LoginRoute` keeps protected routes answering `401`. New CLI scaffolds
pin the framework at v0.3.6:

```sh
go get lemmego.org@v0.3.6
```

### Framework v0.3.5 — CORS middleware

Adds `middleware.RouterCORS` and `middleware.CORS` for routes that a page on
another origin calls. See [CORS](/docs/http/middleware#cors). If you wrote your
own CORS middleware, you can replace it; nothing changes if you keep it.

The MCP server's `module-api` and `list-modules` now say when a
module comes from a `go.work` workspace rather than the version `go.mod` pins.
New CLI scaffolds pin the framework at v0.3.5:

```sh
go get lemmego.org@v0.3.5
```

### Framework v0.3.4 — mail: Cc, Bcc, attachments and HTTP API drivers

`lemmego.org/mail` adds Cc and Bcc recipients, attachments and inline images,
a `Message-ID` on every message, and drivers for Mailgun, Postmark and Resend
alongside SMTP. SMTP gains `LOGIN` and XOAuth2 authentication and a
configurable `EHLO` name. A queued message that can never be delivered now
fails at once instead of being retried. See [Mail](/docs/mail/).

Check one thing when you upgrade:

- **A custom header that the message writes itself is now refused.** If you
  set `From`, `To`, `Cc`, `Bcc`, `Reply-To`, `Subject`, `Date`,
  `Message-ID` or a MIME header through `Message.Headers`, move it to the
  matching field, or drop it. A header value containing
  a line break is refused too.

Projects generated with the mail module can choose a transport with
`MAIL_MAILER`; an existing project keeps its own `internal/plugins/mail.go`
until you copy the new one from a fresh project.

### Framework v0.3.2 — DeepSeek AI adapter

Adds `lemmego.org/ai/deepseek` for DeepSeek text generation, streaming, tool
calls, and JSON mode, with configurable thinking and reasoning effort. New CLI
scaffolds now pin the framework at v0.3.2. Existing projects can update with:

```sh
go get lemmego.org@v0.3.2
```

### Framework v0.3.1 — scaffold version pin

New projects created by the CLI now use the consolidated framework at v0.3.1.
If you already created a project with v0.3.0, update its framework dependency
with `go get lemmego.org@v0.3.1` when you want the latest release.

### Framework v0.3.0 — AI, Paddle, Typesense and custom domains

This release adds provider-neutral text generation (`lemmego.org/ai`), an
OpenAI-compatible adapter, Paddle billing, Typesense search, and custom-domain
registration with a Cloudflare for SaaS adapter. See [AI](/docs/ai/),
[Payments](/docs/payments/), [Search](/docs/search/) and
[Multi-tenancy](/docs/tenancy/) for setup and limits.

All framework packages resolve from the same module version. For example:

```sh
go get lemmego.org/ai@v0.3.0 lemmego.org/pay@v0.3.0 lemmego.org/search@v0.3.0 lemmego.org/tenancy@v0.3.0
```

Existing users of the shared packages do not need to import the new packages.

### `api` v0.18.0 — configure the HTTP bind host

The app server now reads `app.host` when it builds its listen address. An empty
host keeps the existing behavior and listens on all interfaces. Generated
projects expose this as `APP_HOST`; set it to `127.0.0.1` to listen locally or
`0.0.0.0` to accept connections from the network. Existing projects do not
need to change their config.

### `cli` v0.19.2 — choose the development host and port

`lemmego dev` accepts `--host` and `--port` to override `APP_HOST` and
`APP_PORT` for that run. For example:

```sh
lemmego dev --host 0.0.0.0 --port 8080
```

The Templ watcher proxy follows the selected port and uses an IPv6-safe URL
when the host is an IPv6 address. Generated Inertia layouts also start with a
viewport-height shell. The scaffold cache version is `2.48.7`, so existing
projects refresh their cached templates when they use a newer CLI.

## Earlier breaking changes

### `api` v0.17.0 — providers register through `ProviderContext`

`app.Provider.Provide` now receives `*app.ProviderContext`. Custom providers
must change their method signature and register finished services through that
context. Registration returns errors for nil values, duplicate service types,
and registration after startup, so return the error instead of allowing a
panic or silently overwriting another provider's service.

```go
// Before
func (p *Provider) Provide(a app.App) error {
    a.Services().Register[*Cache](newCache())
    return nil
}

// Now
func (p *Provider) Provide(pc *app.ProviderContext) error {
    return pc.Register[*Cache](newCache())
}
```

Register an interface under the interface type that consumers request:

```go
return pc.Register[store.Connection](connection)
```

`App.Services()` and `Context.Services()` now expose a read-only `ServiceView`.
Use `Lookup[T]` for optional dependencies, `Require[T]` when startup should
return a missing-service error, and `MustGet[T]` only when absence is a
programming error. `api/di` and `api/container` were removed; application
services use the single registry owned by `app.App`. The `db` SQL
connection contract remains in place.

`Boot()` runs providers once and rolls back entered providers in reverse order
on failure. `Run()` boots automatically and drains HTTP requests before
shutdown; call `Shutdown(ctx)` explicitly when managing the server yourself.
`apptest` now boots the test application and registers shutdown cleanup.

The provider signature changed across the ecosystem. Upgrade these packages
together with `api`:

| Package | Version |
|---|---:|
| `api` | v0.17.0 |
| `apptest` | v0.9.0 |
| `auth` | v0.9.0 |
| `authz` | v0.6.0 |
| `broadcast` | v0.4.0 |
| `bunconnector` | v0.4.0 |
| `cache` | v0.5.0 |
| `cli` | v0.19.1 |
| `gpa` | v0.2.0 |
| `gormconnector` | v0.4.0 |
| `i18n` | v0.3.0 |
| `inertia` | v0.7.0 |
| `mail` | v0.5.0 |
| `mcp` | v0.8.1 |
| `media` | v0.3.0 |
| `modules` | v0.2.0 |
| `notify` | v0.6.0 |
| `oauth2` | v0.5.0 |
| `observe` | v0.12.0 |
| `ormconnector` | v0.8.0 |
| `pay` | v0.4.0 |
| `queue` | v0.7.0 |
| `search` | v0.4.0 |
| `seo` | v0.7.0 |
| `tasker` | v0.4.0 |
| `tenancy` | v0.3.0 |

The `cli` v0.19.1 scaffold pins this set, so new projects start on the
updated provider API. Existing projects should update the framework modules
they use and then run `go mod tidy` and `go test ./...`.


### `cli` v0.15.0 — the application listens on `1490`

`APP_PORT` defaults to `1490` instead of `8080`. New projects get it; an
existing project keeps whatever its `.env` says and needs no change unless you
want to follow.

To follow, three files carry the old value:

```bash
# .env and .env.example
APP_URL=http://localhost:1490
APP_PORT=1490
```

```go
// internal/configs/app.go
"port": config.MustEnv("APP_PORT", 1490),
```

If you selected the `mail`, `pay`, `seo` or `broadcast` modules, their
`APP_URL` fallbacks carry it too — `grep -rn 8080 internal/` finds them.

Anything outside your project that names the port needs the same change: a
reverse proxy, a `docker-compose.yml`, an `EXPOSE` line, a CI job.

The port moved because a libsql project collided with itself: `sqld` serves on
`8080` by default, so the application could not bind its own port. `sqld` keeps
`8080` and the application moved.

### `oauth2` v0.2.0 — one user loader

`Provider.UserResolver` and the `oauth2.UserResolver` type were removed.
Resolving a user from a token is now configured in one place, alongside every
other credential:

```go
// Before — oauth2 resolved its own user
&oauth2.Provider{
    UserResolver: func(ctx context.Context, id string) (any, error) { … },
}

// Now — auth resolves users for every credential type
auth.Opts{
    UserLoader: func(ctx context.Context, id string) (any, error) { … },
}
```

If you read the authenticated user inside a route protected by
`oauth2.Protect`, check what you assert it to. The old `Protect` stored an
`*oauth2.Principal` under auth's user key, so a handler written against your
own user type would have failed the assertion. It stores whatever
`UserLoader` returns, so one handler now works behind either credential.

See [Protecting routes](/docs/oauth2/protecting-routes) for the current setup.

### `api` v0.12.0 — `Min`, `Max` and `Between` enforce on strings

These three rules used to type-assert `.(int)`, so applied to anything else
they silently did nothing. Input that passed them now fails, which is the
point — but check your calls before you deploy, because some of them have
never run.

```go
// This has been enforcing no maximum at all.
v.Field("name", i.Name).Required().Max(255)

// And this, in every project generated by `lemmego new`, has been
// enforcing no password minimum.
v.Field("password", i.Password).Required().Min(8)
```

The rule now measures what it is given: a number by its value, a string by
its **characters**, and a slice, array or map by its items. Pointers are
followed one level, so a `*string` works. The message follows the value, so
nothing needs renaming.

Two things to look at in your own code:

1. **Any `Max` on a string.** Your application has been accepting values past
   that limit. If the limit matches a database column, those values were
   failing further down as a 500 rather than a validation error — so this
   turns a crash into a message, but it also means requests that used to
   succeed with long values will now be refused.
2. **Any `Min` on a string you rely on for security**, which in practice means
   a password. It is being enforced for the first time, so an existing account
   may have a password shorter than your own rule allows. Nothing here changes
   sign-in; only new input is validated.

Nothing changes for a number. Those three messages are byte-identical.

### `api` v0.11.0 — `app.Context` gained two methods

`ctx.T()` and `ctx.Locale()` are new, and `HttpProvider` embeds the interface
that declares them. This only affects you if you **implement `app.Context`
yourself**, which in practice means a hand-written test double.

If you have one, the symptom is a nil pointer dereference rather than a
compile error, because a double usually embeds the interface:

```go
// A double written this way compiles, then panics the first time anything
// calls T() — the promoted method dereferences the nil embedded value.
type fakeContext struct {
    app.Context
}

// Implement the two methods and it is fine again.
func (f *fakeContext) T() app.Translator { return nil }
func (f *fakeContext) Locale() string    { return "" }
```

Returning `nil` from `T()` is correct and supported: every caller in the
framework reads it as "no translator registered" and falls back to the
built-in English. An application that never registers a localization provider
behaves exactly as it did before.

Nothing else changes. Validation messages, HTTP error text and the
`db` rule messages are keys internally now, and the English they resolve
to is byte-identical.

### `migration` v0.1.24 — `--step` counts migrations

`migrate down --step N` reverts the last N *migrations*. It previously
reverted the last N *batches*, where a batch is everything applied by one
`migrate up` run.

The two readings agree only when each batch holds a single migration. On a
project whose schema went up in one command — which is every project on its
first deploy — the newest batch is the entire schema, so `down --step 1`
reverted all of it.

**If you are pinned below v0.1.24, do not use `down --step`.** Upgrade, or
roll back deliberately with an explicit count you have checked against
`schema_migrations`.

## New behaviour worth adopting

### `migration` v0.5.1 — pooled URLs are skipped automatically

`migrate` reads `DATABASE_URL_UNPOOLED` ahead of `DATABASE_URL`, so a managed
Postgres provider that publishes both endpoints gets migrated over the direct
one. Set both variables and nothing further is needed.

Migrating through a transaction pooler fails intermittently and can leave a
schema half-changed. If your provider gives you only a pooled URL, see
[Never migrate through a connection pooler](/docs/migrations/running-migrations#never-migrate-through-a-connection-pooler)
for what to set instead.

### `cli` v0.5.5 — `lemmego run` forwards stdin

A command run through `lemmego run` can read standard input, so it can prompt,
accept a pipe, or speak a protocol over stdio. Below this version stdin was
not forwarded and any read returned EOF immediately, which is why
`lemmego run mcp` needs v0.5.5 or later.

## Minimum versions

Features added after a module's first release. Nothing here is a breaking
change; the feature is simply absent below the version given.

| Feature | Needs |
|---|---|
| [Typed application services](/docs/core-concepts/service-container) | `api` v0.17.0 |
| [`database` session driver](/docs/session#database) | `api` v0.6.5 |
| [MCP server over stdio](/docs/mcp) | `cli` v0.5.5 |
| [Named keys and constraints](/docs/migrations/schema-builder#keys-and-constraints) | `migration` v0.5.0 |
| [Unpooled DSN preference](/docs/migrations/running-migrations#which-database-migrate-connects-to) | `migration` v0.5.1 |
| [Localization](/docs/localization) | `i18n` v0.1.0, `api` v0.11.0 |
| [Per-language mail bodies](/docs/localization#translating-email) | `mail` v0.3.0 |
| [A recipient's preferred language](/docs/localization#translating-email) | `notify` v0.4.0 |
| [`og:locale` from the request](/docs/seo) | `seo` v0.5.0 |
| [Translatable authorization refusals](/docs/localization#messages-from-a-module) | `authz` v0.4.0 |

## Upgrading a project

Modules share no release train, so bump the ones you use and let the module
graph settle the rest:

```shell
go get -u lemmego.org@v0.2.0
go mod tidy
go build ./...
```

Then run the test suite. If you do not have one, [Testing](/docs/testing)
starts a real application against a scratch database in about twenty lines.

## Next steps

- [FAQ](/docs/appendix/faq) — the questions that come up most.
- [CLI & generators](/docs/cli/) — updating the CLI itself.
