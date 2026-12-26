# Lemmego CLI

[![Go Reference](https://pkg.go.dev/badge/lemmego.org/cli.svg)](https://pkg.go.dev/lemmego.org/cli)
[![Coverage Status](https://coveralls.io/repos/github/lemmego/lemmego/badge.svg?branch=main)](https://coveralls.io/github/lemmego/lemmego?branch=main)
[![codecov](https://codecov.io/gh/lemmego/lemmego/branch/main/graph/badge.svg)](https://codecov.io/gh/lemmego/lemmego)

The `lemmego` binary. It generates a new project, generates code inside one,
and runs the development loop for it.

```sh
lemmego new my-app --non-interactive --module github.com/me/my-app
cd my-app
lemmego run migrate up
lemmego dev
```

Where a command's behaviour is surprising, this page says why, so you do not
have to rediscover it.

## Installation

**macOS and Linux**

```sh
curl -fsSL https://get.lemmego.org | sh
```

**Windows**

```powershell
irm https://get.lemmego.org/ps1 | iex
```

The installer checks for Go, Node.js and Air, and asks before installing each
missing tool. It downloads stable Go and Node.js releases from their official
sites and installs Air with `go install`. Downloads are checksum-verified and
the tools are placed in a user-owned directory added to `PATH`. Go and Air are
needed to run `lemmego dev`; Node.js is only needed for JavaScript frontends.
You can decline any tool and install it later. Restart an existing terminal
after installation so it reads the updated `PATH`.

Both resolve the newest GitHub release and take the same installer options, so
neither script needs editing when a version ships:

| Variable | Default | Meaning |
|---|---|---|
| `LEMMEGO_VERSION` | the latest release | Pin a version, e.g. `v0.19.5` |
| `LEMMEGO_INSTALL_DIR` | `~/.local/bin`, `%LOCALAPPDATA%\Programs\Lemmego\bin` | Where the CLI binary lands |
| `LEMMEGO_TOOLS_DIR` | `~/.local/share/lemmego`, `%LOCALAPPDATA%\Lemmego\tools` | Where Go, Node.js and Air are installed |
| `LEMMEGO_INSTALL_MISSING_TOOLS` | unset (prompts) | Set to `1` to install every missing tool without prompting |

The installer writes these directories to the user’s shell profile or Windows
user `PATH`. On macOS and Linux it reads from `/dev/tty`, so the prompt still
works when the script is piped from `curl`.

**From source**

```sh
go install lemmego.org/cli/cmd@latest
```

This installs a binary called `cmd`, because that is the package's directory
name — rename it to `lemmego`. A binary built this way reports its module
version; a binary built from a checkout reports `dev+<commit>`. Neither is a
hardcoded string, because a hardcoded version is always valid and so goes
stale without anything failing.

```sh
lemmego --version
```

## `lemmego new` — create a project

```sh
lemmego new my-app
```

**It creates `./my-app`, not a project in the current directory.** The
directory is created if it does not exist and must be empty if it does.

Interactively, the first question is the module path and the second is how
much else you want to be asked:

- **Quick start** — SQLite, the Lemmego ORM, file cache, SQL queue, file
  sessions, local disk. You still choose the preset, whether to scaffold
  authentication, and the frontend.
- **Customise** — a driver for each part.

`--exp` adds one more question in custom mode, for GPA. It gates the question
only; `--gpa` works without it.

### Non-interactive

```sh
lemmego new my-app --non-interactive \
  --module github.com/me/my-app \
  --preset mvc --frontend inertia_react \
  --database postgres --orm orm \
  --cache redis --queue redis --session redis \
  --disk s3
```

`--module` is the one required flag. Everything else falls back to the same
defaults the interactive form preselects — one `defaultProjectConfig`
function feeds both paths, because they used to disagree: interactively the
default was whichever option happened to be listed first, and
non-interactively it was a bool flag's zero value, so the same command
produced different projects depending on how it was invoked.

| Flag | Values | Default |
|---|---|---|
| `--module` | a Go module path | **required** |
| `--preset` | `mvc`, `rest_api` | `mvc` |
| `--frontend` | `go_templates`, `templ`, `inertia_react`, `inertia_vue`, `templ_inertia_react`, `templ_inertia_vue` | `go_templates` |
| `--database` | `sqlite`, `mysql`, `postgres`, `none` | `sqlite` |
| `--orm` | `orm` (Lemmego), `gorm`, `bun`, `none` | `orm` |
| `--cache` | `file`, `memory`, `redis`, `none` | `file` |
| `--queue` | `sql`, `redis`, `none` | `sql` |
| `--session` | `file`, `memory`, `redis` | `file` |
| `--disk` | `local`, `s3` | `local` |
| `--auth` | bool | `true` |
| `--gpa` | bool | `false` |
| `--redis` | bool | `false` |
| `--exp` | bool | `false` |
| `--non-interactive` | bool | `false` |

`--redis` is shorthand for "use Redis for whatever I did not name". It moves
the *defaults* for cache, queue and sessions, so an explicit `--cache file`
alongside it still wins.

An unrecognised value is an error naming the accepted ones, not a silent
fallback.

### What one answer implies about another

- **A REST API ignores `--frontend`.** No frontend overlay is applied at
  all; the field is pinned to `go_templates` only so the stubs have a value
  to compare against.
- **No database means no ORM and no GPA.** The connector is what registers
  the connection, and GPA is registered by the connector.
- **There is no `--session none`.** The server builds its handler as
  `session.LoadAndSave(router)`, and the session carries the CSRF token,
  validation errors and flash messages — an application without one cannot
  render its own error pages.
- **`--cache none` is not the null store.** It leaves the cache out of the
  project entirely: no dependency, no provider, no `CACHE_*` lines. The cache
  module's `null` store is registered and configured and simply misses every
  read.
- **Redis is derived, never declared.** The connection block is written
  whenever some driver needs it — a session driver, a cache store, a queue —
  so you cannot end up having selected a driver whose connection was never
  written.

Three combinations are refused rather than scaffolded, because each one
builds cleanly and then fails at runtime: a SQL queue with no database,
authentication with no database, and GPA with no database.

### What `new` does after scaffolding

In order: renames the module throughout, formats the tree, copies
`.env.example` to `.env`, creates `storage/database.sqlite`, installs Node
modules and builds the frontend if the preset has one, runs `templ generate`
if the preset has templates, runs `go mod tidy`, and writes an `APP_KEY`.

The key is written here, with `crypto/rand` over the standard library, rather
than by shelling out to the project's own `appkey` command — that is how it
used to work and it could not work. Reaching that command goes through
`lemmego run`, which boots the generated application, and the application
cannot boot until somebody has filled in database credentials. So the step
printed "Generating app key" and then panicked with "DB Username is
required", and **every new project started life with no key at all**, which
means it could not authenticate anybody. The project keeps its own `appkey`
command for rotating the key later, when the database does work.

## `lemmego dev` — the development loop

```sh
lemmego dev [--host address] [--port number] [--proxy=false]
```

Starts Vite (if there is a `package.json`), then the Go application, then
`templ generate --watch` (if there are `.templ` files), with each process's
output prefixed and coloured. Ctrl+C stops all of them.

The Go application is rebuilt by `lemmego dev` itself, one build at a time.
The operating system tells it about each save (kqueue, inotify,
ReadDirectoryChangesW; it polls every 300 ms only where that cannot be set
up), and a build starts 25 ms after the saves stop — 300 ms after a `.templ`
save, so that `templ generate` has written its Go first. A save during a build
cancels it — `go build` and the compiler processes it started — and the fresh
build that follows is the only one running. A failed build prints its error
and the previous binary keeps serving. It prints `Building…` or
`Rebuilding… (change in <file>)`, then `Built in <duration>` and `Ready at
<url>` once the new build is answering. The build command, binary, its
arguments and what is watched come from the `[build]` table of `.air.toml`
(`cmd`, `bin`, `args_bin`, `exclude_dir`, `include_ext`, `exclude_regex`);
air itself is no longer needed.

A rebuild costs no downtime. `lemmego dev` holds the application's address
behind a small proxy and runs each build on a loopback port of its own
(setting `APP_HOST`, `APP_PORT`, and `APP_URL` when the project leaves it
unset): the new build boots and answers one warm-up request
(`/__lemmego/dev/ready`, a 404) while the previous one keeps serving, then
takes over, and only then is the previous one stopped — interrupted and then
terminated, which a Lemmego application takes as a restart and stops in about
100 ms. Requests that arrive while no build is up wait for one rather than
being refused. An application that cannot run beside its previous build (a
lock file, a second port) is detected on the first rebuild, and from then on
each build stops the previous one first. `--proxy=false` lets the application
listen on the address itself, as before.

Use `--host` and `--port` to override the application's bind address for this
run. For example, `lemmego dev --host 0.0.0.0 --port 8080` makes the app
reachable on the local network. If omitted, the app uses `APP_HOST` and
`APP_PORT` from its environment (the generated app defaults to all interfaces
on port `1490`).

**Vite goes first, and is waited for.** An Inertia project's server-side
renderer is either the standalone SSR bundle or the Vite dev server. If the Go
process booted before Vite it would find no hot file and strict SSR, which is
on outside production, could turn the first render into a 500. A stale hot
file from a previous run is removed before the wait, because it would be
believed instantly and point at a dev server that is gone.

The wait is bounded at 20 seconds and is not fatal: a project may have a
`package.json` and no Vite, and the right answer then is to start the Go
server and let its own errors say so.

If `bootstrap/ssr/ssr.js` exists, `lemmego dev` starts it on
`127.0.0.1:$INERTIA_SSR_PORT` and points the Go app at it. The default port is
`13714`. Set a different `INERTIA_SSR_PORT` in each project's `.env` to run
multiple Lemmego projects side by side. The generated SSR entry reads the
port when it starts, so changing only the port does not require rebuilding
the bundle. A deployed application, with no `INERTIA_SSR_URL`, renders
against `127.0.0.1:$INERTIA_SSR_PORT` too. The `inertia-ssr check` command uses
the same configured port; `--port` can still override it. Without the bundle,
dev uses the Vite SSR endpoint. Set
`INERTIA_SSR=false` to disable SSR and skip starting the standalone renderer.

## `lemmego build` — build assets for a deploy

```sh
lemmego build
```

Runs `templ generate`, then the `build` npm script, then — only when the
project has an SSR entry point (`resources/js/ssr.{tsx,jsx,ts,js}`) **and** a
`build:ssr` script — the SSR build. Not running that second build is why "the
bundle has never been built" was the normal state of every Inertia project:
the documented build command never built it.

Last, and unconditionally, it deletes `public/hot`. That file points both the
asset tags and the server-side renderer at a Vite dev server; left behind in
a build it produces a deploy whose CSS and JS 404 and whose markup is never
server-rendered, with nothing in the logs to say why.

## `lemmego run` — run the application

```sh
lemmego run                 # start the HTTP server
lemmego run migrate up
lemmego run migrate down
lemmego run migrate create add_posts_table
lemmego run appkey
lemmego run schedule:work
```

`run` passes everything after it to `go run ./cmd/app`, so it reaches any
command the application or its providers register. Flags are not parsed by
the CLI, so the application's own flags arrive intact.

Frontend assets are rebuilt first **only for commands that serve HTTP**. A
bare `run`, or one whose first argument is not a subcommand, rebuilds; a
namespaced command (anything containing `:`) and `inspire`, `key`, `migrate`
and `rollback` do not.

## `lemmego frontend sync` — build package-owned web contributions

Run this before Vite when a Go dependency contributes Inertia pages through a
`lemmego.frontend.json` manifest:

```sh
lemmego frontend sync
```

The CLI discovers manifests from the packages in `go list -deps -json
./cmd/app` and writes `.lemmego/frontend.generated.json`, which
`@lemmego/vite` exposes as `virtual:lemmego/pages` and
`virtual:lemmego/modules`. A module's `peerDependencies` are requirements for
the host's JavaScript project; install them in the host `package.json`. Sync
warns about peer packages missing from the host manifest but does not change
the package manager's files or block a backend-only build. `@lemmego/vite`
resolves the framework runtime and the declared peers from the host root, since
module source in the Go module cache has no `node_modules` above it; any other
bare import in module source does not resolve.

The same sync runs automatically before `lemmego dev`, `lemmego build`, and
HTTP-serving `lemmego run` commands.

## `lemmego mobile sync` — build the selected mobile contribution manifest

An optional Go module can provide a `lemmego.mobile.json` manifest for its
native screens, routes, permissions, and Expo configuration. From the app
root, run:

```sh
lemmego mobile sync
```

The command discovers manifests from `go list -deps -json ./cmd/app`, so the
output follows the Go packages selected for this build. It validates module
requirements and module-local entry/config-plugin paths, then atomically writes
the deterministic `.lemmego/mobile.generated.json` file. The generated file is
build output; do not edit or commit it.

## `lemmego plugin` — install or link a Go plugin

Create a plugin module from a Lemmego application with `lemmego plugin new
<slug>`. Install a released module with `lemmego plugin add
<module>@<version>`, or locally override it with `lemmego plugin link
<directory>`. `lemmego plugin unlink <id>` returns to the pinned Go module when
one was already installed; otherwise it removes that local-only plugin. Run
`lemmego plugin sync` after changing plugin metadata or local links. Providers
are compiled into the application binary and run after the application's
existing providers. The plugin manifest contract is defined by the public
`lemmego.org/plugin` package and shared with marketplace validation.

By default, `plugin add` resolves the module through Go's configured module
proxy and VCS settings. This supports private modules when your Go environment
is configured with `GOPRIVATE` and your normal VCS credentials. Go's usual
checksum verification remains in effect.

To require Marketplace approval and verify the published artifact hashes, opt
in explicitly:

```sh
lemmego plugin add github.com/example/inventory-sync@v1.2.0 --source marketplace
```

Use `--marketplace` with that source to select a local or self-hosted Marketplace
endpoint. Marketplace publishing and review remain separate from direct module
installation.

Declare runtime capabilities with repeatable `--capability`, `--requires`,
`--requires-any`, `--optional-requires`, and `--after` flags on `plugin new`.
`--requires` is an all-of list. Each repeatable `--requires-any` value is a
comma-separated alternative group, and every group must have at least one
available capability. This lets a plugin support several persistence or queue
adapters without requiring every adapter in the same application. Generated
provider wiring warns and skips a plugin whose requirements are unavailable.
Alternative groups use manifest schema 2 and require Lemmego v0.2.8 or newer.
When these flags are omitted, `plugin new` asks for the provided, required, and
optional host capabilities and provider ordering. Go package dependencies stay
in the plugin module's `go.mod`; Go downloads those when the host adds the plugin.

Create a deterministic, source-only archive for review with:

```sh
lemmego plugin package plugins/inventory-sync
```

The plugin's Git working tree must be clean. Only tracked files are included;
the command rejects common secret-file names and writes the archive under
`.lemmego/plugin-artifacts/` by default. Submit a release to the marketplace
with:

```sh
lemmego plugin publish plugins/inventory-sync \
  --version v1.2.3 \
  --client-id "$LEMMEGO_PLUGIN_PUBLISH_CLIENT_ID"
```

Publishing uses OAuth's device flow. Sign in at the displayed marketplace URL
and enter the code; then enter a current authenticator or recovery code for
the release submission. The access token stays in memory for this command.
The marketplace must register a public device-flow client that is allowed the
`plugins:publish` scope. The command requires the requested version tag to point
at the current plugin source commit, packages only committed source, and submits
it for automated validation and staff review. Push that tag to the module's Go
host so normal application builds can resolve the same version and verify its
checksum.

## `lemmego gen` — generate code

Aliased to `g`. Every subcommand takes a name in `snake_case`, or `-i` to be
asked instead.

```sh
lemmego g handlers post      # internal/handlers/post_handlers.go
lemmego g model post         # internal/models/post.go
lemmego g input post         # internal/inputs/post_input.go
lemmego g migration create_posts_table
                             # internal/migrations/<version>_create_posts_table.go
lemmego g form post          # resources/js/Pages/Forms/Post.tsx
lemmego g form post -f templ # templates/post.templ
```

`-f` / `--flavor` is `react` or `templ`, and `react` is the default.

Interactively, `g -i model` asks for each field's name, type and attributes
(required, unique, primary) and understands relations; `id`, `created_at`,
`updated_at` and `deleted_at` are provided and refused as answers. `g -i
form` asks for the submit route and the fields.

### Where generated code goes

Not from constants in the CLI. Your project's paths are `app.Config.Paths`,
read from `MODEL_PATH`, `HANDLER_PATH` and the rest, and changed in code with
`app.WithAppConfig` — Go source only the project's own binary can evaluate.
So the CLI asks, by running `go run ./cmd/app config:paths` and reading one
line of JSON, which is what makes a `MODEL_PATH` in `.env` or a hook in `main`
actually move where a generated model lands.

That costs a compile, so the answer is cached for the rest of the run and
bounded at 90 seconds. Outside a project, or when the project does not build,
the conventional paths are used **and the CLI says so on stderr** — silence
would be worse, because a project that configured `./domain/models` and sees
a file in `./internal/models` has no way to tell whether the setting was
ignored or the question failed.

`MIGRATIONS_DIR` still overrides the migration path, because it is what the
`migrate` command itself reads and the two have to agree.

## `lemmego inertia-ssr` — the standalone renderer

For production, or for exercising server-side rendering without a Vite dev
server.

```sh
lemmego inertia-ssr start                    # runs bootstrap/ssr/ssr.js, writes .ssr.pid
lemmego inertia-ssr stop                     # SIGTERM, then SIGKILL if it is still there
lemmego inertia-ssr check [--host] [--port]  # asks it to render
```

**`check` renders rather than dials.** A Node process listening with a broken
module graph passes a liveness check and fails every render — and because
Inertia falls back to client-rendered HTML, the site answers 200 throughout.
So `check` POSTs to `/render` and reads the answer. The server's own `/health`
endpoint reports only that the process is up, which is the same thing a port
dial reports.

The component it asks for is one the bundle cannot have, so the renderer is
*expected* to refuse it — and the refusal is the signal: the
process is up, the module graph loaded, and the bundle's router ran far enough
to decide the component does not exist. **A 500 is therefore a pass.** Three
answers are not: an empty body (the bundle never loaded), a 404 (there is no
render endpoint at that address) and a connection error.

That makes it a shallow check. It cannot tell a renderer that fails only on
unknown components from one that fails on all of them, which is the condition
that matters most — proving a renderer produces documents needs a props-free
page to ask for, which is the application's to supply. `lemmego/inertia`'s
`WithSSRProbeComponent` is where that lives.

`start` takes no `--port` or `--host`; the generated SSR entry reads
`INERTIA_SSR_PORT` at startup. It prints a PID and no address. `check` is what
answers which address is actually serving, and defaults to
`127.0.0.1:$INERTIA_SSR_PORT` (13714 unless configured).

## The scaffold

`lemmego new` generates from `cli/_scaffold`, which is the only starter.
There is no example application in the monorepo; to see what a generated
project looks like, generate one.

```
_scaffold/
  VERSION      the scaffold's version, bumped by each release commit
  base/        every file every project gets
  overlays/    one per choice: six auth variants, six frontends, mvc, rest_api
  stubs/       templates rendered against the project's configuration
```

`stubs/versions.json` pins the shared `lemmego.org` module once, alongside
third-party Go and JavaScript dependencies. Every imported Lemmego package
resolves through that one module version.

**The CLI generates from the scaffold embedded in its own binary**, so a
template always matches the code that renders it, and a scaffold change
reaches users with the next tagged CLI. `_scaffold/VERSION` moves with a
release — in the `chore: release` commit, beside the `lemmego.org` pin in
`stubs/versions.json` — not with each scaffold change, and
`TestTheScaffoldVersionMovesWithARelease` holds the two together. To try an
edit, build the CLI from the working tree (`go run ./cli/cmd new …`
or the compile gate below).

## Environment

| Variable | Read by | Effect |
|---|---|---|
| `MIGRATIONS_DIR` | `g migration` | Overrides where migrations are written |
| `APP_NAME` | help output | The root command's short description |
| `LEMMEGO_SCAFFOLD_BUILD` | tests | Set to run the compile gate |
| `LEMMEGO_SCAFFOLD_REPLACE` | tests | A monorepo checkout to `replace` the pins with |

The binary autoloads `.env` from the working directory, which is how
`MIGRATIONS_DIR` and `APP_NAME` reach it from inside a project.

## As a Go package

**API reference: [pkg.go.dev/lemmego.org/cli](https://pkg.go.dev/lemmego.org/cli)**

The binary is `./cmd`, which is a dozen lines over the `cli` package. The
package itself is importable, and the parts of it worth knowing about:

```go
cli.AddCmd(cmd *cobra.Command)   // register a command on the root
cli.Execute() error              // parse and run
cli.ScaffoldProject(cfg ProjectConfig, destDir string) error
```

`AddCmd` is the extension point. A service provider can register its own
commands on the root before `Execute` runs, which is how a module ships a
command the CLI knows nothing about.

`ScaffoldProject` is `lemmego new` without the prompts, the module rename or
the dependency install — it takes a fully populated `ProjectConfig` and
writes the tree. `normalize` fills whatever is unset, so a partial literal is
a valid configuration.

## Developing the CLI

```sh
go test ./...
```

The offline tests parse the generated tree: imports, unused identifiers, the
pins in `versions.json`, the preset matrix. They cannot catch everything —
`parser.ParseFile` accepts a duplicate import, because that is a type error
rather than a parse error, and that is exactly the bug that once shipped in
the templ+Inertia presets.

The gate that does catch it compiles the generated project, and is opt-in
because it is slow:

```sh
LEMMEGO_SCAFFOLD_BUILD=1 LEMMEGO_SCAFFOLD_REPLACE=$HOME/code/lemmego \
  go test -run TestGeneratedAuthProjectsCompile -timeout 30m ./...
```

`LEMMEGO_SCAFFOLD_REPLACE` points the generated `go.mod` at a unified framework
checkout, so the gate tests the working tree rather than the published tag.

End to end, which is the only check that answers whether `lemmego new`
works:

```sh
go build -o /tmp/lemmego ./cli/cmd   # the CLI with this checkout's scaffold
/tmp/lemmego new throwaway \
  --non-interactive --module example.com/throwaway --frontend inertia_react
cd throwaway
go vet ./... && pnpm install && pnpm build && npx tsc --noEmit
lemmego run migrate up
lemmego dev
```

Then request the home page and assert the markup is server-rendered rather
than an empty `#app` — a failed render answers 200 with a client-rendered
container, so the HTTP status proves nothing.

## Contributing

Pull requests are welcome. For major changes, please open an issue first to
discuss what you would like to change. Please update the tests. Leave
`_scaffold/VERSION` alone: the release commit bumps it.

## License

[MIT](https://choosealicense.com/licenses/mit/)
