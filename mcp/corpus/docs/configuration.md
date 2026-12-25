---
title: Configuration
type: docs
prev: docs/project-structure
next: docs/core-concepts/
weight: 15
sidebar:
  open: true
---

Your application needs to know things that are not code: which database to
connect to, which port to listen on, the password for your mail server. Those
answers differ between your laptop and your production server, and the
password must not be committed to git. **Configuration** is where they live.

An **environment variable** is a named value handed to your program by
whatever starts it — your shell, a container, a process manager. Lemmego reads
every setting from one, and a `.env` file is a convenient way to set a pile of
them while you work locally:

- **`.env`** holds the values for this one machine: `DB_DRIVER=postgres`. You
  never commit it; it is in `.gitignore` already.
- **`.env.example`** lists every variable your project can set, with its
  default. You commit it, and it is where a new teammate looks first.
- **`internal/configs/configs.go`** holds your application's *own* settings —
  the variables no framework module reads — as a typed Go struct.

Every framework module reads its own variables: the database reads `DB_*`,
sessions read `SESSION_*`, the cache reads `CACHE_*`. You do not write
configuration files for them. Set the variable, or change the value in Go with
a [`Configure` hook](#changing-a-modules-configuration-in-code).

## Where values come from

The framework loads `.env` at startup, searching upward from the working
directory. Under `go test` it loads `.env.test` instead, when there is one.
A variable the shell, CI or a container already set wins over the file.

**A value can name another variable as `${NAME}`:**

```bash
APP_NAME=Acme
MAIL_FROM_NAME=${APP_NAME}
```

The reference is expanded at startup over the whole environment, so it works
however the value arrived, including a container given the file as Docker's
`env_file`. Only the `${NAME}` form is expanded; a bare `$` is left alone, so
a password containing one is safe. A reference to a variable that isn't set
stays as written.

### An empty value is the same as an unset one

Values are trimmed, and a variable set to nothing reads as absent. A stray
`SESSION_DOMAIN=` line in `.env` leaves the session cookie's domain at its
default, exactly as if the line were not there.

So you cannot turn a non-empty default *off* by setting a variable to empty.
When you need an empty value where the default is not, say so in code with a
`Configure` hook.

Anything else is read literally. `null` and `none` are strings, not "unset":
`CACHE_PREFIX=null` gives you the prefix `null`.

## When configuration is read

Configuration is read once, when the application starts, **before any
provider opens a connection** — the *configure phase*. Every variable that is
missing or cannot be read is collected, and the application stops with the
whole list rather than the first one:

```text
lemmego: the application cannot start — 4 settings need fixing:

  DB_PORT="54x2"            not a whole number                                   [db]
  SESSION_LIFETIME="2 hrs"  not a duration; use a unit, for example "120m"       [session]
  REDIS_PORT="abc"          not a whole number                                   [cache, queue, session]
  STRIPE_SECRET_KEY         required and not set                                 [settings]

Loaded /srv/app/.env. Fix these in the environment or that file, then start again.
```

The label on the right is who read the variable. A secret's value — a
password, a key, a token, a URL carrying a password — is never printed.

A value that cannot be read **stops the boot**; it is never replaced by the
default with a warning. `LOG_LEVEL=verbose`, `MEDIA_MAX_BYTES=lots` and
`OBSERVE_SAMPLE=half` are all problems, not quiet fallbacks.

### Checking a configuration without starting it

```shell
go run ./cmd/app config:check
```

`config:check` resolves every configuration — the framework's, your settings
and each provider's — starts nothing, and exits 1 with the same report when
anything needs fixing. Providers whose declared needs
[form a cycle](/docs/core-concepts/provider-plugin-system#when-needs-form-a-cycle)
are in the report too. On MySQL and MariaDB it asks the server which of the
two it is and reports a `DB_DRIVER` that does not match; a server it cannot
reach is a warning, not a failure. Run it against each environment before you
deploy:

```shell
APP_ENV=production go run ./cmd/app config:check
```

## Your application's settings

Put a variable your application reads for itself — an API key for a service
you call, a feature switch, a list of admin emails — in `configs.Settings`:

```go
// internal/configs/configs.go
package configs

import (
    "context"

    "lemmego.org/app"
    "lemmego.org/config"
)

type Settings struct {
    StripeSecret string `secret:"true"`
    AppDomain    string
    TaskerAdmins []string
    TrialDays    int
}

// New reads the settings once, at startup.
func New(env *config.Env) Settings {
    return Settings{
        StripeSecret: env.Require("STRIPE_SECRET_KEY"),
        AppDomain:    env.String("APP_DOMAIN", "localhost"),
        TaskerAdmins: env.List("TASKER_ADMINS", nil),
        TrialDays:    env.Int("TRIAL_DAYS", 14),
    }
}

// From returns the settings of the application ctx belongs to.
func From(ctx context.Context) *Settings {
    return app.GetFrom[*Settings](ctx)
}
```

`cmd/app/main.go` registers it:

```go
webApp := app.Configure(app.WithSettings(configs.New))
```

Add the variable to `.env.example` too, with its default, so the next person
knows it exists.

The `secret:"true"` tag keeps a field's value out of the [MCP](/docs/mcp)
`config` tool, which also withholds any field named like a password, secret,
key or token.

### Reading the environment

`New` receives a `*config.Env`. Every reader takes the variable's name and a
fallback, and returns the fallback when the variable is unset or empty:

| Reader | Reads |
|---|---|
| `String(key, fallback)` | text |
| `Int`, `Int64`, `Float` | a number; `"54x2"` is a problem |
| `Bool(key, fallback)` | `true`/`false`, `1`/`0`, `yes`/`no`, `on`/`off`, in any case |
| `Duration(key, fallback)` | a Go duration with a unit: `90s`, `120m`, `2h` |
| `List(key, fallback)` | a comma-separated list, trimmed, empty items dropped |
| `OneOf(key, fallback, allowed...)` | one of a fixed set of values |
| `Require(key)` | text that must be set; unset is a problem |
| `Lookup(key)`, `Has(key)` | the raw value, and whether it is set |
| `Value(key, fallback, parse)` | anything, with a parser of your own |

`config` also ships parsers for `Value`: `config.Seconds` and `config.Hours`
read a bare number in that unit, `config.DurationOrMinutes` reads `90` as
ninety minutes, and `config.ParseSameSite` and `config.ParseQuery` read a
cookie's SameSite and a `key=value&…` list.

A reader never panics. A value it cannot read becomes a problem, and the
fallback is used so the rest of `New` still runs. For a rule that spans two
variables, record a problem yourself:

```go
if s.TrialDays > 0 && s.StripeSecret == "" {
    env.Problem("STRIPE_SECRET_KEY", "required when TRIAL_DAYS is set")
}
```

A `Validate() error` method on `*Settings` runs after `New`, and what it
returns is reported with everything else.

## Reading configuration at runtime

Configuration is read-only once the application has started. Read it from the
application you are running in:

| Where you are | The framework's (`app.Config`) | Your settings | A module's |
|---|---|---|---|
| a handler | `c.Config().URL` | `configs.From(c)` | `app.Lookup[*session.Config](c.App())` |
| a provider's `Provide` | `a.Config()` | `app.Lookup[*configs.Settings](a)` | `app.Lookup[*db.Config](a)` |
| a job, command, model hook or repository | `app.ConfigFrom(ctx)` | `configs.From(ctx)` | `app.GetFrom[*cache.Config](ctx)` |

```go
// In a handler
if c.Config().InProduction() {
    // ...
}
domain := configs.From(c).AppDomain

// In a job
func (j *SendTrialReminder) Handle(ctx context.Context) error {
    days := configs.From(ctx).TrialDays
    // ...
}
```

The application puts itself on every context it hands out — each request's
(`c`), each queued job's, each command's (`cmd.Context()`),
each dispatched event's, and the one [`apptest`](/docs/testing/) returns from
`a.Ctx()`. Pass that context down rather than a fresh `context.Background()`:
`configs.From`, `app.GetFrom` and `app.ConfigFrom` panic on a context that
carries no application, naming the type they were asked for. Use
`app.LookupFrom[T](ctx)` when a missing value is something you handle.

## The framework's settings

`app.Config` is the framework's own configuration, read mostly from `APP_*`:

| Field | Variable | Default |
|---|---|---|
| `Name` | `APP_NAME` | `Lemmego` |
| `URL` | `APP_URL` | `http://localhost:<APP_PORT>` |
| `Host` | `APP_HOST` | every interface |
| `Port` | `APP_PORT` | `1490`; `0` picks a free port |
| `Env` | `APP_ENV` | `development` |
| `Debug` | `APP_DEBUG` | `false` |
| `Key` | `APP_KEY` | — set it with `make appkey` |
| `Paths` | `CONFIG_PATH` … `AI_AGENT_PATH` | where the generators write code: `./internal/models` and so on |
| `Upload.MaxSize` | `UPLOAD_MAX_SIZE` | `10MB` — the largest file `c.Store` accepts when a call sets no limit; bytes, or `512KB`, `10MB`, `1.5GB` |
| `Upload.AllowedTypes` | `UPLOAD_ALLOWED_TYPES` | `image/jpeg,image/png,image/gif,image/webp,application/pdf` — exact types or families such as `image/*` |
| `Root` | — | the working directory |

`a.InProduction()` and `c.Config().InProduction()` read `Env`, so an
application booted with `APP_ENV=production` in a test is in production
whatever the process environment says.

`Root` is the directory your project's files — `public/`, `resources/`,
`storage/` — are found under. Open one of your own through it rather than
relative to the working directory, so it is found from a test too:

```go
data, err := os.ReadFile(app.ConfigFrom(ctx).Path("resources/json/countries.json"))
```

## Module settings

Each module documents its variables on its own page, and `.env.example`
lists every one your project uses. The ones nearly every project meets:

| Module | Variables | Page |
|---|---|---|
| Database | `DB_CONNECTION`, `DB_DRIVER`, `DB_URL`, `DB_HOST`, `DB_PORT`, `DB_DATABASE`, `DB_USERNAME`, `DB_PASSWORD`, `DB_SSLMODE`, `DB_PARAMS`, `DB_MAX_OPEN_CONNS`, `DB_MAX_IDLE_CONNS`, `DB_CONN_MAX_LIFETIME`, `DB_CONN_MAX_IDLE_TIME`, `DB_STATEMENT_CACHE`, `DB_STATEMENT_CACHE_SIZE` | [Database](/docs/database/) |
| Sessions | `SESSION_DRIVER` (`database` keeps sessions on your SQL connection, with nothing to import), `SESSION_LIFETIME`, `SESSION_COOKIE`, `SESSION_DOMAIN`, `SESSION_SECURE_COOKIE`, `SESSION_SAME_SITE` | [Sessions](/docs/session) |
| Files | `FILESYSTEM_DISK`, `STORAGE_PATH`, `AWS_*` (`AWS_URL` the bucket's public base) | [File storage](/docs/filesystem/) |
| Cache | `CACHE_DRIVER`, `CACHE_PREFIX`, `CACHE_TTL`, `CACHE_REDIS_*` | [Caching](/docs/cache/) |
| Queue | `TASKER_DRIVER`, `TASKER_DSN`, `TASKER_WORKERS`, `TASKER_*` | [Queue](/docs/queue) |
| Logging | `LOG_CHANNEL`, `LOG_LEVEL`, `LOG_FILE`, `LOG_*` | [Logging](/docs/logging) |
| Mail | `MAIL_MAILER`, `MAIL_HOST`, `MAIL_FROM_ADDRESS`, `MAIL_*` | [Mail](/docs/mail/) |
| Authentication | `JWT_SECRET`, `JWT_EXPIRATION`, `AUTH_LOGIN_ROUTE`, `AUTH_HOME_ROUTE`, `AUTH_DISABLE_SESSION`, `AUTH_REMEMBER_LIFETIME` | [Authentication](/docs/security/authentication) |
| Inertia | `INERTIA_SSR`, `INERTIA_SSR_URL`, `INERTIA_SSR_PORT`, `INERTIA_DEVTOOLS_ENABLED` | [Inertia](/docs/frontend/inertia) |
| Password hashing | `BCRYPT_ROUNDS` | [Authentication](/docs/security/authentication#hashing-passwords) |

### The database

With no `DB_*` set at all you get SQLite at `./storage/database.sqlite`.
`DB_CONNECTION` names the connection and `DB_DRIVER` its driver; set either
and the other follows (`pgsql` is `postgres`), and set both when the name
implies no driver. The pool settings are applied to the connection the
connector opens. On MySQL, MariaDB, SQLite and libSQL the ORM keeps prepared
statements on that pool, at most `DB_STATEMENT_CACHE_SIZE` (64);
`DB_STATEMENT_CACHE=false` turns that off behind a connection pooler that
cannot keep them. On Postgres the driver, pgx, keeps them itself, so those two
variables do not apply there, and setting either on a Postgres connection fails
`config:check` and the boot rather than being ignored — see
[Prepared statements](/docs/orm/#prepared-statements).

Postgres is opened through [pgx](https://github.com/jackc/pgx)'s `database/sql`
adapter. Its DSN is libpq's, in either form — `postgres://user:pass@host/db?…`
or `host=… dbname=… sslmode=…` — and the `PG*` environment variables and
`~/.pgpass` fill what it leaves out. Unknown keywords such as
`application_name` or `search_path` are sent to the server as settings.

{{< callout type="warning" >}}
**Your application registers its own database driver.** `DB_DRIVER` names a
driver; it does not supply one. The driver registers itself from an `init`, so
`bootstrap/providers.go` carries a blank import for the one you configured:

```go
_ "github.com/jackc/pgx/v5/stdlib" // postgres
_ "github.com/go-sql-driver/mysql"  // mysql
_ "github.com/glebarez/go-sqlite"   // sqlite
_ "github.com/tursodatabase/libsql-client-go/libsql" // libsql
```

`lemmego new` writes exactly the one your project selected. If you change
`DB_DRIVER` later, change that import too, or the connection fails with
`database/sql`'s own message:

```text
sql: unknown driver "postgres" (forgotten import?)
```
{{< /callout >}}

### The shared Redis connection

`REDIS_URL`, or `REDIS_HOST`, `REDIS_PORT`, `REDIS_PASSWORD` and `REDIS_DB`,
is one Redis connection that the cache, the queue and sessions all fall back
to, so a single server is configured once. A module can still point somewhere
else with its own variable — `CACHE_REDIS_ADDR` or `TASKER_REDIS_ADDR` — which
wins over the shared one.

## Changing a module's configuration in code

Some values belong in code rather than in the environment: a decision your
application makes, not a fact about the machine. Every module's provider takes
a `Configure` hook, which receives the module's configuration after it has
been read from the environment:

```go
&session.Provider{
    Configure: func(cfg *session.Config, c *app.ConfigContext) {
        cfg.Cookie.SameSite = http.SameSiteStrictMode
    },
},
&fs.Provider{
    Configure: func(cfg *fs.Config, c *app.ConfigContext) {
        cfg.Disks["s3"] = s3.DiskFromEnv(c.Env(), "AWS")
    },
},
```

The hook gets a fully built configuration, so you change the field you care
about and leave the rest. `c.Env()` reads the environment, `c.App()` is the
framework's `app.Config`, and `app.ConfigOf[T](c)` returns a configuration a
provider earlier in the list has already resolved.

### Precedence

From lowest to highest:

1. the module's defaults;
2. the environment, including a test's `apptest.WithEnv`;
3. the provider's `Configure` hook;
4. overrides — `app.WithOverride` and a test's `apptest.Override`;
5. the module's validation, which reports what is still wrong.

So a `Configure` hook beats the environment. If you want a variable to keep
the last word, read it in the hook yourself.

### The framework's settings in code

`app.WithAppConfig` is the `Configure` hook for `app.Config`, and
`app.WithOverride` changes any resolved configuration after every hook — an
application-wide decision about a module:

```go
webApp := app.Configure(
    app.WithSettings(configs.New),
    app.WithAppConfig(func(cfg *app.Config, c *app.ConfigContext) {
        cfg.Paths.ModelPath = "./domain/models"
    }),
    app.WithOverride(func(cfg *cache.Config) { cfg.Prefix = "acme:" }),
)
```

An override that nothing resolves is a problem at startup: it almost always
means a misspelled type, or a module that is not registered.

## Providers that need the environment

A provider list is built before the configure phase runs, so a provider that
needs a variable *to be constructed* — a payment gateway built with its API
key — cannot read it there. Wrap it in `app.Lazy`, which builds it in the
configure phase:

```go
app.Lazy(func(c *app.ConfigContext) app.Provider {
    return &pay.Provider{
        Gateway: stripe.New(stripe.Config{SecretKey: c.Env().Require("STRIPE_SECRET_KEY")}),
    }
}),
```

`app.When` keeps a provider only when a condition holds:

```go
app.When(func(c *app.ConfigContext) bool { return !c.App().InProduction() }, &lemmegomcp.Provider{}),
```

A missing `STRIPE_SECRET_KEY` read through `c.Env()` is reported with every
other problem, before anything starts. Returning `nil` from `app.Lazy` drops
the provider.

## Configuration for module authors

If you write a provider of your own with settings of its own, give it the
shape every framework module has: a `Config` struct, a `ConfigFromEnv`, and a
`LoadConfig` method that resolves it in the configure phase.

```go
type Config struct {
    Endpoint string
    Timeout  time.Duration
}

func ConfigFromEnv(env *config.Env) Config {
    return Config{
        Endpoint: env.String("WEATHER_ENDPOINT", "https://api.weather.example"),
        Timeout:  env.Duration("WEATHER_TIMEOUT", 5*time.Second),
    }
}

type Provider struct {
    Configure func(cfg *Config, c *app.ConfigContext)
}

func (p *Provider) LoadConfig(c *app.ConfigContext) {
    app.ResolveConfig(c, "weather", ConfigFromEnv, p.Configure)
}

func (p *Provider) Provide(a *app.ProviderContext) error {
    cfg, err := app.RequireConfig[Config](a, "weather")
    if err != nil {
        return err
    }
    return a.Register(NewClient(cfg.Endpoint, cfg.Timeout))
}
```

`app.ResolveConfig` applies the precedence above, runs a `Validate() error`
method on `*Config` if there is one, and registers the result as `*Config`
for `app.Lookup` and `app.GetFrom`. The scope, `"weather"`, labels the
problems its variables cause. Read the configuration back from the container
in `Provide`, not from a field on the provider: one provider value can be
listed in two applications.

`app.RequireConfig` returns an error wrapping `app.ErrConfigNotResolved`
when `LoadConfig` never ran, so a provider the configure phase never saw
fails the boot instead of running on configuration nobody chose.

### Wrapping a provider

If you wrap a module's provider in one of your own — to fill its fields from
your settings in `Provide`, say — implement `Unwrap`, and the configure phase
resolves the module's configuration through it:

```go
type tenantProvider struct{ inner *tenancyprovider.Provider }

func (p *tenantProvider) Unwrap() app.Provider { return p.inner }

func (p *tenantProvider) Provide(a *app.ProviderContext) error {
    p.inner.Config.Hostnames.AppDomain = app.Get[*configs.Settings](a).AppDomain
    return p.inner.Provide(a)
}
```

Forwarding `LoadConfig` to the wrapped provider works too. A wrapper that does
neither hides the module from the configure phase, and the module's `Provide`
fails with `ErrConfigNotResolved`.

`Unwrap` also passes on what the module's provider needs and provides, so the
wrapper starts after the providers the module needs, wherever it is listed. A
wrapper that only forwards `LoadConfig` declares nothing; give it `Needs` of
its own if the module has any.

## Next steps

- [Application bootstrap](/docs/core-concepts/application-bootstrap) — where
  the configure phase sits in startup.
- [Testing](/docs/testing/) — `apptest.WithEnv`, `WithSettings` and
  `Override` for a test's own configuration.
- [Deployment](/docs/deployment/) — what to change for production.
