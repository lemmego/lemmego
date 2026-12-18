## When to use this skill

When dispatching background work or adding a scheduled job. `queue` is the
Lemmego provider; `tasker` is the engine underneath it. **Use `queue` in an
application** — reach for `tasker` directly only if you are writing something
that is not a Lemmego app.

## Provider order is load-bearing

`queue` borrows the application's database connection rather than opening its
own, so `&queue.Provider{}` must be listed in `LoadProviders` **after the
database connector**. Listed before it, the queue has nothing to resolve.

This is the most common way a correct queue setup does nothing, and it is
silent — the same class of mistake as a database-backed session driver listed
before the connector.

## Register the SQL driver yourself

The module does not import a `database/sql` driver, so the application does:

    import _ "github.com/lib/pq"              // postgres
    import _ "github.com/glebarez/go-sqlite"  // sqlite
    import _ "github.com/go-sql-driver/mysql" // mysql

`lemmego new` writes the one the project chose. Adding a database to an
existing project means adding this yourself. It fails at boot with
`database/sql`'s own message naming the forgotten import, on every environment,
so it is not a mistake you can ship.

It used to import all three, so every project linked the two it had never
configured — the pure-Go sqlite driver alone is twenty-nine packages of
translated libc.

## Running it

    lemmego run tasker:work --queue=default --workers=3
    lemmego run tasker:schedule      # the cron scheduler — exactly one process

**`tasker:schedule` must run as exactly one process.** Two schedulers mean
every cron job fires twice.

**The web process runs no jobs.** Nothing dispatched is executed until a
`tasker:work` process is running, and neither `lemmego dev` nor the server
starts one. A dispatch with no worker is not an error; the job waits.

**`tasker:run <id>` runs one scheduled job now**, in that process, and
`tasker:run` with no id lists them. It calls the job's `Handle` directly: no
worker is needed, the job's own error is what you see, and nothing is recorded
as a scheduled firing. It runs the job for real, so a pruning job deletes real
rows; it is the operator's handle, not a dry run.

## A job has to be registered to run

A worker rebuilds each job from its kind (`%T`, such as `*jobs.SendWelcome`)
through a factory, and a kind with no factory **fails permanently on its first
attempt** with `no job registered for kind`. Register every job you dispatch,
on every process — a worker boots the same provider list as the web server:

    queue.RegisterJob(fmt.Sprintf("%T", (*SendWelcome)(nil)),
        func() tasker.Job { return &SendWelcome{app: a} })

Jobs in `queue.Provider.Schedule` are registered for you. A scheduled job must
be a non-nil pointer to a struct, and its kind is registered with a copy of the
scheduled value, so unexported dependencies it was built with survive. A kind
you register yourself keeps your factory.

## Two projects on one Redis share one queue

The Redis driver's keys start with `TASKER_REDIS_PREFIX`, `tasker:` by default.
Two applications on the same Redis database and prefix take each other's jobs,
and each fails the other's as an unregistered kind. Give every project its own
prefix, and its own `CACHE_PREFIX` for the same reason.

A dashboard is mounted automatically at `/tasker/` with a JSON API beneath it;
`TASKER_ROUTE_PREFIX` moves it. In a project with authentication the scaffold
gates it on an admin list read from `TASKER_ADMINS`, which is **empty by
default** — that closes the dashboard rather than opening it, so an empty list
is not a misconfiguration to fix by removing the gate.

## Configuration

`&queue.Provider{}` reads `queue.Config` from `TASKER_*` once, before anything
starts, and with no `TASKER_DSN` uses the application's own database (the
resolved `*db.Config`). A value that cannot be read stops the boot. Decide
something in code with `Configure: func(cfg *queue.Config, c
*app.ConfigContext)`, which runs after the environment; there is no
`Provider.Config` field. Precedence: defaults < `TASKER_*` < `Configure` <
`apptest.Override`. `queue.Dispatch(ctx, job)` queues onto the application
`ctx` belongs to — pass the request's or job's context, not
`context.Background()`.

## Check first

`search-docs` section `queue`, `module-api` on `queue`. The README documents the
configuration priority order, which is where surprises live.
