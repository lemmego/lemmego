## When to use this skill

Before adding a handler, a model, a route, a repository or a service to a
Lemmego project. It is about **where code goes and how thin each layer stays**,
which no function signature can tell you.

## Generate, do not hand-write

The generators decide the filename, the package and the shape, which is most
of what this skill is about:

    lemmego gen model post            # internal/models/post.go
    lemmego gen handler post          # internal/handlers/post_handlers.go
    lemmego gen migration create_posts
    lemmego gen input post            # request validation
    lemmego gen service publish_post
    lemmego gen dto post --dir posts --model Post --field id:uint64 --field title:string
    lemmego gen command rebuild_index
    lemmego gen form post             # frontend form
    lemmego gen repo Post             # internal/repos/post/post_repo.go (package post), once; --flat for internal/repos/
    lemmego gen factory Post          # internal/factories/post.go, once (test data)
    lemmego generate                  # *_gen.go files, e.g. internal/jobs/jobs_gen.go — rerun after adding a job

`gen` is aliased to `g`, and each subcommand to its first letter, so
`lemmego g h post` is the same command. Run with no name to be prompted.

**The paths are the project's to change, not yours to assume.** They come from
the application itself — `lemmego run config:paths` prints them — and fall back
to the conventional layout below. Read them rather than hardcoding
`internal/handlers`.

## The layout

    cmd/app/              entry point and CLI commands
    bootstrap/
      app.go              App() app.Bundle — the whole application, run by main, booted by tests
      providers.go        LoadProviders() — each provider starts after what it declares it needs
      routes.go           LoadRoutes() — a list of route callbacks, nothing more
    internal/
      handlers/           HTTP handlers, resourceful only
      models/             one model per file
      repos/              database access
      dto/                response structs, a package per resource
      events/             event structs (UserRegistered) — the type is the subscription
      listeners/          Register(l *event.Listeners), wired as Bundle.Listeners
      jobs/               queued jobs; jobs_gen.go registers them (lemmego generate)
      routes/             one file per concern
      middleware/         application middleware
      migrations/         schema
      commands/           CLI commands
      testapp/            New(t) — the whole application on a scratch database
      factories/          test data, one factory per model
    resources/            js, css, views
    public/               built assets

## Resource folders once a layer grows

Go generators that write to a configured package path accept `--dir`, a
relative path under that path. For example, handlers, services, and inputs can
live in nested packages:

    lemmego gen handler post --dir admin/accounts
    lemmego gen invoke post_export --dir admin/accounts
    lemmego gen input post --dir admin/accounts
    lemmego gen service publish_invoice --dir billing/reports
    lemmego gen repo Invoice --dir billing   # repositories default to a package per model

Repositories go into a package per resource by default — `internal/repos/post/`,
`package post` — because a layer package is compiled as one unit: an edit to
any file recompiles all of it and every package that imports it. `--flat`
writes into `internal/repos/` itself, as projects generated earlier have it;
flat files stay valid, and nothing needs to move. Do not nest models: they
refer to each other, and models in separate packages import each other in a
cycle.

Every nested directory is a Go package, named with lowercase letters and
digits, no underscores or Go keywords (`helpcenter`, not `help_center`). Files
declare the final directory segment as their package name. Paths cannot escape
the configured base. The same `--dir` option is available to model and AI
agent generators; migrations stay at their configured root because generated
migration registration runs from package initialization.

`review-code` checks nested directories and package clauses for handlers,
services, inputs, models, dto and repos (or repositories). Keep related code
together under the chosen nested package rather than splitting one concept
between the root and a child. It also warns, as a `large-layer-package`
warning rather than a finding, when one package directly in `internal/repos`,
`services`, `handlers` or `inputs` passes 50 files or 10,000 lines — that is
the point to split it into a package per resource.

## Responses are DTOs, not models

A handler that answers JSON returns a struct shaped for the response, not the
model: `internal/dto/<resource>/`, one package per resource
(`internal/dto/posts`), each struct JSON-tagged with exactly the fields a
client may see, and a constructor that builds it from the model or the
repository row — `posts.PostFrom(&post)`, `posts.PostsFrom(rows)`. A column
added to the table is then not published by accident, and the response's
shape is written down in one place. `lemmego gen dto` writes one; `DTO_PATH`
moves the directory.

## Import a connector by its name

Eight framework packages are not named after the last element of their
import path, and are imported with their name:

    ormconnector "lemmego.org/connectors/orm"
    gormconnector "lemmego.org/connectors/gorm"
    bunconnector "lemmego.org/connectors/bun"
    gpaorm "lemmego.org/gpa/adapters/orm"      // gpagorm, gpabun, gpamongo, gparedis alike

Left unnamed, goimports reads `"lemmego.org/connectors/orm"` as package
`orm` — the name `lemmego.org/orm` already has — and adds a second, named
import of it beside the first, and the file stops compiling. `review-code`
reports an unnamed one as `import-name`.

## One model per file

`lemmego gen model post` writes `internal/models/post.go` holding one struct.
Keep it that way: a second model in that file is a model nobody finds by
guessing the filename, and the generator will not edit it for you.

Models are **plain structs**. They carry tags, hooks and relationships — never
a database handle. A model holding a live connection cannot be serialised,
copied between goroutines, or built in a test.

The user model carries no auth methods either: no `GetID`, `GetUsername` or
`GetPassword`. `auth` reaches users through the `Users` in
`bootstrap/providers.go` (`ormauth.Users[models.User]()`, or the generated
`repos.AuthUsers{}` for GORM and Bun), and code that needs the signed-in id
reads `auth.UserID(c)`.

## Handlers hold the seven resourceful methods, and nothing else

`lemmego gen handler post` writes exactly these:

    func PostIndexHandler(ctx app.Context) error    // list
    func PostCreateHandler(ctx app.Context) error   // the "new" form
    func PostShowHandler(ctx app.Context) error     // one record
    func PostStoreHandler(ctx app.Context) error    // create it
    func PostEditHandler(ctx app.Context) error     // the "edit" form
    func PostUpdateHandler(ctx app.Context) error   // save it
    func PostDeleteHandler(ctx app.Context) error   // remove it

Note `app.Context` **by value**, not `*app.Context`. The pointer form appears
in some older prose and does not compile.

The same file has `PostResource()`, returning those seven as an
`app.Resource`, so the route file registers them in one line (below).

`c` is a `context.Context`: pass `c` to a repository, the cache, the queue or
mail, not `c.RequestContext()`. Never keep `c` in a goroutine that outlives
the request — it is cancelled when the response is sent.

**An action that is not one of those seven is a sign you want another
resource.** `PostPublishHandler` wants to be `PublicationStoreHandler`;
`UserResetPasswordHandler` wants to be a `PasswordReset` resource with `Create`
and `Store`. Reach for a new resource before adding an eighth method — that is
what keeps a handler file something a reader can predict.

## Handler methods stay lean: parse, delegate, respond

A handler does three things. If it is doing a fourth, that fourth thing
belongs somewhere else.

    func PostStoreHandler(ctx app.Context) error {
        // Validate binds and validates the typed request body and returns
        // the validation error, so a handler does not do either itself.
        in, err := ctx.Validate[inputs.PostInput]()
        if err != nil {
            return err
        }

        post, err := services.PublishPost(ctx, in)
        if err != nil {
            return err
        }

        return ctx.JSON(app.M{"post": post})
    }

Respond with `ctx.JSON(...)`, never `return app.M{…}`: an `app.M` returned as
the error still answers 200 with its JSON in v0.8, but that is deprecated (one
warning per process names the route) and stops compiling in v0.9.

Generate that input with `lemmego gen input post`. It writes a `Validate`
method that receives `app.Context`; use `ctx.Validate[inputs.PostInput]()`
(short for `ctx.Inputs().Validate[...]()`) to bind and validate it without a
per-input constructor or stored context.

Read the rest of the request typed, too, rather than asserting or parsing by
hand — a malformed value is then an error that answers 400 when returned:

    id, err := ctx.ParamAs[int64]("id")          // not strconv.ParseInt(ctx.Param("id"), …)
    page, err := ctx.QueryAs[int]("page")         // errors.Is(err, app.ErrMissingParam) when absent
    limit, err := ctx.QueryOr[int]("limit", 20)   // 20 when absent; still a 400 for ?limit=all
    key, err := ctx.ParamText[uuid.UUID]("key")   // any type with UnmarshalText
    user, ok := ctx.GetAs[*models.User]("user")   // not ctx.Get("user").(*models.User)
    notice, ok := ctx.Flashed[string]("success") // what the previous request flashed

There is no `ctx.Input`, `ctx.SessionString` or `ctx.PopSessionString`: v0.7.0
removed them. Bind with `ctx.Validate[T]()` (or `ctx.ParseInput(&in)` to skip
validation) and read the session with `ctx.SessionAs[string]` and
`ctx.PopSessionAs[string]`. A one-time message for the next page is a flash,
not a session value: `ctx.Flash("success", "Saved")` before the redirect.

A login handler is the same shape — validate, delegate, respond — and the
delegate is `auth.Attempt`, whose error is returned as is (a failed sign-in
is a 422 on `email`):

    func SessionStoreHandler(ctx app.Context) error {
        in, err := ctx.Validate[inputs.LoginInput]()
        if err != nil {
            return err
        }
        if err := auth.Attempt(ctx, in.Email, in.Password, auth.Remember(in.Remember)); err != nil {
            return err
        }
        return ctx.Redirect(auth.Intended(ctx, "/dashboard"))
    }

No repository lookup, no password comparison, no hand-built "invalid
credentials" message in the handler — see the lemmego-auth skill.

What must **not** be in a handler:

- **SQL, or an ORM query.** That is the repository's job.
- **A transaction spanning more than one repository call.** That is a service.
- **Business rules** that another caller — a CLI command, a queued job, a
  second handler — would need. The moment a rule lives in a handler, the job
  that needs it reimplements it slightly differently.

Return the error rather than rendering it. The framework's error handling turns
a typed error into the right status; a handler that writes its own 500 loses
that.

## Database work goes in a repository

With the Lemmego ORM a repository needs no handle: its methods take a context
and query through `orm.Model[T]()`, which runs on the connection — or the
transaction — that context carries. Pass the handler's `c`:

    package post // internal/repos/post

    type PostRepository struct{}

    func Post() PostRepository { return PostRepository{} }

    func (PostRepository) Published(ctx context.Context, page int) (*orm.Page[models.Post], error) {
        return orm.Model[models.Post]().
            Where(orm.Eq("published", true)).
            Latest().
            Paginate(ctx, page, 15)
    }

    // handler
    posts, err := post.Post().Published(c, c.Page())

Things that are easy to get wrong:

- **`lemmego gen repo Post` scaffolds this shape once** into
  `internal/repos/post/`; the file is the project's afterwards. Match an
  existing repository in the project (`internal/repos/user_repo.go`) rather
  than inventing another shape.
- **Pass `c` (or the job's or command's `ctx`), never `context.Background()`**:
  a context with no connection fails with `orm.ErrNoConnection`.
- **Inside `orm.Transaction(c, func(ctx context.Context) error {...})`, pass
  the `ctx` it gives you** to repository methods; they join the transaction
  with no tx parameter. Passing `c` there runs outside the transaction.
- A query used once may stay in the handler as `orm.Model[T]()...All(c)`; a
  query worth a name goes in the repository. With GORM or Bun, the repository
  still resolves the handle from `app.App` in its constructor.

## Services are for work that spans repositories

A service is where a transaction, two repositories, or a repository plus an
outbound call belong — anything that is a *use case* rather than a query.

`lemmego gen service` creates a small service type and constructor under
`internal/services/`. A single-repository call does not need a service, and a
service that only forwards to one repository is a file that makes every change
twice as long to read.

## Route files stay a table of contents

`internal/routes/<concern>.go` holds one exported function per concern, and
`bootstrap/routes.go` lists them:

    // internal/routes/posts.go
    func PostRoutes(a app.App) {
        r := a.Router()
        r.Resource("posts", handlers.PostResource()).   // posts.index … posts.destroy
            Where(app.Digits).                            // {id} is digits, or 404
            Writes().UseBefore(auth.Protected)            // POST, PUT, PATCH, DELETE
    }

    // bootstrap/routes.go
    func LoadRoutes() []app.RouteCallback {
        return []app.RouteCallback{
            routes.WebRoutes,
            routes.ApiRoutes,
            routes.PostRoutes,
        }
    }

A route file declares **paths, middleware and the handler to call**. An inline
closure with a body is acceptable for a one-line health check or a ping; it is
not acceptable for anything with a branch in it. If a route's closure has grown
an `if`, it has become a handler and belongs in `internal/handlers`.

**Name every route a redirect, a link, an email or a test points at**, and build
its address from the name — `c.RedirectRoute("posts.show", post.ID)`,
`c.URL("posts.show", post.ID)` (absolute, from APP_URL), `c.RoutePath(...)`,
`app.URL(ctx, ...)` in a job, `signedurl.Route(ctx, name, ttl, ...)` for a
signed link, `a.Route(name, ...)` in an apptest test. Never concatenate a path
by hand. A resource names its routes; `r.Get(...).Name("posts.feed")` names
one, and a group's `.Name("admin.")` prefixes its routes' names. Two routes
with one name stop the boot, and a route registered after the application
started serving panics — register in route callbacks and providers only.
Fields of `app.Resource` left nil register no route; `r.APIResource` drops
Create and Edit; `.Param("post")` renames `{id}`.

Add a new concern as a new file plus one line in `LoadRoutes()`, rather than
growing `ApiRoutes` — a route file that needs scrolling is one nobody reads
before adding a duplicate path.

## Commands are plain cobra, printing through console

`lemmego gen command prune_drafts` writes an `app.Command` in
`internal/commands/`. Print and prompt through `console.From(cmd)`
(`lemmego.org/cmder/console`), not `fmt.Println`:

    out := console.From(cmd)
    if !out.Confirm("Delete them for good?") { // an empty answer, or no stdin, is no
        return nil
    }
    out.Table([]string{"ID", "Title"}, rows)
    out.Success("Pruned %d drafts", n)

It writes to cobra's own streams (so `cmd.SetOut`/`SetIn` test it), colours
only on a terminal, sends `Warn` and `Error` to stderr, and has `Ask`, `Choose`
and `Progress`. Its methods take a format string: print a variable with
`out.Info("%s", s)`. Return an error from `RunE` to exit non-zero.

## Configuration

Every framework module reads its own environment variables (`DB_*`,
`SESSION_*`, `CACHE_*`…), listed in `.env.example`. Do not write a
configuration file for a module: set the variable, or change the module's
configuration in its provider's `Configure` hook. The application's own
variables are fields of `configs.Settings` in `internal/configs/configs.go`,
read in `New(env *config.Env)` and registered with
`app.WithSettings(configs.New)` in `bootstrap.App()` — the `app.Bundle` that
`cmd/app` runs and `internal/testapp` boots in tests (older projects pass it
to `app.Configure` and `apptest.WithSettings` instead). A new variable is a field, a line
in `New`, and a line in `.env.example`.

Everything is read once, before any provider starts, and boot fails with every
missing or unreadable variable listed. An empty value is unset.

Read it from the application you are in:

| Where | The framework's | The app's settings | A module's |
| --- | --- | --- | --- |
| handler | `c.Config().URL` | `configs.From(c)` | `app.Lookup[*session.Config](c.App())` |
| provider | `a.Config()` | `app.Lookup[*configs.Settings](a)` | `app.Lookup[*db.Config](a)` |
| job, hook, command, repository | `app.ConfigFrom(ctx)` | `configs.From(ctx)` | `app.GetFrom[*cache.Config](ctx)` |

A provider that needs a variable to be constructed goes in `app.Lazy`; one
that belongs only outside production goes in `app.When`. A provider wrapping a
module's provider implements `Unwrap() app.Provider`. Open a project file with
`app.ConfigFrom(ctx).Path("resources/...")`, never a path relative to the
working directory.

## Before you write any of it

- `list-routes` — what this application already serves, so you do not add a
  second route for the same path.
- `list-modules` — whether a published module already does what you are about
  to build. There are modules for multi-tenancy, roles and permissions,
  translation, search, billing and more, and `module-api` cannot see them until
  they are in `go.mod`.
- `module-api` — the real signatures, before calling anything you have not read
  in this session.
