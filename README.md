<h1 align="center"><img src="lemmego-wordmark.svg" width="280" alt="Lemmego" /></h1>

[![Coveralls](https://coveralls.io/repos/github/lemmego/lemmego/badge.svg?branch=main)](https://coveralls.io/github/lemmego/lemmego?branch=main)
[![Codecov](https://codecov.io/gh/lemmego/lemmego/branch/main/graph/badge.svg)](https://codecov.io/gh/lemmego/lemmego)

Lemmego is a full-stack Go framework for building web applications and APIs.
It includes routing, validation, database tools, authentication, sessions,
queues, storage, and frontend integrations. These capabilities share one Go
module, `lemmego.org`; your app only compiles the packages it imports.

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

### 2. Scaffold an application

```sh
lemmego new hello-world
```

Choose **Quick start** for a conventional MVC app with SQLite, or **Customise**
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

Use the CLI generators to add common files, then edit them for your app:

```sh
lemmego gen model post
lemmego gen handlers post
lemmego gen input post
lemmego gen migration create_posts_table
```

Generated Go code goes under `internal/`; frontend files go under
`resources/` or `templates/`. After adding your schema to the generated
migration, apply it with `lemmego run migrate up`. The `gen` command also has a
form generator; see the [CLI guide](cli/README.md) for all generators.

### 6. Test and build

Run the app's tests, then build its frontend assets for deployment:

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
- **Application features:** authentication, OAuth2, authorization, tenancy,
  billing, notifications, mail, media, and file storage.
- **Operations:** structured logging, health checks, observability, and MCP
  tools.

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
