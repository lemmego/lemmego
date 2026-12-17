---
title: API Keys
type: docs
prev: docs/security/audit-log
next: docs/session
weight: 109
sidebar:
  open: true
---

An **API key** is a long random string that lets a program call your API on
someone's behalf. Your user creates one on a settings page, copies it into
their script, their Zapier account or their own backend, and from then on
every request that program makes carries it:

```http
GET /api/v1/projects HTTP/1.1
Authorization: Bearer acme_k3j9q2m4x7c8v1b5_4n6p...
```

Your application looks the key up, decides whether it is still valid and what
it may do, and answers. Unlike a session, nobody signs in: the key is the
credential, so it has to be stored safely, limited to what it is for, and easy
to switch off.

`lemmego.org/apikey` does that part. It makes keys, stores only a hash of each
one, checks the key on every request, refuses a key that lacks an ability such
as `write`, revokes keys, and remembers when each was last used. You decide
who may create keys and what each ability means.

## Install

```shell
go get lemmego.org/apikey
```

There is no provider to register. You create a table, open a store over your
database connection, and add the middleware to your API's routes.

## What a key looks like

A key reads `<prefix>_<lookup>_<secret>`:

| Part | Example | What it is for |
|---|---|---|
| prefix | `acme` | Your product's name, so a key found in a log or a public repository says where it came from. Secret scanners can be taught to look for it |
| lookup | `k3j9q2m4x7c8v1b5` | 16 random characters that find the key's row. Not a secret: show it to the user so they can tell their keys apart |
| secret | 39 random characters | The part only the key's holder knows |

Your database never holds the key itself, only its SHA-256 hash. When a
request arrives, the lookup finds the row and the whole key is hashed and
compared with the stored hash in constant time. A fast hash is the right one
here: a key is long and random, so it can't be guessed the way a password
can, and a slow password hash would slow down every API call.

The stored part is an `apikey.Key`:

| Field | What it is |
|---|---|
| `ID` | Assigned by the store |
| `Scope` | Whose key it is — usually the tenant's or the user's id. Keys are listed and revoked per scope |
| `Name` | What the user called it: "Zapier", "Nightly export" |
| `Lookup` | The key's public middle part |
| `Abilities` | What it may do, such as `read` and `write` |
| `CreatedBy` | Who created it, for your own records |
| `CreatedAt`, `LastUsedAt`, `RevokedAt` | When it was made, last used, and revoked; the last two are `nil` until they happen |
| `Hash` | The SHA-256 of the key. Never encoded to JSON |

You can return a `Key` from a handler as it is: its JSON has every field but
the hash.

## Create the table

Keys live in a table called `api_keys`. Create it in a
[migration](/docs/migrations/writing-migrations) from the statements
`sqlstore.SchemaStatements` gives you for your database:

```go
package migrations

import (
    "database/sql"
    "errors"

    "lemmego.org/apikey/sqlstore"
    "lemmego.org/db"
    "lemmego.org/migration"
)

func init() {
    migration.GetMigrator().AddMigration(&migration.Migration{
        Version: "20261216140000",
        Up:      mig_20261216140000_create_api_keys_up,
        Down:    mig_20261216140000_create_api_keys_down,
    })
}

func mig_20261216140000_create_api_keys_up(tx *sql.Tx) error {
    statements := sqlstore.SchemaStatements(db.Postgres, sqlstore.DefaultTable)
    if statements == nil {
        return errors.New("api_keys: unsupported dialect or table name")
    }
    for _, statement := range statements {
        if _, err := tx.Exec(statement); err != nil {
            return err
        }
    }
    return nil
}

func mig_20261216140000_create_api_keys_down(tx *sql.Tx) error {
    _, err := tx.Exec("DROP TABLE " + sqlstore.DefaultTable)
    return err
}
```

Pass `db.MySQL`, `db.Postgres` or `db.SQLite` to match your database. The
statements create the table, a unique index on the lookup, and an index on
the scope. Any other dialect, or a table name that isn't a plain identifier of
at most 48 characters, gets `nil`.

If you want the table under another name, pass that name here and
`sqlstore.WithTable("your_name")` when you open the store.

## Open the store

A **store** is where keys are written and looked up. `sqlstore.New` opens one
over the database connection your application already has:

```go
package apikeys

import (
    "errors"

    "lemmego.org/apikey"
    "lemmego.org/apikey/sqlstore"
    "lemmego.org/app"
    "lemmego.org/db"
)

// Store is the API keys over the application's connection.
func Store(a app.App) (apikey.Store, error) {
    conn, ok := db.Resolve(a)
    if !ok {
        return nil, errors.New("api keys: no database connection")
    }
    return sqlstore.New(conn)
}
```

The middleware takes a function of this shape rather than a store, so each
application booted in your tests finds its own database. If you have a
`*sql.DB` but no registered connection, use
`sqlstore.NewWithPool(pool, db.Postgres)`.

## Let a user create a key

Call `apikey.New` with your prefix, the key's scope, the name the user gave it
and its abilities. It returns the plaintext key and the `Key` to store. Store
the `Key`, and send the plaintext back to the user **once**:

```go
package handlers

import (
    "net/http"

    "lemmego.org/apikey"
    "lemmego.org/app"
    "lemmego.org/auth"

    "example.com/myapp/internal/services/apikeys"
)

type CreateAPIKeyInput struct {
    Name  string `json:"name" form:"name"`
    Write bool   `json:"write" form:"write"`
}

func (i *CreateAPIKeyInput) Validate(c app.Context) error {
    v := c.Validator()
    v.Field("name", i.Name).Required().Max(255)
    return v.Validate()
}

func APIKeyStore(c app.Context) error {
    input, err := c.Inputs().Validate[CreateAPIKeyInput]()
    if err != nil {
        return c.UnprocessableEntity(err)
    }
    userID, ok := auth.UserID(c)
    if !ok {
        return c.Unauthorized()
    }

    abilities := []string{"read"}
    if input.Write {
        abilities = append(abilities, "write")
    }
    plaintext, key, err := apikey.New("acme", userID, input.Name, abilities)
    if err != nil {
        return err
    }
    key.CreatedBy = userID

    store, err := apikeys.Store(c.App())
    if err != nil {
        return err
    }
    if err := store.Create(c.RequestContext(), &key); err != nil {
        return err
    }
    return c.SetStatus(http.StatusCreated).JSON(app.M{
        "key":       key,       // id, name, lookup, abilities, dates
        "plaintext": plaintext, // shown once; it is not stored anywhere
    })
}
```

Here each user's keys are their own, so the scope is the user's id. In a
multi-tenant application, use the tenant's id instead — see
[Scope keys to a tenant](#scope-keys-to-a-tenant).

Show the plaintext with a copy button and a sentence telling the user they
won't see it again. Only the hash is stored, so nobody can show it to them
later. A user who loses a key revokes it and creates another.

The prefix is up to 16 lowercase letters and digits, starting with a letter.
Anything else — an underscore, a capital — makes `New` return an error. Pick
one and keep it: it is how your users and their secret scanners recognise
your keys.

## List a user's keys

`List` returns a scope's keys, newest first, revoked ones included, so your
settings page can show what each key was, when it was last used, and that it
no longer works:

```go
keys, err := store.List(c.RequestContext(), userID)
if err != nil {
    return err
}
return c.JSON(app.M{"keys": keys})
```

Show the `Lookup` beside each name — `acme_k3j9q2m4…` is enough for a user to
match a key in their own configuration to a row on your page.

## Protect your API's routes

`apikey.Middleware` reads the key from the request's
`Authorization: Bearer` header, checks it, and puts it on the request. Put it
on a [route group](/docs/http/routing) so every route of your API has it, and
add `apikey.Require` to the routes that need an ability:

```go
package routes

import (
    "lemmego.org/apikey"
    "lemmego.org/app"

    "example.com/myapp/internal/handlers"
    "example.com/myapp/internal/services/apikeys"
)

var apiKey = apikey.Middleware(apikey.MiddlewareOptions{
    StoreFor: apikeys.Store,
})

func APIRoutes(a app.App) {
    api := a.Router().Group("/api/v1")
    api.UseBefore(apiKey) // before the routes: a group's middleware is copied into each route as it is added

    api.Get("/projects", handlers.ProjectIndex)
    api.Get("/projects/{project}", handlers.ProjectShow)
    api.Post("/projects", apikey.Require("write"), handlers.ProjectStore)
    api.Delete("/projects/{project}", apikey.Require("write"), handlers.ProjectDestroy)
}
```

Your handler runs only for a valid key. Every refusal is JSON with a
`message`, and a `401` also carries `WWW-Authenticate: Bearer realm="api"`:

| The request | Status | `message` |
|---|---|---|
| has no `Authorization` header, or not a `Bearer` one | 401 | Send your API key as Authorization: Bearer &lt;key&gt;. |
| sends something that isn't a key, or a key that doesn't exist | 401 | This API key is not valid. |
| sends a revoked key | 401 | This API key was revoked. |
| sends another scope's key, when you set `Scope` | 401 | This API key is not valid here. |
| reaches `Require("write")` with a key that may not write | 403 | This API key may not write. |

The `Bearer` scheme is matched in any case, so `bearer` works too.

Abilities are plain strings that you choose. `Require` checks that the key
holds exactly that string, so `write` doesn't imply `read`: give a key that
may write both.

Your API's clients never have a CSRF token. If your API isn't under a path
already excluded from [CSRF protection](/docs/security/csrf#api-routes),
exclude it.

### Answer JSON to every client

The key middleware always answers JSON. The framework's own error responses —
`c.NotFound()` in your handler, a rate limiter's `429` — follow the request's
`Accept` header instead, and `curl` and many HTTP libraries send `*/*`, which
gets plain text. If your API should answer JSON whatever the client sends, say
so at the front of the group:

```go
func answerJSON(c app.Context) error {
    c.Request().Header.Set("Accept", "application/json")
    return c.Next()
}

// In the route file:
api.UseBefore(answerJSON, apiKey)
```

### Scope keys to a tenant

In a [multi-tenant](/docs/tenancy) application each tenant has its own host,
and a key made in one tenant must not work on another's. Use the tenant's id
as the key's scope, and give the middleware a `Scope` function that returns
the tenant this request is for:

```go
import (
    "lemmego.org/apikey"
    "lemmego.org/app"
    "lemmego.org/tenancy/provider"
)

var apiKey = apikey.Middleware(apikey.MiddlewareOptions{
    StoreFor: apikeys.Store,
    Scope: func(c app.Context) (string, bool) {
        tenant, ok := provider.Selected(c.RequestContext())
        return tenant.ID, ok
    },
})
```

A key whose scope isn't the request's tenant is refused with `401`, and so is
every key when `Scope` returns `false`.

`provider.Selected` is the tenant the host names, not one anybody has been
authorised for. That's what you want here: the request has no signed-in
user, and it is the key, checked against that tenant, that authorises it.
When you create the key, use `provider.Current` — the tenant the signed-in
user may act in — for its scope.

## Read the key in a handler

`apikey.FromContext` gives you the key the request was authenticated with:

```go
func ProjectIndex(c app.Context) error {
    key, ok := apikey.FromContext(c)
    if !ok {
        return c.Unauthorized()
    }
    // key.Scope is whose data this request may read.
    projects, err := listProjects(c.RequestContext(), key.Scope) // yours
    if err != nil {
        return err
    }
    return c.JSON(app.M{"data": projects})
}
```

Read the scope from the key rather than from anything the request sends, so
a key can only ever reach its own owner's records. `key.Can("write")` tells
you whether it holds an ability, for a handler that does more with a key that
may write.

### Act as the person who created the key

Your handlers, services and [authorization policies](/docs/authz) probably
already work with the signed-in user. Rather than write a second version of
each for API keys, you can make an API request act as the user who created
the key. Hand their id to `auth` with `auth.SetSubject`, and let
`auth.Check` load them with your application's
[loader](/docs/security/authentication#the-loader):

```go
import (
    "errors"
    "net/http"

    "lemmego.org/apikey"
    "lemmego.org/app"
    "lemmego.org/auth"
)

func actAsCreator(c app.Context) error {
    key, ok := apikey.FromContext(c)
    if !ok || key.CreatedBy == "" {
        return c.SetStatus(http.StatusUnauthorized).JSON(app.M{"message": "This API key is not valid."})
    }
    auth.SetSubject(c, key.CreatedBy)
    if err := auth.Check(c); err != nil {
        var storeDown *auth.UserStoreUnavailableError
        if errors.As(err, &storeDown) {
            return err // the database, not the key: answered 503
        }
        return c.SetStatus(http.StatusUnauthorized).JSON(app.M{
            "message": "The person who created this API key no longer has access. Create a new key.",
        })
    }
    return c.Next()
}

// In the route file:
api.UseBefore(answerJSON, apiKey, actAsCreator)
```

`auth.UserAs` then works in your handlers exactly as it does for a signed-in
request, and the key can do only what its creator may. If the creator's
account is deleted, your loader returns `auth.ErrUserNotFound` and the request
is refused, so their keys stop working with them. If they should also stop
working when the creator loses a role, check the role here too.

Call `auth.Check` rather than adding `auth.Protected`: when your application
has a login page, `Protected` redirects a client that didn't ask for JSON to
it, and an API client wants a `401`. See
[Writing your own guard](/docs/security/current-user#writing-your-own-guard)
for the seam `SetSubject` uses.

## Revoke a key

`Revoke` switches a key off, from the next request on. Pass the scope as well
as the id, so a user can only revoke keys of their own:

```go
import (
    "errors"
    "strconv"
    "time"

    "lemmego.org/apikey"
    "lemmego.org/app"
    "lemmego.org/auth"

    "example.com/myapp/internal/services/apikeys"
)

func APIKeyDestroy(c app.Context) error {
    userID, ok := auth.UserID(c)
    if !ok {
        return c.Unauthorized()
    }
    id, err := strconv.ParseInt(c.Param("key"), 10, 64)
    if err != nil {
        return c.NotFound()
    }
    store, err := apikeys.Store(c.App())
    if err != nil {
        return err
    }
    err = store.Revoke(c.RequestContext(), userID, id, time.Now())
    if errors.Is(err, apikey.ErrNotFound) {
        return c.NotFound() // no such key, or another user's
    }
    if err != nil {
        return err
    }
    return c.NoContent()
}
```

A revoked key stays in the table, and in `List`, with its `RevokedAt` set, so
your page can show it as revoked. Revoking it again doesn't change when it
was revoked. There is no way to un-revoke a key: create a new one.

## Rate limit each key

One misbehaving script can send thousands of requests a minute. Give each key
its own allowance with [rate limiting](/docs/ratelimit), keyed by the key's
lookup, and put it after the API key middleware so the key is known:

```go
import (
    "time"

    "lemmego.org/apikey"
    "lemmego.org/app"
    "lemmego.org/ratelimit"
)

var perKey = ratelimit.Middleware(&ratelimit.Opts{
    Limit:  600,
    Window: time.Minute,
    Key: func(c app.Context) string {
        if key, ok := apikey.FromContext(c); ok {
            return "api:" + key.Lookup
        }
        return "api:" + ratelimit.ClientIP(c)
    },
    Message: "Too many requests for this API key",
})

// In the route file:
api.UseBefore(answerJSON, apiKey, perKey)
```

A key over its limit gets `429` with a `Retry-After` header, and its body is
JSON because of [`answerJSON`](#answer-json-to-every-client). Counting by
lookup rather than by IP address means two integrations behind one office
network don't share an allowance, and one key spread across many servers
doesn't get one each.

## Record the key in the audit log

If you keep an [audit log](/docs/security/audit-log), record a change made
with a key as the key's, so the log reads "Nightly export deleted *Roadmap*"
rather than naming a person who was asleep. Check for a key first in the
middleware's `Actor`, and add your API's path to `Paths`:

```go
var AuditTrail = audit.Middleware(audit.MiddlewareOptions{
    StoreFor: auditlog.Store,
    Paths:    []string{"/admin/", "/api/v1/"},
    Actor: func(c app.Context) audit.Actor {
        if key, ok := apikey.FromContext(c); ok {
            return audit.Actor{Kind: "api_key", ID: key.Lookup, Name: key.Name}
        }
        if user, ok := auth.UserAs[*models.User](c); ok && user != nil {
            return audit.Actor{Kind: "user", ID: user.ID, Name: user.Name}
        }
        return audit.Actor{Kind: "system"}
    },
})
```

The audit middleware records after the handler has run, so the key the route's
middleware found is there to read. Record the lookup rather than the numeric
id: it is what your users see on their settings page.

## Check a key yourself

The middleware covers HTTP requests. For a key that arrives some other way —
the first message on a WebSocket, an argument to a command — call
`apikey.Verify` with the store and the plaintext:

```go
key, err := apikey.Verify(ctx, store, plaintext)
switch {
case errors.Is(err, apikey.ErrMalformed): // not a key this package made
case errors.Is(err, apikey.ErrNotFound):  // no key matches it exactly
case errors.Is(err, apikey.ErrRevoked):   // it was revoked
case err != nil:                          // the store couldn't answer
}
```

`Verify` doesn't record the key's use. Call `store.Touch(ctx, key.ID, time.Now())`
if you want `LastUsedAt` to count it.

## Test with an in-memory store

`apikey.NewMemoryStore()` keeps keys in memory and behaves like the SQL store.
Create a key in it, hand it to the middleware, and send requests with
[`apptest`](/docs/testing):

```go
import (
    "context"
    "testing"

    "lemmego.org/apikey"
    "lemmego.org/app"
    "lemmego.org/apptest"
)

func TestReadOnlyKeyCannotWrite(t *testing.T) {
    store := apikey.NewMemoryStore()
    plaintext, key, err := apikey.New("acme", "user-1", "test", []string{"read"})
    if err != nil {
        t.Fatal(err)
    }
    if err := store.Create(context.Background(), &key); err != nil {
        t.Fatal(err)
    }

    apiKey := apikey.Middleware(apikey.MiddlewareOptions{
        StoreFor: func(app.App) (apikey.Store, error) { return store, nil },
    })
    a := apptest.New(t, apptest.WithRoutes(func(a app.App) {
        a.Router().Post("/api/v1/projects", apiKey, apikey.Require("write"), func(c app.Context) error {
            return c.JSON(app.M{"ok": true})
        })
    }))

    a.Post("/api/v1/projects").Header("Authorization", "Bearer "+plaintext).Send().AssertStatus(403)
}
```

## Behaviour and limits

- **A lost key can't be recovered.** Only its hash is stored. The user
  revokes it and creates a new one.
- **Keys don't expire.** A key works until it is revoked. If you want keys to
  expire, compare `CreatedAt` in a middleware of your own after
  `apikey.Middleware`, or revoke old keys from a scheduled job.
- **Revoking takes effect on the next request.** Every request reads the key
  from the store; nothing is cached.
- **The last use is written at most once a minute per key**, so a busy key
  doesn't cost a database write per call. If that write fails, the request
  still succeeds and a warning, `apikey: record use`, is logged.
- **A store that can't answer fails the request.** If the database is down,
  the middleware returns the error and your application answers `500`; it
  doesn't let the request through.
- **Keys are read only from `Authorization: Bearer`.** Not from a query
  string, where they would end up in access logs, and not from another
  header.
- **Abilities don't nest.** `Require` checks for one exact string.
- **Column sizes**: 64 characters for the scope and `CreatedBy`, 255 for the
  name. Validate the name in your input, as above.

## Next steps

- [API documentation](/docs/http/api-docs) — publishing a reference for the
  API these keys call, with bearer authentication documented.
- [Rate limiting](/docs/ratelimit) — how the per-key limit counts, and what
  happens when the cache is down.
- [Audit log](/docs/security/audit-log) — the history of what each key
  changed.
