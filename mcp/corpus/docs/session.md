---
title: Session
type: docs
prev: docs/security/api-keys
next: docs/authz/
weight: 110
sidebar:
  open: true
---

Sessions keep per-visitor state between requests — who is signed in, a flash
message, a half-filled form. The `session` package provides them over four
storage backends and supplies the store that
[CSRF protection](/docs/security/csrf) keeps its token in.

Session data is loaded when a request starts and committed when the response
completes. There is nothing to save by hand.

## Register the provider

```go
// bootstrap/providers.go
func LoadProviders() []app.Provider {
    return []app.Provider{
        &ormconnector.Provider{},   // registers db.Connection
        &session.Provider{},
    }
}
```

The `database` driver borrows the application's connection. The session
provider declares that it needs it, so it starts after the connector wherever
you list it; the other three drivers need nothing.

## Configure it

The provider reads its configuration, `session.Config`, from the environment
once, before anything starts:

| Env variable | Default | What it sets |
|---|---|---|
| `SESSION_DRIVER` | `file` | `memory`, `file`, `redis` or `database` |
| `SESSION_LIFETIME` | `120` | how long a session lives: bare minutes (`120`) or a duration (`2h`) |
| `SESSION_EXPIRE_ON_CLOSE` | `false` | a browser-session cookie, gone when the browser closes |
| `SESSION_FILES` | `./storage/session` | the `file` driver's directory |
| `SESSION_COOKIE` | `lemmego` | the cookie's name, followed by `_session` |
| `SESSION_DOMAIN` | empty (host-only) | the cookie's domain |
| `SESSION_PATH` | `/` | the cookie's path |
| `SESSION_HTTP_ONLY` | `true` | hide the cookie from JavaScript |
| `SESSION_SECURE_COOKIE` | `true` in production | send the cookie over HTTPS only |
| `SESSION_SAME_SITE` | `lax` | `lax`, `strict` or `none` |

A value that cannot be read — `SESSION_LIFETIME=2 hrs`, `SESSION_DRIVER=disk`
— stops the boot with every other problem. An empty value is the same as an
unset one.

To decide something in code instead, give the provider a `Configure` hook. It
runs after the environment is read, so it has the last word:

```go
&session.Provider{Configure: func(cfg *session.Config, c *app.ConfigContext) {
    cfg.Cookie.SameSite = http.SameSiteStrictMode
}}
```

The resolved `*session.Config` is what auth, CSRF protection and tenancy read
the cookie's settings from. Read it yourself with
`app.Lookup[*session.Config](a)`, or `app.GetFrom[*session.Config](ctx)` from
a context.

## Read and write session data

From a request:

```go
// Read
val := c.Session("cart_id")                    // any
id, ok := c.SessionAs[int64]("cart_id")        // typed

// Write
c.PutSession("cart_id", id)

// Read and remove
val := c.PopSession("cart_id")
cartID, ok := c.PopSessionAs[int64]("cart_id")
```

`SessionAs` and `PopSessionAs` report false for a missing key, a value of
another type and an application without a session, instead of panicking on a
type assertion. `PopSessionAs` removes the value whatever its type.

For a message that should show once on the next page, use a
[flash message](#flash-messages) instead.

Outside a request, or for operations on the session itself, reach the manager:

```go
sess := a.Services().MustGet[*session.Session]()

err := sess.RenewToken(ctx)
err := sess.Destroy(ctx)
userID := sess.GetString(ctx, "user_id")
sess.Put(ctx, "last_activity", time.Now())
```

It embeds `scs.SessionManager`, so its whole API is available.

## Flash messages

A **flash message** is a value you set now for the next page to show once —
"Post saved" after a form redirects, "Your link has expired" on the sign-in
page. Set it with `c.Flash` and redirect:

```go
func PostStore(c app.Context) error {
    // ... save the post
    c.Flash("success", "Post saved")
    return c.RedirectRoute("posts.index")
}
```

The request the redirect lands on reads it, as many times as it likes:

```go
notice, ok := c.Flashed[string]("success")
```

Don't worry about clearing it. As the next request arrives, the flash is moved
off the session and onto that request, so it lasts exactly one request whether
or not anything reads it.
The requests a browser makes on the way don't count: an image, a stylesheet,
a favicon (labelled by `Sec-Fetch-Dest`) or a prefetch (`Purpose: prefetch`)
leaves the flash for the page.

Where it shows up:

| Where | How you read it |
|---|---|
| A handler | `c.Flashed[T](key)` — `(T, bool)`, false for a missing key or another type |
| An Inertia page | `page.flash` — sent with every page, see [Inertia](/docs/frontend/inertia#flash-messages) |
| A Go template rendered with `res` | `.flash` — `{{ .flash.success }}` |
| Code holding only a `context.Context` | `app.Flashes(ctx)`, a copy of the whole map |

Three variations:

```go
// Show it on the page this request renders, not the next one
c.FlashNow("error", "Fix the fields below")

// This request received a flash and redirects again before anything shows it:
// carry it over one more hop
c.Reflash()

// Set a flash from code that has a context but no *Ctx — a service, a middleware
err := app.FlashTo(ctx, "success", "Imported 40 rows")
```

A flash value is stored in the session, so it is a string, a number, a bool,
a `map[string]any`, or a type you register with `gob.Register`. Flash
messages need the session provider; without it `c.Flash` logs an error and
`app.FlashTo` returns one. Values wait in the session under the key
`session.FlashKey` (`"_flash"`).

## Choosing a driver

| Driver | Survives a restart | Shared across instances | Needs |
|---|---|---|---|
| `memory` | no | no | nothing |
| `file` | yes | no | a writable, persistent directory |
| `redis` | yes | yes | a Redis server |
| `database` | yes | yes | your SQL database and a table |

`memory` signs everybody out whenever the process restarts, which on a
container platform means every deploy. Use it for local development and
tests.

On a platform with no persistent volume and no Redis, `database` is the only
durable option that costs nothing extra to run.

Pick a driver with `SESSION_DRIVER`, or `cfg.Driver` in a `Configure` hook.

### memory

```env
SESSION_DRIVER=memory
```

### file

```env
SESSION_DRIVER=file
```

Sessions are written to `SESSION_FILES` (`storage/session/` by default), with
expired files cleaned up periodically. The directory must outlive the process — on a container
platform that means a mounted volume.

### redis

```env
SESSION_DRIVER=redis
REDIS_HOST=127.0.0.1
REDIS_PORT=6379
```

The session uses the application's shared Redis connection: `REDIS_URL`, or
`REDIS_HOST`, `REDIS_PORT`, `REDIS_PASSWORD` and `REDIS_DB`. The cache and the
queue fall back to the same one.

### database

```env
SESSION_DRIVER=database
```

Sessions live in a `sessions` table in your own database, over the connection
your SQL connector registered. The same setting works on **PostgreSQL, MySQL,
MariaDB, SQLite and libSQL**, with nothing to import.

Two things are required.

**1. Register a database connector.** The session provider borrows its
connection and starts after it wherever either is listed. With no connector it
refuses to boot and names the fix, rather than falling back to another store
and signing everybody out.

**2. Create the table.** Each database stores `expiry` in its own type, so
the definition differs:

{{< tabs >}}
{{< tab name="PostgreSQL" >}}
```sql
CREATE TABLE sessions (
    token  TEXT        NOT NULL PRIMARY KEY,
    data   BYTEA       NOT NULL,
    expiry TIMESTAMPTZ NOT NULL
);
CREATE INDEX sessions_expiry_idx ON sessions (expiry);
```
{{< /tab >}}
{{< tab name="MySQL and MariaDB" >}}
```sql
CREATE TABLE sessions (
    token  CHAR(43) COLLATE utf8mb4_bin NOT NULL PRIMARY KEY,
    data   BLOB         NOT NULL,
    expiry TIMESTAMP(6) NOT NULL
);
CREATE INDEX sessions_expiry_idx ON sessions (expiry);
```
{{< /tab >}}
{{< tab name="SQLite and libSQL" >}}
```sql
CREATE TABLE sessions (
    token  TEXT NOT NULL PRIMARY KEY,
    data   BLOB NOT NULL,
    expiry REAL NOT NULL
);
CREATE INDEX sessions_expiry_idx ON sessions (expiry);
```
{{< /tab >}}
{{< /tabs >}}

`lemmego new --session database` writes this migration, choosing the
statements for the database being migrated with `migration.SQLFor`, so the
same file serves SQLite in development and PostgreSQL or MySQL in production.
Write it as raw SQL rather than through the
[schema builder](/docs/migrations/schema-builder): the builder's conventions —
an `id`, timestamp columns — would produce a table the store cannot query.

Expired rows are deleted every five minutes. Keep the index: without it,
every sweep scans the table. Whether a session has expired is judged by the
application's clock, so a test that travels past `SESSION_LIFETIME` finds it
gone.

The store is `lemmego.org/session/sqlstore`, and the provider builds it for
you. To keep sessions in another table or sweep at another interval, build it
yourself over a pool you open and give it to the provider's `Store` field (see
below):

```go
store, err := sqlstore.NewPool(pool, db.Postgres,
    sqlstore.Table("app_sessions"),
    sqlstore.CleanupInterval(time.Minute),
)
```

`sqlstore.New(conn, opts...)` does the same over a `db.Connection`.

### A store of your own

`session.Provider.Store` takes any `scs.Store` and uses it instead of the one
`SESSION_DRIVER` names — a store over a cache you already run, say. The
lifetime and cookie settings still apply:

```go
&session.Provider{Store: myStore}
```

## Sessions and CSRF

The CSRF middleware stores its token in the session under `_token`. The token
is generated on the session's first request and reused for the session's
lifetime; [CSRF Protection](/docs/security/csrf) explains why it is not
rotated per request.

This ties the two together in ways worth knowing:

- **Destroying or regenerating a session invalidates its CSRF token.** The
  next request is issued a fresh one.
- **Signing in does not break the current page.** `auth.Attempt` rotates the
  session id but carries the data across, so the token survives and the
  request immediately after a sign-in is not rejected as expired.
- **Signing out does.** `auth.Logout` destroys the session, so the next page
  load issues a new token.

## Session fixation

`auth.Attempt` and `auth.LoginAs` rotate the session id before writing the
user into the session,
and `auth.Logout` destroys the session rather than only clearing the user.
Both are handled for you.

If you manage sessions yourself, rotate at your own sign-in boundary:

```go
sess := a.Services().MustGet[*session.Session]()

if err := sess.RenewToken(ctx); err != nil {   // before storing the identity
    return err
}
sess.Put(ctx, "user_id", user.ID)

// ...and on the way out
err := sess.Destroy(ctx)
```

Without the rotation, an attacker who can plant a session cookie in someone's
browser before they sign in still holds a valid id afterwards, authenticated
as them.

{{< callout type="warning" >}}
An application with `auth.Config.DisableSession` set (`AUTH_DISABLE_SESSION=true`) authenticates with JWT
and has no session to fixate — but it also has nothing to revoke.
`auth.Logout` clears the cookie, and a copy of the token taken beforehand
stays valid until it expires. Server-side logout and the fixation defence are
the same mechanism, and they are absent together.
{{< /callout >}}

## When a session cannot be read

A stored session sometimes cannot be decoded — the file is corrupt, or the
record holds a `gob`-encoded type the running binary no longer registers,
which is the ordinary case after a deploy that removed one.

The framework treats such a session as **absent**: it logs a warning, drops
the cookie and serves the request anonymously, so the visitor is signed out
and can sign back in. No error page is shown.

## Next steps

- [CSRF Protection](/docs/security/csrf) — the token that lives in the session.
- [Authentication](/docs/security/authentication) — what writes a user into it.
- [Deployment](/docs/deployment/#sessions-on-a-container-platform) — choosing a
  driver for your platform.
