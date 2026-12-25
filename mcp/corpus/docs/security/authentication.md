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
an **id**, and `auth` reads the row back through a loader you supply.

[The current user](../current-user) covers what that means in your handlers;
this page covers configuring it.

## Setup

```go
func LoadProviders() []app.Provider {
    return []app.Provider{
        // The connector comes first: the loader below resolves a repository,
        // and a repository needs a connection.
        &ormconnector.Provider{},
        &auth.Provider{
            Opts: &auth.Opts{
                UserLoader: func(c app.Context, id string) (any, error) {
                    return repos.User(c.App()).FindByID(c, id)
                },
            },
        },
    }
}
```

The rest of `auth.Config` comes from your `.env`, read once before anything
starts:

| Env variable | Default | Field |
|---|---|---|
| `JWT_SECRET` | `APP_KEY` | `JwtSecret` — signs and verifies the JWT |
| `JWT_EXPIRATION` | `24h` | `JwtExpiration` — how long a minted JWT lives |
| `AUTH_LOGIN_ROUTE` | empty | `LoginRoute` — where `Protected` sends a signed-out browser |
| `AUTH_HOME_ROUTE` | `/home` | `HomeRoute` — where `Guest` sends a signed-in visitor |
| `AUTH_DISABLE_SESSION` | `false` | `DisableSession` — authenticate by JWT alone |
| `APP_URL` | — | `AppURL` — the base of a social provider's redirect URI |

`lemmego new` always writes an `APP_KEY`, so the JWT has a secret even when you
set no `JWT_SECRET`. To decide a value in code, use a `Configure` hook; it runs
after the environment is read:

```go
&auth.Provider{
    Configure: func(cfg *auth.Config, c *app.ConfigContext) {
        cfg.LoginRoute = "/login"
        cfg.HomeRoute = "/dashboard"
    },
    Opts: &auth.Opts{UserLoader: loadUser},
}
```

`Opts` keeps only what code can say: `UserLoader`, `JwtClaims`,
`SocialProviders`, `SocialStore` and `LinkPolicy`. The JWT cookie takes its
path, domain, `Secure`, `HttpOnly` and `SameSite` from the session's
configuration, so the two cookies agree.

`UserLoader` takes an `app.Context` rather than a plain `context.Context`
because `LoadProviders` runs before the service container is populated — there
is no `app.App` in scope to close over. `c.App()` resolves it per request.

Without a loader, `auth` can verify a credential but cannot produce a user.
Protected routes then answer **500**, not 401: a missing loader is a
misconfiguration, and answering 401 would send you looking for a bad password.

## The user model

Your user type implements `UserProvider`:

```go
type UserProvider interface {
    GetID() string
    GetUsername() string
    GetPassword() string
}
```

`GetID` returns a **string**, and that string is the identity — it becomes the
JWT's `sub` and the value stored in the session. `Login` refuses a user whose
`GetID()` is empty rather than minting a credential whose next request fails.

```go
type User struct {
    ID       uint64
    Name     string
    Email    string
    Password string
}

func (u *User) GetID() string       { return strconv.FormatUint(u.ID, 10) }
func (u *User) GetUsername() string { return u.Email }
func (u *User) GetPassword() string { return u.Password }
```

## Hashing passwords

Hash a password with `utils.Bcrypt` before you store it — usually in the
model's `BeforeCreate` hook, as the scaffolded `User` does — and never store
or log the password itself. `auth.Login` checks an attempt against the hash.

```go
hashed, err := utils.Bcrypt(input.Password)
```

The cost is `BCRYPT_ROUNDS`, the name existing `.env` files already use: 10
when it is not set, and a value
outside bcrypt's range of 4 to 31 is clamped into it. Each step doubles the
time a hash takes — for you, and for whoever steals the database. A value that
is not a whole number is an error from `Bcrypt`, not a silent fallback.
`utils.Bcrypt(password, 12)` names a cost explicitly and ignores the variable.

```bash
# .env — production can raise it
BCRYPT_ROUNDS=12
```

Changing `BCRYPT_ROUNDS` never locks anybody out: a bcrypt hash carries its own
cost, so existing hashes keep verifying and only new ones use the new cost.
Tests hash at 4; see [Testing](/docs/testing#password-hashing-is-cheap-in-tests).

## The loader

```go
func (r *UserRepository) FindByID(ctx context.Context, id string) (*models.User, error) {
    pk, err := strconv.ParseUint(id, 10, 64)
    if err != nil {
        return nil, fmt.Errorf("%w: %q is not a user id", auth.ErrUserNotFound, id)
    }
    user, err := r.db.Model[models.User]().Where(orm.Eq("id", pk)).First(ctx)
    if errors.Is(err, orm.ErrNotFound) {
        return nil, fmt.Errorf("%w: id %d", auth.ErrUserNotFound, pk)
    }
    return user, err
}
```

Two rules make the difference between a good day and a bad one:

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

`(nil, nil)` and a typed nil — `(*models.User)(nil)` — are both treated as
not-found. Neither authenticates.

## Login

```go
var errInvalidCredentials = errors.New("those credentials do not match")

func login(c app.Context) error {
    // nil for an email nobody has; any other failure is returned.
    account, err := repos.User(c.App()).ForLogin(c, input.Email)
    if err != nil {
        return err
    }

    result := auth.Login(c, account, input.Email, input.Password)
    if result.Err != nil {
        return c.Error(422, errInvalidCredentials)
    }
    return c.JSON(app.M{"token": result.JwtToken})
}
```

You still fetch the row yourself, because you need it to check the password.
`Login` then writes only the id.

**Answer every failed login the same way.** An email nobody has and a wrong
password get one status and one message, or the login tells anyone which
emails have accounts. Hand `Login` a nil account for an unknown email rather
than answering early: it compares the password against a decoy hash at
`BCRYPT_ROUNDS` before failing, so the two take the same time too. A
scaffolded project's `ForLogin` returns that nil for the ORM's not-found error.

For a browser, send the visitor back to the page they were trying to reach
when they were asked to sign in. `auth.Intended` returns that page, or the
fallback you give it when there is none:

```go
if result := auth.Login(c, account, input.Email, input.Password); result.Err != nil {
    return c.Error(422, errInvalidCredentials)
}
return c.Redirect(auth.Intended(c, "/dashboard"))
```

See [Sending visitors to the login page](#sending-visitors-to-the-login-page)
for where that page comes from.

## Middleware

```go
r.Get("/dashboard", auth.Protected, handlers.Dashboard)    // 401 if anonymous, or the login page
r.Get("/login", auth.Guest, handlers.LoginForm)            // redirects if signed in
r.Get("/profile", auth.OptionalAuth, handlers.Profile)     // populates, never blocks
```

`Protected` distinguishes three failures that used to look alike:

| Situation | Status |
|---|---|
| No credential, or one naming a user who no longer exists | 401, or a redirect to the login page when `LoginRoute` is set |
| The user store is unreachable | 503 |
| No `UserLoader` is configured | 500 |

A 401 also **revokes the credential** — the session is destroyed and the `jwt`
cookie expired — so a token naming a deleted user stops being presented rather
than failing a lookup on every request until it expires.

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
`auth.IntendedKey`. After a successful `auth.Login`, redirect to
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

This is worth reading closely if you have set `DisableSession`
(`AUTH_DISABLE_SESSION=true`).
With no session there is nothing server-side to destroy, so logging out clears
the cookie and nothing more: **a copy of the token taken beforehand remains
valid until it expires.** There is no revocation. If that matters — and for a
browser client it usually does — keep the session on. The JWT still works
alongside it, so `/api/*` keeps accepting bearer tokens.

## What is in a JWT

```json
{ "sub": "42", "iat": 1790531597, "exp": 1790617997 }
```

A subject and two timestamps. Nothing else about the user, because a JWT is
signed, not encrypted: anything in it is readable by anyone holding it.

`Opts.JwtClaims` merges your own claims in, but it cannot set `sub`, `iat` or
`exp` — those are applied last and unconditionally. A configured `sub` used to
win, which was harmless while `sub` was decorative and became privilege
escalation the moment it was the identity.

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

## Next steps

- [The current user](/docs/security/current-user) — reading the signed-in user
  in a handler.
- [Session](/docs/session) — the store a login writes into.
- [Authorization](/docs/authz/) — what that user is then allowed to do.
