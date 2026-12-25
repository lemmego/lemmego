---
title: Project Structure
type: docs
prev: docs/quick-start/
next: docs/configuration
weight: 14
sidebar:
  open: true
---

`lemmego new` gives you a lot of directories, and the names only make sense
once somebody tells you the rule behind them. Here it is: **each directory
holds one kind of decision**, and the ones that change most often are kept
away from the ones that change least.

So your business rules do not live in the same file as your HTTP handling, and
neither lives in the file that wires the application together at startup. When
you come back in six months to change how a price is calculated, you want one
place to look.

Three names worth knowing before the tree below:

- **`bootstrap/`** — runs once at startup, before any request. It is the list
  of what your application is made of.
- **`internal/`** — your actual application. Go treats the name specially:
  nothing outside your module can import anything under it, so this code is
  yours alone and you can rearrange it freely.
- **`resources/`** — things that are *not* Go: templates, TypeScript, CSS.
  They get compiled or bundled into `public/`, which is what visitors
  download.

## Directory anatomy

```
my-project/
├── bootstrap/                  # Application bootstrap layer
│   ├── app.go                  # The app.Bundle that cmd/app runs and tests boot
│   ├── providers.go            # Service provider registration
│   ├── routes.go               # Route callback aggregation
│   ├── middleware.go            # App-level middleware
│   ├── http_middleware.go       # HTTP-level middleware
│   └── commands.go             # CLI command registration
│
├── cmd/app/main.go             # Entry point: loads templates, runs bootstrap.App()
│
├── internal/                    # Unexported application code
│   ├── commands/                # CLI command implementations
│   │   └── appkey.go            # Generate APP_KEY
│   │
│   ├── configs/                 # Your application's own settings
│   │   └── configs.go           # Settings, New(env) and From(ctx)
│   │
│   ├── dto/                     # Response structs, a package per resource
│   │
│   ├── events/                  # Event structs: UserRegistered, …
│   │
│   ├── handlers/                # HTTP controllers
│   │   └── task_handler.go      # Example CRUD handler
│   │
│   ├── inputs/                  # Input validation structs
│   │   └── task_input.go        # Example with Validate(app.Context)
│   │
│   ├── jobs/                    # Queued jobs (with a queue)
│   │   ├── hello.go             # Example job
│   │   └── jobs_gen.go          # Registers them; written by lemmego generate
│   │
│   ├── listeners/               # Register(l): the application's event listeners
│   │
│   ├── middleware/              # App-specific middleware
│   │
│   ├── migrations/              # Database migrations
│   │   ├── create_sessions_table.go
│   │   └── create_tasks_table.go
│   │
│   ├── models/                  # Domain models with hooks
│   │   ├── task.go
│   │   └── user.go
│   │
│   ├── plugins/                 # Plugin extension point
│   │
│   ├── repos/                   # Repository layer (GPA)
│   │   ├── repo.go              # Generic SQLRepo[T] helper
│   │   └── task_repo.go         # Typed repository wrapper
│   │
│   ├── schedule/                # Recurring tasks (with a queue)
│   │   └── schedule.go          # Register(s): what runs on a timer
│   │
│   └── routes/                  # Route definitions
│       ├── web.go               # Browser-facing routes
│       └── api.go               # JSON API routes
│
├── resources/                   # Frontend source
│   ├── css/app.css              # Tailwind CSS source
│   ├── js/                      # TypeScript/JavaScript
│   │   ├── app.(tsx|js)         # Inertia entry point
│   │   ├── ssr.(tsx|js)         # SSR entry point
│   │   └── Pages/               # Inertia page components
│   └── views/root.html          # Inertia root layout
│
├── templates/                   # Go & Templ templates
│   ├── 404.page.gohtml          # Error pages: 401, 403, 404, 419, 500
│   ├── *.page.gohtml            # Go template pages
│   ├── *.layout.gohtml          # Go template layouts
│   ├── *_templ.go               # Generated Templ code
│   └── *.templ                  # Templ source files
│
├── public/                      # Compiled static assets
│   └── build/manifest.json      # Vite build manifest
│
├── storage/                     # Runtime data
│   ├── database.sqlite          # Default database
│   ├── images/                  # Uploaded files
│   └── session/                 # File-based sessions
│
├── .air.toml                    # What lemmego dev builds and watches
├── Makefile                     # Development workflow
├── package.json                 # Node.js dependencies
├── vite.config.js               # Vite configuration
└── go.mod                       # Go module
```

## Key Architecture Patterns

### One bundle (Entry Point)

```go
// cmd/app/main.go
func main() {
    if _, err := os.Stat("templates"); err == nil {
        if err := res.LoadTemplates("templates"); err != nil {
            log.Fatalf("loading templates: %v", err)
        }
    }
    app.Run(bootstrap.App())
}
```

`bootstrap.App()` returns an `app.Bundle` — your settings, providers, routes,
middleware, commands and listeners — and every test boots the same value with
`apptest.WithBundle(bootstrap.App())`. Importing `lemmego.org/res` loads the
templates, including the error pages in `templates/` that answer a 401, 403,
404, 419 or 500; see [Error handling](/docs/http/error-handling).

The providers in `bootstrap/providers.go` declare what they need from one
another, so each starts after what it needs wherever it is listed. Set
`LEMMEGO_BOOT_TRACE=1` to print the order they started in.

### Configuration from the environment

Every framework module reads its own environment variables — `DB_*`,
`SESSION_*`, `CACHE_*` — so there is no configuration file per module.
`internal/configs/configs.go` holds only your application's own settings, as a
typed `Settings` struct that `main.go` registers and a test registers the same
way with `apptest.WithSettings`:

```go
// Assuming go.mod declares: module example.com/my-project
import "example.com/my-project/internal/configs"

webApp := app.Configure(app.WithSettings(configs.New))
```

`.env.example`, at the project root, lists every variable the project can set.
See [Configuration](/docs/configuration/).

### Convention-Based Routing

Routes are organized into `web.go` (browser) and `api.go` (JSON) files, aggregated in `bootstrap/routes.go`:

```go
func LoadRoutes() []app.RouteCallback {
    return []app.RouteCallback{
        routes.WebRoutes,
        routes.ApiRoutes,
    }
}
```

## Directory Conventions

| Directory | Purpose | Auto-generated |
|-----------|---------|---------------|
| `bootstrap/` | App initialization wiring | Yes |
| `internal/commands/` | CLI command implementations | Via generators |
| `internal/configs/` | Your application's own settings | Run `lemmego new` |
| `internal/dto/` | Response structs, one package per resource | Via `lemmego g dto` |
| `internal/handlers/` | HTTP request handlers | Via `lemmego g handlers` |
| `internal/inputs/` | Input validation structs | Via `lemmego g input` |
| `internal/models/` | Domain models with hooks | Via `lemmego g model` |
| `internal/migrations/` | Database migration files | Via `lemmego g migration` |
| `internal/repos/` | Data access repositories | Via `lemmego gorm:repo` |
| `internal/routes/` | HTTP route definitions | Via `lemmego new` |
| `internal/schedule/` | Recurring tasks: jobs, commands and closures on a schedule | Via `lemmego new` (with a queue) |

## Next steps

- [Configuration](/docs/configuration) — the environment, and what lives in
  `internal/configs/`.
- [CLI & generators](/docs/cli/) — the commands that write into these
  directories.
- [Application bootstrap](/docs/core-concepts/application-bootstrap) — what
  `bootstrap/` runs at startup.
