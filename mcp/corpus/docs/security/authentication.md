---
title: Authentication (auth)
type: docs
prev: docs/security/
next: docs/security/current-user
weight: 101
sidebar:
  open: true
---

**Authentication (`auth`)** — who is making this request. Looking for who may
do what? See [Authorization (`authz`)](/docs/authz/).

HTTP forgets you between requests. Each one arrives on its own, with no memory
of the last, so "being signed in" is something you have to arrange: the
visitor proves who they are once, and every later request carries a token
proving they already did.

That is **authentication** — working out *who* is asking. It is a different
question from what they are allowed to do, which is
[authorization](/docs/authz/) and lives elsewhere.

The `auth` package handles the first question. It accepts two kinds of proof —
a **session cookie**, which the browser sends automatically, and a **JWT**, a
signed token an API client sends in a header — and both end up handing your
handler the same user. Neither credential carries the user itself; both carry
an **id**, and `auth` reads the row back through a `Users` you give it. A
third, optional proof — a **remember-me cookie** — signs a returning browser
back in after it restarts.

[The current user](../current-user) covers what that means in your handlers;
this page covers signing people in and out.

## Setup

Tell the auth provider where your users live. With the Lemmego ORM that is one
line:

```go
// bootstrap/providers.go
import (
    "lemmego.org/auth"
    "lemmego.org/auth/ormauth"

    "example.com/myapp/internal/models"
)

func LoadProviders() []app.Provider {
    return []app.Provider{
        &ormconnector.Provider{},
        &session.Provider{},
        &auth.Provider{Users: ormauth.Users[models.User]()},
    }
}
```

Your `User` model implements nothing for this. A project made with
`lemmego new` has this wiring already, unless you passed `--auth=false`.

The rest of `auth.Config` comes from your `.env`, read once before anything
starts:

| Env variable | Default | Field |
|---|---|---|
| `JWT_SECRET` | `APP_KEY` | `JwtSecret` — signs and verifies the JWT |
| `JWT_EXPIRATION` | `24h` | `JwtExpiration` — how long a minted JWT lives |
| `AUTH_LOGIN_ROUTE` | empty | `LoginRoute` — where `Protected` sends a signed-out browser |
| `AUTH_HOME_ROUTE` | `/home` | `HomeRoute` — where `Guest` sends a signed-in visitor |
| `AUTH_DISABLE_SESSION` | `false` | `DisableSession` — authenticate by JWT alone |
| `AUTH_REMEMBER_LIFETIME` | `720h` (30 days) | `RememberLifetime` — how long a remember-me token lasts from the sign-in |
| `APP_URL` | — | `AppURL` — the base of a social provider's redirect URI |

`lemmego new` always writes an `APP_KEY`, so the JWT has a secret even when you
set no `JWT_SECRET`. To decide a value in code, use a `Configure` hook; it runs
after the environment is read:

```go
&auth.Provider{
    Users: ormauth.Users[models.User](),
    Configure: func(cfg *auth.Config, c *app.ConfigContext) {
        cfg.LoginRoute = "/login"
        cfg.HomeRoute = "/dashboard"
    },
}
```

`auth.Provider` has two more fields: `RememberTokens`, for keeping
remember-me tokens somewhere other than your database (see
[Remember me](#remember-me)), and `Opts`, which holds `JwtClaims`,
`SocialProviders`, `SocialStore` and `LinkPolicy`. The JWT and remember-me
cookies take their path, domain, `Secure`, `HttpOnly` and `SameSite` from the
session's configuration, so all the cookies agree.

The provider starts after the session provider and the database connector
wherever you list it.

## Where auth finds your users

`auth` never queries anything itself. It asks a **`Users`** — two lookups you
provide:

```go
type Users interface {
    ByID(ctx context.Context, id string) (auth.Account, error)       // the id a credential carries
    ByLogin(ctx context.Context, login string) (auth.Account, error) // what a person types to sign in
}
```

Each returns an **`auth.Account`**: the user as `auth` needs it.

```go
type Account struct {
    ID           string // the id in the session, the JWT's sub, a remember-me token
    PasswordHash string // the bcrypt hash; empty means no password sign-in
    User         any    // your own user, such as a *models.User
}
```

`ByID` runs once per authenticated request; `ByLogin` once per sign-in.
Whatever you put in `User` is what `auth.UserAs[*models.User](c)` hands your
handlers.

### The Lemmego ORM: `ormauth`

`ormauth.Users[models.User]()` is a `Users` over the Lemmego ORM. It runs on
the connection the request's context carries, so it joins a transaction or a
tenant's connection the same way your own queries do.

- `ByID` finds the row by primary key. The key's type — an integer, a string,
  a UUID — comes from the model's ORM metadata, so the id in a session is
  parsed for you.
- `ByLogin` finds the row by the `email` column, and reads the hash from the
  `password` column.

Name other columns with options:

```go
ormauth.Users[models.User](
    ormauth.Login("username"),
    ormauth.Password("password_hash"),
)
```

The model needs a single-column primary key and a string password column. A
model without them is reported by the first lookup, naming the column.

`ormauth` also tells `auth` a model's id, so `auth.LoginAs(c, user)` and the
test helper `a.ActingAs(user)` take the model itself, and it replaces a
password hash made at an old bcrypt cost as its owner signs in (see
[Hashing passwords](#hashing-passwords)).

### GORM and Bun: a generated adapter

For a GORM or Bun model, generate the adapter once:

```bash
lemmego gen auth-adapter --orm gorm   # or --orm bun
```

It writes `internal/repos/auth_users.go`, reading the model's ID type and
password field from its source. The defaults are `--model User`,
`--login email` (the column people sign in with) and `--password Password`
(the struct field that holds the hash). The file is yours from then on; the
generator never rewrites it.

For a `User` with a `uint64` ID, the GORM adapter reads:

```go
// internal/repos/auth_users.go
package repos

import (
    "context"
    "errors"
    "fmt"
    "strconv"

    "gorm.io/gorm"
    "lemmego.org/app"
    "lemmego.org/auth"

    "example.com/myapp/internal/models"
)

type AuthUsers struct{}

func (AuthUsers) ByID(ctx context.Context, id string) (auth.Account, error) {
    key, err := strconv.ParseUint(id, 10, 64)
    if err != nil {
        return auth.Account{}, fmt.Errorf("%w: %q is not a user id", auth.ErrUserNotFound, id)
    }
    return authAccount(ctx, "id = ?", key)
}

func (AuthUsers) ByLogin(ctx context.Context, login string) (auth.Account, error) {
    return authAccount(ctx, "email = ?", login)
}

func authAccount(ctx context.Context, where string, arg any) (auth.Account, error) {
    a, ok := app.FromContext(ctx)
    if !ok {
        return auth.Account{}, errors.New("AuthUsers needs a context from the application")
    }
    var user models.User
    err := app.Get[*gorm.DB](a).WithContext(ctx).Where(where, arg).First(&user).Error
    if errors.Is(err, gorm.ErrRecordNotFound) {
        return auth.Account{}, fmt.Errorf("%w: %w", auth.ErrUserNotFound, err)
    }
    if err != nil {
        return auth.Account{}, err
    }
    return auth.Account{ID: strconv.FormatUint(uint64(user.ID), 10), PasswordHash: user.Password, User: &user}, nil
}
```

Give it to the provider:

```go
&auth.Provider{Users: repos.AuthUsers{}}
```

### Writing your own

Any other store is two methods returning an `Account`. Whatever the store,
keep this contract — it decides whether a bad moment for your database
becomes an outage:

| Situation | Return | Result |
|---|---|---|
| Found | the `Account` | the request is authenticated |
| Nobody has that id or login | an error satisfying `errors.Is(err, auth.ErrUserNotFound)` | `ByID`: 401 and the credential is destroyed. `ByLogin`: a failed sign-in, like a wrong password |
| An id you cannot even parse | `ErrUserNotFound` | the same |
| The store could not answer | any other error | 503, and the credential survives |

**Return `ErrUserNotFound` for an id you cannot even parse.** It is tempting to
treat a malformed id as an error — it is malformed, after all. But the ids that
arrive malformed are the ones from credentials issued before you changed
something, and there can be a lot of them at once. `ErrUserNotFound` signs
those visitors out, one at a time, as they return. An error signs *nothing*
out and answers 503, which is an upgrade that looks exactly like an outage.

**Return the real error for anything else.** A timeout is not "no such user".
`auth` turns any other error into a **503** and leaves the session alone, so a
database blip is a blip. Reporting it as not-found would log out everyone who
happened to make a request during it.

A nil `User`, and a typed nil such as `(*models.User)(nil)`, are treated as
not-found. Neither authenticates.

Fill `PasswordHash` in `ByID` too. A remember-me token is tied to the hash it
was issued under, so that changing the password revokes it.

Two optional methods add to what your `Users` can do:

| Interface | Method | Gives you |
|---|---|---|
| `auth.Identifier` | `IDOf(user any) (string, bool)` | `auth.LoginAs` and `a.ActingAs` accept your model, not only an `Account` |
| `auth.Rehasher` | `Rehash(ctx, id, hash string) error` | a hash made at an old bcrypt cost is replaced when its owner signs in |

`auth.UsersFrom(c)` returns the configured `Users`, and `auth.IDOf(a, user)`
asks it for a user's id.

## Hashing passwords

Hash a password with `utils.Bcrypt` before you store it — usually in the
model's `BeforeCreate` hook, as the scaffolded `User` does — and never store
or log the password itself. `auth.Attempt` checks a sign-in against the hash.

```go
hashed, err := utils.Bcrypt(input.Password)
```

The cost is `BCRYPT_ROUNDS`: 10 when it is not set, and a value
outside bcrypt's range of 4 to 31 is clamped into it. Each step doubles the
time a hash takes — for you, and for whoever steals the database. A value that
is not a whole number is an error from `Bcrypt`, not a silent fallback.
`utils.Bcrypt(password, 12)` names a cost explicitly and ignores the variable.

```bash
# .env — production can raise it
BCRYPT_ROUNDS=12
```

Changing `BCRYPT_ROUNDS` never locks anybody out: a bcrypt hash carries its own
cost, so existing hashes keep verifying. When your `Users` is a `Rehasher` —
`ormauth`'s is — each user's hash is replaced at the new cost the next time
they sign in. A failure to store the new hash is logged, and the sign-in still
succeeds. Tests hash at 4; see
[Testing](/docs/testing#password-hashing-is-cheap-in-tests).

## Signing in

`auth.Attempt` takes what the person typed and does the rest: it looks the user
up with `ByLogin`, compares the password, gives the session a new id, writes
the user's id into it, mints the JWT and sets its cookie.

For an API:

```go
func Login(c app.Context) error {
    in, err := c.Validate[inputs.LoginInput]()
    if err != nil {
        return err
    }
    if err := auth.Attempt(c, in.Email, in.Password); err != nil {
        return err
    }
    user, _ := auth.UserAs[*models.User](c)
    return c.JSON(app.M{"token": auth.Token(c), "user": user})
}
```

`auth.Token(c)` is the JWT minted for this sign-in, for an API to hand to its
client; it is empty when no JWT secret is configured.

For a browser, send the visitor back to the page they were trying to reach
when they were asked to sign in. `auth.Intended` returns that page, or the
fallback you give it when there is none:

```go
if err := auth.Attempt(c, in.Email, in.Password, auth.Remember(in.Remember)); err != nil {
    return err
}
return c.Redirect(auth.Intended(c, "/dashboard"))
```

See [Sending visitors to the login page](#sending-visitors-to-the-login-page)
for where that page comes from, and [Remember me](#remember-me) for
`auth.Remember`.

### When a sign-in fails

Return the error. Every refusal — an email nobody has, a wrong password, an
account with no password — is the same `*auth.CredentialsError`, and your
application answers it as a validation error on the `email` field:

```json
{"errors": {"email": ["These credentials do not match our records."]}}
```

That is a **422** for JSON. An HTML or Inertia form goes back to the page with
the message under `email`, like any other validation error.

Check for it with `errors.Is(err, auth.ErrInvalidCredentials)`. Change the
field or the message with options:

```go
err := auth.Attempt(c, in.Username, in.Password,
    auth.Field("username"),
    auth.Message("Wrong username or password."),
)
```

The answer is the same whatever failed, so a sign-in form cannot be used to
find out which emails have accounts. The time is the same too: for a login
nobody has, `Attempt` still spends a bcrypt comparison at `BCRYPT_ROUNDS`
before refusing.

A sign-in can also fail for reasons that are not the visitor's:

| Error | Answer | Cause |
|---|---|---|
| `*auth.UserStoreUnavailableError` | 503 | `ByLogin` returned an error other than `ErrUserNotFound` |
| `auth.ErrNoUsers` | 500 | the provider has no `Users` |
| `auth.ErrRememberUnavailable` | 500 | `auth.Remember(true)` with nowhere to keep the token — checked before anyone is signed in |

### More than one kind of account

If two kinds of people sign in on separate forms — staff and customers,
workspace owners and their members — give `Attempt` the `Users` for the form
with `auth.Using`:

```go
err := auth.Attempt(c, in.Email, in.Password, auth.Using(owners))
```

The account's `ID` is what the session carries from then on, so it must be an
id the provider's own `Users` resolves with `ByID`. When the two kinds live in
separate tables with overlapping keys, qualify the ids with
[`auth/subject`](https://pkg.go.dev/lemmego.org/auth/subject) so that owner 42
and member 42 cannot be mistaken for each other.

### Sign-in events

`auth` dispatches a [typed event](/docs/core-concepts/event-system) at each
step, so you can record sign-ins, notify on a new device or lock an account
after repeated failures without touching the handler:

| Event | Dispatched | Fields |
|---|---|---|
| `auth.LoggedIn` | after `Attempt`, `LoginAs` or a remember-me cookie signs somebody in | `ID`, `User`, `Remembered` |
| `auth.LoginFailed` | when `Attempt` refuses a sign-in | `Login` — what was typed |
| `auth.LoggedOut` | after `Logout` | `ID` |

```go
// internal/listeners/listeners.go
func Register(l *event.Listeners) {
    event.Listen(l, func(ctx context.Context, e auth.LoginFailed) error {
        slog.WarnContext(ctx, "failed sign-in", "login", e.Login)
        return nil
    })
}
```

`LoginFailed` does not say why the sign-in failed, for the same reason the
response does not. An error from a `LoggedIn` or `LoginFailed` listener is
returned by `Attempt`; one from a `LoggedOut` listener is logged.

## Remember me

A session cookie lasts until the browser closes. "Remember me" keeps a person
signed in across browser restarts: when they tick the box, the sign-in also
sets a long-lived **remember-me cookie**, and a later request that arrives
with no session signs back in from it.

Pass the checkbox's value to `Attempt`:

```go
type LoginInput struct {
    Email    string `json:"email" form:"email"`
    Password string `json:"password" form:"password"`
    Remember bool   `json:"remember" form:"remember"`
}

err := auth.Attempt(c, in.Email, in.Password, auth.Remember(in.Remember))
```

`auth.Remember(false)` — an unticked box — changes nothing.

### Where tokens are kept

Tokens live in a `remember_tokens` table on your application's SQL connection.
A project made with `lemmego new` has the migration. In an existing project,
add one that creates the table with the DDL `auth` gives you for your
database:

```go
package migrations

import (
    "lemmego.org/auth"
    "lemmego.org/migration"
)

var _ = migration.Add("20261226120000_create_remember_tokens_table",
    migration.Steps(
        migration.SQLFor(auth.RememberTokensTable),
        migration.Alter("remember_tokens", func(t *migration.Table) { t.Index("expires_at") }),
    ),
    migration.SQL(`DROP TABLE IF EXISTS remember_tokens`),
)
```

`migration.SQLFor` hands `RememberTokensTable` the database being migrated —
MariaDB as `mysql`, libSQL as `sqlite` — so the same file serves each. The
index on `expires_at` is what makes [deleting expired
tokens](#deleting-expired-tokens) cheap.

If your table was created before v0.8.4 without that index, add it with a
migration of its own:

```go
var _ = migration.Add("20261228090000_index_remember_tokens_expires_at",
    migration.Alter("remember_tokens", func(t *migration.Table) { t.Index("expires_at") }),
    migration.Alter("remember_tokens", func(t *migration.Table) { t.DropIndex("remember_tokens_expires_at_index") }),
)
```

The cookie, `remember_token`, holds two random values: a **selector** that
finds the row, and a **validator** that proves the cookie is genuine. The
table stores only a SHA-256 of the validator, so a copy of the table signs
nobody in.

To keep tokens elsewhere — Redis, another database — implement
`auth.RememberStore` and give it to the provider:

```go
type RememberStore interface {
    Save(ctx context.Context, token auth.RememberToken) error
    Find(ctx context.Context, selector string) (auth.RememberToken, error) // auth.ErrRememberTokenNotFound when missing
    Delete(ctx context.Context, selector string) error                    // a missing token is not an error
    DeleteUser(ctx context.Context, userID string) error
}
```

```go
&auth.Provider{Users: ormauth.Users[models.User](), RememberTokens: myStore}
```

With no database connector and no `RememberTokens`, `auth.Remember(true)`
returns `auth.ErrRememberUnavailable` and nobody is signed in. Everything
else about signing in keeps working.

### When a cookie signs a browser in

The first `auth.Check` on a request with no session uses the cookie. That
check usually comes from `auth.Protected` or `auth.Guest`, but it can come
from your own code too, such as a `UserLocale` that asks who the reader is.
The token is replaced and the new cookie is set on the response, so:

- **A token is used once per request.** Any later `Check` on the same
  request, on any Context built from it, gets the account the first one
  signed in.
- **A Context with no response writer never uses a token.** On a Context
  made with `app.NewContext(a, nil, r)`, `Check` treats the request as signed
  out and leaves the token alone, because the cookie that replaces it could
  not be sent.
- **Check before you write the response.** A cookie set after the response
  has started is never sent. `Protected` and `Guest` run before your handler,
  so a protected page is covered.

### How long a token lasts

A token lasts `AUTH_REMEMBER_LIFETIME` — 30 days by default — counted from the
sign-in that issued it. Expiry is judged by the application's clock, so a test
can travel past it with `a.Travel`.

Each time a token signs a browser in, it is replaced with a new one that keeps
the original expiry. A stolen cookie therefore works at most until its owner's
next visit, and remembering never stretches beyond the lifetime you set.

### Revoking tokens

Tokens stop working without you doing anything when:

- **The person logs out.** `auth.Logout` deletes the token that browser
  carried. Their other remembered browsers stay signed in.
- **The password changes.** Each token is tied to a fingerprint of the
  password hash it was issued under, so a new password revokes every token.
- **Someone presents a guessed or stolen half.** A cookie with a real selector
  and the wrong validator revokes all of that user's tokens. The owner signs
  in once more; whoever held the cookie loses it.
- **The user is gone.** `ByID` answering `ErrUserNotFound` deletes their
  tokens.

To sign someone out of every remembered browser for another reason — an
administrator locking an account, a "sign out everywhere" button — call
`auth.Forget`:

```go
if err := auth.Forget(c, userID); err != nil {
    return err
}
```

### Deleting expired tokens

A token is deleted when it is used, replaced or revoked. A token whose browser
never comes back stays in the table after it expires — one row for each
sign-in nobody returned from. It signs nobody in, but the table keeps growing.

Schedule `auth.PruneRememberTokens` to delete them, once a day is plenty:

```go
&queue.Provider{Tasks: func(s *scheduler.Schedule) {
    s.Call("auth:prune-remember-tokens", auth.PruneRememberTokens(s.App())).Daily().OnOneRunner()
}}
```

It deletes every token that expired by the application's clock, a thousand
rows per statement, so a large backlog never holds the table's locks for long.
To run it yourself, call `auth.Get(app).PruneRememberTokens(ctx, now)`, which
reports how many it deleted.

A store of your own can do the same by implementing `auth.RememberPruner`:

```go
type RememberPruner interface {
    PruneExpired(ctx context.Context, now time.Time) (int64, error)
}
```

If your store doesn't implement it, the task fails with
`auth.ErrRememberPruneUnsupported`, so the scheduler reports the problem
instead of silently doing nothing.

## Signing in without a password

Sometimes the identity is proved some other way: a magic link, a single
sign-on assertion, an email confirmation, an account that registration just
created, an administrator impersonating a user. `auth.LoginAs` does everything
`Attempt` does after the password check:

```go
// A magic link whose signature you have verified
user, err := orm.Model[models.User]().Where(orm.Eq("email", link.Email)).First(c)
if err != nil {
    return err
}
if res := auth.LoginAs(c, user); res.Err != nil {
    return res.Err
}
return c.Redirect(auth.Intended(c, "/dashboard"))
```

`LoginAs(c, user, opts...)` takes your model when your `Users` can tell its id
(`ormauth`'s can), or an `auth.Account` from any `Users`. It accepts the same
`auth.Remember` option, dispatches `LoggedIn`, and returns an
`*auth.LoginResult` carrying the JWT and any error.

`LoginAs` authenticates whoever you hand it. Verifying the identity first is
your job.

## Middleware

```go
r.Get("/dashboard", auth.Protected, handlers.Dashboard)    // 401 if anonymous, or the login page
r.Get("/login", auth.Guest, handlers.LoginForm)            // redirects if signed in
r.Get("/profile", auth.OptionalAuth, handlers.Profile)     // populates, never blocks
```

`Protected` tells three failures apart:

| Situation | Status |
|---|---|
| No credential, or one naming a user who no longer exists | 401, or a redirect to the login page when `LoginRoute` is set |
| The user store is unreachable | 503 |
| No `Users` is configured | 500 |

A 401 also **revokes the credential** — the session is destroyed and the `jwt`
and `remember_token` cookies expired — so a token naming a deleted user stops
being presented rather than failing a lookup on every request until it
expires.

A request with no session and no JWT but a valid remember-me cookie passes
`Protected`: it is signed in, given a fresh session for the rest of the visit,
and `LoggedIn` is dispatched with `Remembered: true`.

### Sending visitors to the login page

A 401 is the right answer for an API client, but a person who follows a link
to `/dashboard` while signed out should land on your login form, not an error
page. Set `LoginRoute` and `Protected` does that for you:

```env
AUTH_LOGIN_ROUTE=/login
```

```go
r.Get("/dashboard", auth.Protected, handlers.Dashboard)
r.Get("/login", auth.Guest, handlers.LoginForm)
r.Post("/login", auth.Guest, handlers.Login)
```

Now a signed-out `GET /dashboard?tab=billing` is redirected to `/login`, and
`/dashboard?tab=billing` is remembered in the session under
`auth.IntendedKey`. After a successful `auth.Attempt`, redirect to
`auth.Intended(c, "/dashboard")` and the visitor is back where they started.
`Intended` forgets the page as it returns it, so it is used once.

What each kind of request gets:

| Request | Response |
|---|---|
| Asks for JSON (`Accept: application/json`) | 401 — a script cannot use a login page |
| `GET` or `HEAD` from a browser, including an Inertia visit | Redirect to `LoginRoute`; the page is remembered |
| `POST`, `PUT`, `PATCH`, `DELETE` from a browser | `303 See Other` to `LoginRoute`; nothing is remembered |

A form submission is not remembered because replaying it as a `GET` after
sign-in would not repeat it. The `303` makes the browser follow the redirect
with a `GET`, rather than repeating the `PUT` or `DELETE` against your login
page; Inertia requires a `303` there for the same reason.

`Intended` only ever returns a path on your own site — `/dashboard`, never
`https://elsewhere.example` or `//elsewhere.example`. If the session holds
anything else, you get the fallback, so the login form cannot be turned into
an open redirect.

Leave `LoginRoute` empty and `Protected` answers 401 to every request. With
`DisableSession` set there is nowhere to remember the page: visitors are
still redirected, and `Intended` returns the fallback.

## Logout

```go
auth.Logout(c)
```

This destroys the session, expires the `jwt` cookie, deletes the remember-me
token the browser carried and expires its cookie, then dispatches
`auth.LoggedOut`. Anything you write afterwards — a flash message on the way
to the login page, say — lands in a fresh session. The person's other
remembered browsers stay signed in; `auth.Forget(c, id)` signs those out too.

If you have set `DisableSession` (`AUTH_DISABLE_SESSION=true`), read this
closely. With no session there is nothing server-side to destroy, so logging
out clears the cookie and nothing more: **a copy of the token taken
beforehand remains valid until it expires.** There is no revocation. If that
matters — and for a browser client it usually does — keep the session on. The
JWT still works alongside it, so `/api/*` keeps accepting bearer tokens.

## What is in a JWT

```json
{ "sub": "42", "iat": 1790531597, "exp": 1790617997 }
```

A subject and two timestamps, read from the application's clock. Nothing else
about the user, because a JWT is signed, not encrypted: anything in it is
readable by anyone holding it.

`Opts.JwtClaims` merges your own claims in, but it cannot set `sub`, `iat` or
`exp` — those are applied last and unconditionally, because `sub` is the id
`ByID` looks up on every request.

## Choosing your credentials

```env
# Sessions and bearer tokens both — the default, and the usual choice
AUTH_DISABLE_SESSION=false

# A bearer token only, with no revocation
AUTH_DISABLE_SESSION=true
```

Either way the JWT is signed with `JWT_SECRET`, or `APP_KEY` when that is not
set. An application serving pages wants a session. An application serving only an
API has no cookie jar to renew and can reasonably go token-only, as long as
you have read the `Logout` note above.

## Moving from `UserLoader`

If your project sets `auth.Opts{UserLoader: …}` and signs in with
`auth.Login(c, user, email, password)`, it keeps working; both are removed in
v0.9.0. A `UserLoader` can find a user by id but not by login, so
`auth.Attempt` answers `auth.ErrNoLogin` until you replace it:

1. Set `Users` on the provider — `ormauth.Users[models.User]()`, the adapter
   `lemmego gen auth-adapter` writes, or your own — and remove `UserLoader`.
2. Delete `GetID`, `GetUsername` and `GetPassword` from your model, and any
   repository method that existed only to feed `auth.Login`.
3. Replace the login handler's lookup and `auth.Login` call with
   `auth.Attempt`, and return its error.
4. For remember-me, add the `remember_tokens` migration.

[Upgrade notes](/docs/appendix/upgrading#framework-v080--auth-finds-users-through-users-and-signs-in-with-authattempt)
has the details.

## Next steps

- [The current user](/docs/security/current-user) — reading the signed-in user
  in a handler.
- [Session](/docs/session) — the store a sign-in writes into, and flash
  messages.
- [Authorization](/docs/authz/) — what that user is then allowed to do.
