<h1 align="center"><img src="lemmego-logo.svg" width="280" alt="Lemmego" /></h1>

[![Coveralls](https://coveralls.io/repos/github/lemmego/lemmego/badge.svg?branch=main)](https://coveralls.io/github/lemmego/lemmego?branch=main)
[![Codecov](https://codecov.io/gh/lemmego/lemmego/branch/main/graph/badge.svg)](https://codecov.io/gh/lemmego/lemmego)

Lemmego is a full-stack Go framework for building web applications and APIs.
It includes routing, validation, database tools, authentication, sessions,
queues, storage, and frontend integrations.

## Quick start

### 1. Install the Lemmego CLI

On macOS or Linux:

```sh
curl -fsSL https://get.lemmego.org | sh
```

On Windows PowerShell:

```powershell
irm https://get.lemmego.org/ps1 | iex
```

The installer offers to set up Go and Air, which are needed to run the
development server. Node.js is only needed for JavaScript frontends. Open a new
terminal after installation, then check that the CLI is available:

```sh
lemmego --version
```

To move to a newer release later, or to a specific one:

```sh
lemmego upgrade                    # the latest release
lemmego upgrade --version v0.3.7   # a specific release, older ones included
```

It verifies the download against its published checksum and runs it once
before replacing the binary. A binary installed into a directory you cannot
write, such as `/usr/local/bin`, needs `sudo lemmego upgrade`. `lemmego upgrade`
arrived after v0.3.7; to get it from an older CLI, re-run the installer once.

### 2. Scaffold an application

```sh
lemmego new hello-world
```

Choose **Quick start** for a conventional MVC app with SQLite, or **Customize**
to select a REST API, database, ORM, cache, queue, session store, storage disk,
and frontend. Enter a Go module path such as `github.com/you/hello-world` when
prompted. The command creates the `hello-world` directory and prepares its Go
and frontend dependencies.

### 3. Set up the database

```sh
cd hello-world
lemmego run migrate up
```

The Quick start preset uses SQLite, so you do not need to install or start a
database server. If you chose another database, configure its connection in
`.env` before running migrations.

### 4. Start the development server

```sh
lemmego dev
```

Open [http://localhost:1490](http://localhost:1490). The dev command runs the Go
server with hot reload and starts the frontend and template watchers when the
project uses them. Press `Ctrl+C` to stop it.

### 5. Generate application code

Use `lemmego gen` to scaffold common application files. The available
generators, flags, and example invocations are:

| Command | Flags | Description | Example |
| --- | --- | --- | --- |
| `lemmego gen handler <name>` (aliases: `handlers`, `h`) | `--dir <path>`, `-i` / `--interactive` | Generate the seven resourceful handler actions. `--dir` is relative to the configured handler path. | `lemmego gen handler post --dir admin` |
| `lemmego gen invoke <name>` | `--dir <path>` | Generate one invokable handler. | `lemmego gen invoke export_report --dir reports` |
| `lemmego gen model <name>` | `--dir <path>`, `-i` / `--interactive` | Generate a model struct and, in interactive mode, configure its fields and relations. | `lemmego gen model invoice --dir billing` |
| `lemmego gen input <name>` | `--dir <path>`, `-i` / `--interactive` | Generate a typed request input and its validation rules. | `lemmego gen input create_invoice --dir billing` |
| `lemmego gen migration <table_name>` | `-i` / `--interactive` | Generate a timestamped migration for a table. Generated migrations stay in the configured migration directory so package initialization registers them. | `lemmego gen migration create_invoices_table` |
| `lemmego gen form <name>` | `--flavor <react-or-templ>`, `-f <react-or-templ>`, `-i` / `--interactive` | Generate a frontend form for React or Templ. | `lemmego gen form invoice --flavor react` |
| `lemmego gen ai-agent <name>` | `--dir <path>` | Generate a code-defined AI agent. | `lemmego gen ai-agent incident_triage --dir support` |
| `lemmego gen command <name>` | `--dir <path>` | Generate a Cobra application command. Register it in `bootstrap.LoadCommands()`. | `lemmego gen command sync_records --dir admin` |
| `lemmego gen service <name>` | `--dir <path>` | Generate a service type and constructor for application business logic. | `lemmego gen service publish_invoice --dir billing` |
| `lemmego gen dto <name>` | `--dir <path>`, `--field name:type` (repeatable), `--model <Model>` | Generate a JSON-tagged response struct in `internal/dto` (`DTO_PATH`), with constructors from a model. | `lemmego gen dto article --dir articles --model Article --field id:uint64 --field title:string` |
| `lemmego gen repo <Model>` | `--dir <path>`, `--flat` | Scaffold a repository over `orm.Model` into a package of its own (`internal/repos/invoice/`), once; `--flat` writes into `internal/repos/` itself. An existing file is never overwritten. | `lemmego gen repo Invoice` |
| `lemmego gen factory <Model>` | `--dir <path>` | Scaffold a test factory beside the models, once, giving each field a fake value by its name and type; an existing file is never overwritten. | `lemmego gen factory Invoice` |

The `-i` / `--interactive` flag prompts for names and fields on generators
that support interactive configuration. Every `--dir` path is relative to that
generator's configured Go directory; nested path segments become Go packages,
and the generated file uses the final segment as its package name. For
example, `--dir admin/accounts` under `internal/inputs/` writes to
`internal/inputs/admin/accounts/` with `package accounts`.

Generated Go code goes under the configured `internal/` paths; frontend form
files go under `resources/` or `templates/`. After editing a generated
migration, apply it with `lemmego run migrate up`. See the
[CLI guide](cli/README.md) for the rest of the CLI commands.

### 6. Test and build

Run the app's tests — each boots the whole application with
`testapp.New(t)` on a scratch database, makes its data with the factories in
`internal/factories`, signs a user in with `a.ActingAs(user)`, freezes the
clock with `a.FreezeTime()` and fakes the queue, mail and notifications with
`queuetest.Fake(a)`, `mailtest.Fake(a)` and `notifytest.Fake(a)` — then
build its frontend assets for deployment:

```sh
go test ./...
lemmego build
```

During development, `lemmego dev` keeps the server and frontend watchers
running. Use `lemmego run <command>` to run application commands such as
`migrate`, `appkey`, and scheduled tasks. The [CLI guide](cli/README.md)
explains each command and its options.

## What you can build

Lemmego provides packages for:

- **Web and API foundations:** routing, middleware, request validation,
  templates, and Inertia with React or Vue.
- **Data and background work:** ORM, migrations, database adapters, cache,
  search, queues, and scheduled tasks.
- **Application features:** authentication (`auth`), OAuth2, authorization
  (`authz`), tenancy,
  billing, notifications, mail, media, and file storage.
- **Operations:** structured logging, health checks, observability, and MCP
  tools.
- **Testing:** a real boot per test (`apptest`), factories (`factory`) and
  seeded fake data (`fake`).

The [documentation](https://lemmego.github.io) has task-based guides. Start with
the [CLI guide](cli/README.md), or browse the package API on
[pkg.go.dev](https://pkg.go.dev/lemmego.org).

## Use a package in an existing Go app

Add the module, then import the package you need:

```sh
go get lemmego.org/auth
```

```go
import "lemmego.org/auth"
```

All packages share a version tagged from this repository. Sharing the module
does not link unused packages into your application's binary.

## Contributing

Run the checks from the repository root:

```sh
go build ./...
go vet ./...
go test ./...
```

See the [CLI guide](cli/README.md) for the development setup and available
commands.
