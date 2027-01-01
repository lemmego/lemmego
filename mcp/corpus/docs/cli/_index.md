---
title: "CLI & Generators"
type: docs
prev: docs/oauth2/third-party-apis
next: docs/testing/
weight: 170
sidebar:
  open: true
---

The `lemmego` command is how you do everything around your application that
is not writing code: create a project, run it while you work with your changes
picked up automatically, generate the boilerplate for a new model or handler,
apply database changes, and build for production.

Everything here runs from inside your project directory.

## Installation

```shell
# Via installer (offers to install missing Go, Node.js and Air)
curl -fsSL https://get.lemmego.org | sh

# Via Go — installs a binary called `cmd`; rename it to `lemmego`
go install lemmego.org/cli/cmd@latest
```

Verify:

```shell
lemmego --version
```

To move to a newer release later, run [`lemmego upgrade`](#lemmego-upgrade).

## Project Scaffolding

### `lemmego new <dirname>`

Creates a new Lemmego project with interactive configuration.

**Arguments:**
- `<dirname>` — Directory name for the new project

**Interactive prompts.** The first question asks how much you want to be asked:

- **Quick start** — module name, preset, auth and (for MVC) the frontend.
  Everything else takes a sensible default: SQLite, the Lemmego ORM, a file
  cache, a SQL queue, file sessions and local storage.
- **Customise** — pages through a driver for each part of the project.

The full set of questions:

| Question | Options | Default |
|---|---|---|
| Module name | a Go module path | — |
| Preset | `mvc`, `rest_api` | `mvc` |
| Authentication | yes / no | yes |
| Frontend (MVC only) | Go Templates, Templ, Inertia React, Inertia Vue, Templ + Inertia React, Templ + Inertia Vue | Go Templates |
| Database | SQLite, PostgreSQL, MySQL, **None** | SQLite |
| SQL layer | [Lemmego ORM](/docs/orm/), GORM, Bun | Lemmego ORM |
| Cache | File, Memory, Redis, **None** | File |
| Queue | SQL, Redis, **None** | SQL |
| Sessions | File, Memory, Redis | File |
| Storage | Local, Amazon S3 | Local |
| GPA (experimental) | yes / no, with `--exp` | no |

**Flags**, for `--non-interactive`:

| Flag | |
|---|---|
| `--module <path>` | Go module path — required |
| `--preset <mvc\|rest_api>` | |
| `--frontend <preset>` | MVC only |
| `--database <sqlite\|mysql\|postgres\|libsql\|none>` | `libsql` needs a server; see [libSQL](/docs/database/libsql/) |
| `--orm <orm\|gorm\|bun\|none>` | The SQL layer, not the backend |
| `--cache <file\|memory\|redis\|none>` | |
| `--queue <sql\|redis\|none>` | |
| `--session <file\|memory\|redis\|database>` | `database` needs a database; it writes the `sessions` migration |
| `--disk <local\|s3>` | |
| `--redis` | Use Redis for anything left unset |
| `--auth` | Scaffold registration, login and logout (default true) |
| `--gpa` | Wire the ORM through [GPA](/docs/database/) |
| `--exp` | Offer the experimental GPA question |

**Examples:**

```bash
# A blog on Postgres with Redis behind everything
lemmego new blog --non-interactive \
  --module github.com/me/blog \
  --database postgres --frontend inertia_react --redis

# A JSON API with no database, cache or queue
lemmego new api --non-interactive \
  --module github.com/me/api \
  --preset rest_api \
  --database none --cache none --queue none --auth=false
```

## Leaving a part out

The database, cache and queue each have a **None**. Choosing it removes the
dependency from `go.mod`, the provider from `bootstrap/providers.go`, and
the environment variables from `.env.example`. A project with all three set to none requires only
`lemmego.org`.

Sessions and storage have a driver choice but no None. The HTTP server wraps
its router in the session manager, and sessions carry the CSRF token,
validation errors and flash messages — an application without one could not
render its own error pages.

Two combinations are refused rather than scaffolded, because they would build
and then fail:

- a SQL queue with no database
- authentication with no database, since it scaffolds a users table, a
  migration and repositories that resolve the connection

**Post-creation:** Runs `go mod tidy`, generates app key, optionally builds frontend assets.

## Where generated code goes

`lemmego gen` writes into the directories your project configures, not fixed
ones. They are `app.Config.Paths`, and each has an environment variable:

| `Paths` field | Env variable | Default |
|---|---|---|
| `ModelPath` | `MODEL_PATH` | `./internal/models` |
| `HandlerPath` | `HANDLER_PATH` | `./internal/handlers` |
| `InputPath` | `INPUT_PATH` | `./internal/inputs` |
| `MigrationPath` | `MIGRATION_PATH` | `./internal/migrations` |
| `ConfigPath` | `CONFIG_PATH` | `./internal/configs` |
| `CommandPath` | `COMMAND_PATH` | `./internal/commands` |
| `ServicePath` | `SERVICE_PATH` | `./internal/services` |
| `DTOPath` | `DTO_PATH` | `./internal/dto` |
| `MiddlewarePath` | `MIDDLEWARE_PATH` | `./internal/middleware` |
| `RoutePath` | `ROUTE_PATH` | `./internal/routes` |
| `AIAgentPath` | `AI_AGENT_PATH` | `./internal/ai/agents` |

Set them in `.env`, or in code with `app.WithAppConfig`:

```go
app.WithAppConfig(func(cfg *app.Config, _ *app.ConfigContext) {
    cfg.Paths.ModelPath = "./domain/models"
})
```

Move models to `./domain/models` and the next generated model goes there. The
directory is created if it does not exist.

The CLI cannot resolve your project's configuration itself — a hook is Go
source only your project can execute — so it asks the project with
`go run ./cmd/app config:paths`, which costs one build per generator run.
Outside a project, or if the project does not compile, the defaults above are
used and the CLI says so.

`MIGRATIONS_DIR` still overrides the migration path, because `lemmego run
migrate` reads it too and the two have to agree.

## Running & Development

### `lemmego run [args]`

Runs the application via `go run ./cmd/app`.

- Checks the project is a valid Lemmego project
- Generates Templ files if `.templ` files exist
- Builds frontend assets if `package.json` exists — **skipped** for a
  namespaced command such as `mcp:serve` or `tasker:work`, and for
  `migrate`, `rollback`, `key` and `inspire`, none of which serve a page
- Passes any additional args to the Go binary
- Forwards stdin, stdout and stderr, so a command can prompt, read a pipe, or
  speak a protocol over stdio

### `config:check`

```shell
lemmego run config:check      # or: go run ./cmd/app config:check
```

Reads every configuration — the framework's, your settings, each provider's —
without starting a provider, and exits 1 with the list of every variable that
is missing or cannot be read. The one connection it opens is to a MySQL or
MariaDB server, to ask which of the two it is: a `DB_DRIVER` that does not
match is a problem, and a server it cannot reach a warning. Run it against
each environment before you deploy. See
[When configuration is read](/docs/configuration#when-configuration-is-read).

### `lemmego dev`

Starts the development server with hot reload. Orchestrates up to five parallel processes:

```shell
lemmego dev [--host address] [--port number] [--proxy=false]
```

`--host` and `--port` override the app server's bind address for this run.
For example, `lemmego dev --host 0.0.0.0 --port 8080` makes the app reachable
from other devices on the local network. If omitted, the app uses `APP_HOST`
and `APP_PORT` from its environment; generated projects default to all
interfaces on port `1490`.

1. **the Inertia renderer** — `node --watch bootstrap/ssr/ssr.js` on `:13714`, with `vite build --ssr --watch` keeping that bundle current (if it exists)
2. **vite dev** — Frontend dev server (if `package.json` exists)
3. **sqld** — a [libSQL](/docs/database/libsql/) server, when `DB_DRIVER=libsql`, `DB_URL` points at your own machine and nothing is answering there yet
4. **the Go application** — built and swapped in on every save, served on `:1490`
5. **templ generate --watch** — Templ file watcher (if `.templ` files exist)

Output is color-coded with `[ssr]`, `[ssr-build]`, `[vite]`, `[libsql]`, `[go]`, `[app]` and `[templ]` prefixes.

`dev` builds the Go application itself, one build at a time. The operating
system tells it about each save, and a build starts 25 ms after the saves stop
(300 ms after a `.templ` save, so that `templ generate` has written its Go
first); where notifications cannot be set up, it says so and checks the tree
every 300 ms instead. A save during a build cancels it — `go build` and the
compiler processes it started — and the fresh build that follows is the only
one running. A failed build prints its error and the previous binary keeps
serving. `[go]` says what is happening — `Building…` or `Rebuilding… (change
in <file>)`, `Built in <duration>`, then `Ready at <url>` once the new build is
answering. The `[build]` table of `.air.toml` configures it: `cmd`, `bin`,
`args_bin`, `exclude_dir`, `include_ext` and `exclude_regex`. Air itself is
not needed.

A rebuild costs no downtime. `dev` holds the application's address behind a
small proxy and runs each build on a loopback port of its own, setting
`APP_HOST` and `APP_PORT` for it, and `APP_URL` to the address the browser uses
when your project leaves it unset. The new build boots and answers one warm-up
request (`/__lemmego/dev/ready`, which is a 404) while the previous one keeps
serving; then the proxy switches to it, and only then is the previous one
stopped — interrupted and then terminated, which a Lemmego application takes
as a restart: it gives open connections 100 ms and leaves its providers alone.
A request that arrives while no build is up — the first build, say — waits for
one instead of being refused. WebSockets and event streams pass through, and
reconnect to the new build when the old one stops.

If your application cannot run beside its previous build — it holds a lock
file, listens on a second port, or uses a database only one process may open —
the first rebuild finds out, says so, and from then on each build stops the
previous one before it starts. `--proxy=false` turns the proxy off: the
application listens on the address itself, and each rebuild stops it before
starting the next.

The database starts before the Go application, because your application migrates its queue
tables at startup and cannot boot without one. If a server is already answering
on that address, `dev` checks that it can run a query and leaves it alone; if
something is listening but cannot, `dev` tells you and stops rather than
letting your application panic against it.

Build the renderer's bundle once and `dev` uses it from then on:

```shell
pnpm build:ssr
```

Without it your pages are rendered by the Vite dev server instead, which
compiles them on demand — so the first page you open after starting `dev`
takes a while. `dev` tells you so, and tells you the command above. See
[Inertia](/docs/frontend/inertia) for the difference between the two
renderers. Once the bundle exists, `dev` rebuilds it on every component
change and restarts the renderer with it, so the server-rendered HTML keeps
up with your code.

### `lemmego build`

Builds frontend assets:
- Runs `templ generate` if `.templ` files exist
- Runs `npm run build` / `yarn build` / `pnpm build` if `package.json` exists

### `lemmego mcp:install`

Configures AI coding agents to use this project's MCP server — writing
`.mcp.json`, the guideline block in `CLAUDE.md`/`AGENTS.md`, on-demand skills
and the project-rules index. See [AI Agents (MCP)](/docs/mcp).

It does not boot the application, so it works in a project that cannot yet run
— which is when you usually want to wire up an editor. If the project has no
MCP server registered, it says so and prints the two steps.

```shell
lemmego mcp:install                  # every supported agent
lemmego mcp:install --agent cursor   # just one
lemmego mcp:install --no-skills      # skip a part
```

## Code Generation

All `gen` subcommands support `-i` / `--interactive` for field-by-field configuration via TUI forms.

### `lemmego gen handlers <name>`

Generates CRUD handler stubs in `internal/handlers/`.

Creates 7 handler methods: `Index`, `Create`, `Show`, `Store`, `Edit`, `Update`, `Delete`.

```shell
lemmego g handlers Task
# Creates: internal/handlers/task_handlers.go
```

The file also has `TaskResource()`, which returns the seven handlers as an
`app.Resource`, so registering them is one line —
`r.Resource("tasks", handlers.TaskResource())`. See
[Resource routes](/docs/http/routing#resource-routes).

### `lemmego gen model <name>`

Generates a model struct in `internal/models/`.

```shell
lemmego g model Product
# Creates: internal/models/product.go
```

Supports field types: `int`, `uint`, `int64`, `uint64`, `float64`, `string`, `bool`, `time.Time`.

Supports relation types (via `-i`): one-to-one, one-to-many, many-to-one, many-to-many.

### `lemmego gen migration <name>`

Generates a timestamped migration file in `internal/migrations/`.

```shell
lemmego g migration create_orders_table
# Creates: internal/migrations/20250708120000_create_orders_table.go
```

### `lemmego gen input <name>`

Generates an input validation struct in `internal/inputs/`.

```shell
lemmego g input CreateOrder
# Creates: internal/inputs/create_order_input.go
```

Supports validation rules: Required, Unique (with table/column spec).
The generated input implements `Validate(app.Context)` and is bound and
validated with `c.Inputs().Validate[inputs.CreateOrderInput]()`, without a
per-input constructor or a stored context field.

### `lemmego gen dto <name>`

Generates a response struct — what a JSON response says about a resource —
in `internal/dto/`, one package per resource with `--dir`. Each `--field
name:type` becomes a field with a snake_case JSON tag (an `id` when none is
given), and `--model` adds constructors that copy those fields from the model:

```shell
lemmego g dto article --dir articles --model Article --field id:uint64 --field title:string
# Creates: internal/dto/articles/article.go
#   type Article struct { ID uint64 `json:"id"`; Title string `json:"title"` }
#   func ArticleFrom(model *models.Article) Article
#   func ArticlesFrom(models []models.Article) []Article   // [] when empty, never null
```

Return the DTO rather than the model, so a column added to the table is not
published by accident.

### `lemmego gen repo <Model>`

Scaffolds a repository for a model, once, in a package of its own below
`internal/repos/` — named for the model in lowercase letters — with `Find`,
`Latest` and `Create` over `orm.Model`, whose connection comes from each
call's context:

```shell
lemmego g repo Post
# Creates: internal/repos/post/post_repo.go   (package post)
#   post.Post().Find(c, id)

lemmego g repo Refund --dir billing   # internal/repos/billing/refund_repo.go
lemmego g repo Invoice --flat         # internal/repos/invoice_repo.go, package repos
```

A package per resource keeps rebuilds short: everything in one package is
compiled together, so a single `internal/repos` package recompiles whole,
with everything that imports it, after an edit to any repository. `--flat`
keeps that one package, as projects generated earlier have it. An existing
file is never overwritten.

### `lemmego gen factory <Model>`

Scaffolds a [test factory](/docs/testing#factories) for a model, once, in
`internal/factories/` beside the models (`--dir` for a package below it). It
reads the model with the Go type checker and gives each field a fake value by
its name and type — a unique email for an email, a name for a name, a
sentence for a title, a paragraph for a body, numbers, booleans and times —
leaving out the primary key, the timestamps and relations, with a comment
showing `factory.For` beside a foreign key:

```shell
lemmego g factory Post
# Creates: internal/factories/post.go
#   var Post = factory.New(func(f *fake.Faker) models.Post {
#       return models.Post{Title: f.Sentence(4), Body: f.Paragraph(), Published: f.Bool()}
#   })
```

The file is yours afterwards: it carries no `DO NOT EDIT`, `lemmego generate
--check` ignores it, and a second run refuses to overwrite it.

### `lemmego gen auth-adapter`

Scaffolds the `auth.Users` for a GORM or Bun user model, once, in
`internal/repos/auth_users.go`: the two lookups `auth` signs people in with,
by id and by the column they type. It reads the model's ID type and password
field from its source. The Lemmego ORM needs no adapter — use
`ormauth.Users[models.User]()`.

```shell
lemmego gen auth-adapter --orm gorm
# Creates: internal/repos/auth_users.go
#   type AuthUsers struct{}   // give it to &auth.Provider{Users: repos.AuthUsers{}}
```

| Flag | Default | |
|---|---|---|
| `--orm` | — | `gorm` or `bun` (required) |
| `--model` | `User` | the user model |
| `--login` | `email` | the column people sign in with |
| `--password` | `Password` | the model's field holding the bcrypt hash |

The file is yours afterwards, and a second run refuses to overwrite it. See
[Authentication](/docs/security/authentication#gorm-and-bun-a-generated-adapter).

### `lemmego gen form <name>`

Generates a form component.

```shell
lemmego g form UserForm
lemmego g form UserForm -f templ    # Templ flavor
```

- React output (`-f react`, default): `resources/js/Pages/Forms/UserForm.tsx`
- Templ output (`-f templ`): `templates/user_form.templ`

Form field types: text, textarea, integer, decimal, boolean, radio, checkbox, dropdown, date, time, datetime, file.

### `lemmego gen command <name>`

Generates a CLI command in `internal/commands/`, run as `lemmego run <name>`
once it is listed in `bootstrap.LoadCommands()`:

```shell
lemmego g command prune_drafts    # internal/commands/prune_drafts.go, "prune-drafts"
```

A command is a plain [cobra](https://github.com/spf13/cobra) command. What it
prints and asks goes through `console.From(cmd)` (`lemmego.org/cmder/console`):

```go
RunE: func(cmd *cobra.Command, args []string) error {
    out := console.From(cmd)
    drafts, err := repos.Post().StaleDrafts(cmd.Context())
    if err != nil {
        return err
    }
    rows := make([][]string, 0, len(drafts))
    for _, d := range drafts {
        rows = append(rows, []string{strconv.FormatUint(d.ID, 10), d.Title})
    }
    out.Table([]string{"ID", "Title"}, rows)
    if !out.Confirm("Delete them for good?") {
        return nil
    }
    // …
    out.Success("Pruned %d drafts", len(drafts))
    return nil
},
```

| Method | Does |
|---|---|
| `Line`, `Info` | a line on stdout |
| `Success` | a line on stdout, with a green mark on a terminal |
| `Warn`, `Error` | `warning: …` and `error: …` on stderr |
| `Table(headers, rows)` | columns padded to their widest cell |
| `Confirm(question)` | `true` for `y` or `yes`; an empty answer, or no input at all, is `false` |
| `Ask(question, fallback)` | a line of text, or `fallback` |
| `Choose(question, options, fallback)` | the index of a numbered option |
| `Progress(total)` | a bar with `Advance(n)` and `Finish()` |

It writes to cobra's own streams, so `cmd.SetOut` and `cmd.SetIn` capture and
answer it in a test. Colour and the redrawing progress bar appear only on a
terminal (and not with `NO_COLOR`): CI and a pipe get plain text, and a
progress bar there is one line when it finishes. The methods take a format
string, so print a variable as `out.Info("%s", s)`. Returning an error from
`RunE` is what makes the command exit non-zero.

## Generated files

Some code is better written by a program than by you: a list of every type
that implements something, kept in step with your source as it changes. Those
files end in `_gen.go`, start with this line, and are committed with the rest
of your code:

```go
// Code generated by lemmego generate <name>. DO NOT EDIT.
```

Don't edit one by hand — your change would be overwritten. Change the source it
was generated from, then bring the generated files up to date:

```shell
lemmego generate           # write what is missing or out of date
lemmego generate --check   # write nothing; fail if anything is out of date
```

`lemmego generate` writes each file that is missing or differs, removes one a
generator no longer produces, and never touches a file it didn't generate.
Running it twice changes nothing. Put `--check` in CI: it exits non-zero and
lists each stale file with the command that fixes it.

You don't have to remember either. A new project has
`bootstrap/generated_test.go`, which does what `--check` does, so `go test
./...` fails when a generated file is out of date.

The generators:

| Generator | Writes |
|---|---|
| `jobs` | `jobs_gen.go` in each package under `internal/jobs` that has jobs, registering every type whose pointer has `Handle(context.Context) error` — see [Registering jobs](/docs/queue#registering-jobs) |

Run one generator by name with `lemmego generate jobs`.

### `lemmego gen jobs`

The same as `lemmego generate jobs`: writes the `jobs_gen.go` files that
register your queued jobs. Run it after you add, rename or remove a job in
`internal/jobs`; `--check` writes nothing and fails if a file is out of date.

```shell
lemmego gen jobs
# wrote internal/jobs/jobs_gen.go (jobs)
```

## Maintenance

### `lemmego upgrade`

Replaces the `lemmego` binary you ran with a released one — the latest, or the
version you name. `lemmego update` does the same.

```shell
lemmego upgrade                    # the latest release
lemmego upgrade --version v0.8.10  # a specific release; 0.8.10 works too
lemmego upgrade --force            # reinstall the version you already have
```

If you already have the version you asked for, it says so and changes
nothing, unless you pass `--force`. Older releases can be installed the same
way, so `--version` is also how you roll back.

Before anything is replaced, the download is checked against the `.md5`
checksum published with the release, and the new binary is run once with
`--version`. A binary that fails either check — a corrupted download, or one
built for another platform — is discarded and the one you have stays in
place. A release with no published checksum is refused. On macOS and Linux
the swap is a single rename, so an interrupted upgrade cannot leave you
without a working `lemmego`.

`lemmego upgrade` replaces the CLI only. Each project pins the framework in its
own `go.mod`; update that with `go get lemmego.org@<version>`.

If the directory holding the binary isn't writable by you, such as
`/usr/local/bin`, the command stops and says so. Run it with the permissions
that directory needs:

```shell
sudo lemmego upgrade
```

If `lemmego upgrade` is an unknown command, re-run the installer once to get a
CLI that has it:

```shell
curl -fsSL https://get.lemmego.org | sh
```

## Inertia SSR

### `lemmego inertia-ssr start`

Starts the Inertia SSR Node.js server.

```shell
lemmego inertia-ssr start --port 13714 --host 127.0.0.1
```

Writes the process ID to `.ssr.pid`.

### `lemmego inertia-ssr stop`

Stops the running SSR server via PID file. Sends SIGTERM, falls back to SIGKILL.

### `lemmego inertia-ssr check`

Checks if the SSR server is running. Exits with code 1 if not.

## ORM-Specific Commands

### `lemmego gorm:model`

Interactive GORM model generation with `gorm:` struct tags.

### `lemmego gorm:repo`

Generates GORM repository files in `internal/repos/`.

### `lemmego bun:model`

Interactive Bun model generation with `bun:` struct tags.

### `lemmego bun:repo`

Generates Bun repository files in `internal/repos/`.

## Next steps

- [Project structure](/docs/project-structure) — where the generated files
  land.
- [Migrations](/docs/migrations/) — the migration commands in context.
- [Deployment](/docs/deployment/) — the production build.
