> Looking for who may do what? See Authorization (`authz`), the lemmego-authz skill.

## When to use this skill

When signing somebody in, reading the current user, protecting a route, adding
"remember me", or debugging why an authenticated request is answering 401 or
503.

`auth` is **authentication only** — who is making this request. What they are
allowed to do is `authz` (per record) and `rbac` (roles and permissions).

## The provider needs a `Users`; the model implements nothing

`auth` queries nothing itself. A verified credential — session, JWT,
remember-me cookie, OAuth2 token — carries an id, and `auth` turns it back
into a user through the `Users` the provider is given:

    type Users interface {
        ByID(ctx context.Context, id string) (auth.Account, error)
        ByLogin(ctx context.Context, login string) (auth.Account, error)
    }
    // auth.Account{ID string; PasswordHash string; User any}

Pick the adapter for the project's ORM — do not write one by hand when one
exists:

| ORM | Provider |
|---|---|
| Lemmego ORM | `&auth.Provider{Users: ormauth.Users[models.User]()}` (`lemmego.org/auth/ormauth`) |
| GORM or Bun | `lemmego gen auth-adapter --orm gorm` (or `bun`) writes `internal/repos/auth_users.go` once; `&auth.Provider{Users: repos.AuthUsers{}}` |
| anything else | implement the two methods |

`ormauth` reads the key type from the model's ORM metadata and signs in by the
`email` column against `password`; `ormauth.Login("username")` and
`ormauth.Password("password_hash")` name other columns. It also implements
`auth.Identifier` (so `auth.LoginAs(c, user)` and `apptest`'s
`a.ActingAs(user)` take the model) and `auth.Rehasher` (a hash at an old
`BCRYPT_ROUNDS` cost is replaced on sign-in).

**Do not add `GetID`, `GetUsername` or `GetPassword` to a model**, and do not
write `Opts.UserLoader`, `auth.Login` or a repository `ForLogin`: those are
the deprecated v0.7 API, removed in v0.9.0. The one exception is social
sign-in, whose `SocialStore` still returns `auth.UserProvider`.

**The error contract matters more than the signature**, and getting it wrong
turns a stale credential into an outage:

| Situation | Return | Result |
|---|---|---|
| Found | the `Account` | authenticated |
| Nobody has that id / login | an error satisfying `errors.Is(err, auth.ErrUserNotFound)` | `ByID`: 401, credential destroyed. `ByLogin`: an ordinary failed sign-in |
| An id you cannot even parse | `ErrUserNotFound` — not a failure | same as above |
| The store could not answer | any other error | 503, the credential survives |

Reporting "could not answer" for an unparsable id manufactures an outage;
reporting `ErrUserNotFound` for a database blip logs everybody out. Fill
`PasswordHash` in `ByID` too: remember-me tokens are tied to it.

## Signing in: `auth.Attempt`, and return its error

    in, err := c.Validate[inputs.LoginInput]()   // Email, Password, Remember bool
    if err != nil {
        return err
    }
    if err := auth.Attempt(c, in.Email, in.Password, auth.Remember(in.Remember)); err != nil {
        return err
    }
    return c.Redirect(auth.Intended(c, "/dashboard"))   // or app.M{"token": auth.Token(c)} for an API

`Attempt` does the lookup (`ByLogin`), the constant-time bcrypt comparison, a
decoy comparison for an unknown login (so timing does not reveal which emails
exist), the session id renewal against fixation, the JWT (`auth.Token(c)`
returns it) and the remember-me token.

**Every refusal is one error**: `*auth.CredentialsError`,
`errors.Is(err, auth.ErrInvalidCredentials)`, rendered as a 422 validation
error on `email` — "These credentials do not match our records." Return it;
do not build your own message, and never answer an unknown email differently
from a wrong password. `auth.Field("username")` and `auth.Message("…")`
change the field and text. A store failure is a 503
(`*auth.UserStoreUnavailableError`); no `Users` is `auth.ErrNoUsers`.

A second kind of account on its own form signs in with
`auth.Attempt(c, email, pw, auth.Using(owners))`; its `Account.ID` must be an
id the provider's `Users` resolves (qualify ids with `auth/subject` when the
tables share keys).

**`auth.LoginAs(c, user, opts...)`** is everything after the password check,
for an identity proved another way: a magic link, SSO, a just-registered
account, impersonation. It takes the model (with `ormauth`) or an
`auth.Account`, accepts `auth.Remember`, and returns `*auth.LoginResult`
(`.Err`, `.JwtToken`). It authenticates whoever it is handed — verify first.

## Remember me

`auth.Remember(true)` sets a `remember_token` cookie (selector:validator; only
a SHA-256 is stored) so a browser that lost its session signs back in.

- **Needs the `remember_tokens` table** on the app's SQL connection. New
  projects have the migration; an existing one adds a migration that runs
  `auth.RememberTokensTable(db.Postgres)` (`db.MySQL` for MySQL/MariaDB,
  `db.SQLite` for SQLite/libSQL) with `tx.Exec`. Or set
  `auth.Provider{RememberTokens: store}` (`auth.RememberStore`: `Save`, `Find`
  returning `auth.ErrRememberTokenNotFound`, `Delete`, `DeleteUser`). With
  neither a connection nor a store, `Remember(true)` returns
  `auth.ErrRememberUnavailable`.
- Lasts `AUTH_REMEMBER_LIFETIME` (default `720h`) from the sign-in, by the
  app's clock (`a.Travel` moves it in tests). Each use rotates the token and
  keeps the original expiry.
- Revoked by `auth.Logout` (that browser only), a password change (tokens are
  tied to the hash), a wrong validator with a valid selector (all that user's
  tokens), and `auth.Forget(c, userID)` (sign out everywhere).
- Expired tokens whose browser never returns stay in the table until pruned:
  schedule `s.Call("auth:prune-remember-tokens", auth.PruneRememberTokens(s.App())).Daily().OnOneRunner()`
  in `queue.Provider.Tasks`. A custom store opts in with `auth.RememberPruner`
  (`PruneExpired(ctx, now) (int64, error)`); one without it fails the task with
  `auth.ErrRememberPruneUnsupported`. New projects index `expires_at`; an
  existing table gets a migration of its own
  (`migration.Alter("remember_tokens", func(t *migration.Table) { t.Index("expires_at") })`) —
  never edit the existing create migration.

## Events

`auth.LoggedIn{ID, User, Remembered}`, `auth.LoginFailed{Login}` and
`auth.LoggedOut{ID}` are typed events — listen with `event.Listen` in
`internal/listeners` for audit lines, lockouts or new-device mail rather than
editing the login handler. A `LoggedIn`/`LoginFailed` listener's error is
returned by `Attempt`; a `LoggedOut` listener's is logged.

## Reading the current user

    user, ok := auth.UserAs[*models.User](c)
    if !ok {
        // A credential that authenticates a machine and no user — a client
        // credentials token, for example — is authenticated but has no user.
        return c.Error(403, fmt.Errorf("this endpoint needs a user"))
    }

`ok` being false is not the same as unauthenticated. Do not answer 401 for it.
`auth.UserID(c)` is the id without a lookup — use it instead of a `GetID`
method.

## Middleware

`auth.Protected` is the gate. Put it on the route or the group:

    r.Get("/me", auth.Protected, handlers.ProfileShowHandler)
    r.Group("/admin").UseBefore(auth.Protected)

Authentication first, then authorization — a 401 and a 403 are different
answers and the caller should get the right one.

Set `AUTH_LOGIN_ROUTE` (`auth.Config.LoginRoute`) and `Protected` sends a signed-out **browser** to that
page instead of answering 401, remembering the page it asked for; after a
successful sign-in, redirect to `auth.Intended(c, "/dashboard")`. A request
that wants JSON still gets the 401. A non-GET is not remembered and is
redirected with 303, which Inertia requires. `Intended` only returns a path on
this host, so do not build the post-login redirect from a query parameter
instead — that is an open redirect.

`auth.Logout(c)` destroys the session, expires the JWT cookie, deletes this
browser's remember-me token and dispatches `LoggedOut`.

## Social sign-in

`auth/social/{github,google}` handles the exchange. **The routes are yours to
mount**: the package does not register callbacks, because the paths are part of
the application's URL design and an OAuth redirect URI has to be registered
with the provider anyway.

## Testing it

`a.ActingAs(user)` signs requests in without a credential, reading the id
through the app's `Users`. To test the real sign-in and remember-me, post to
the login route with `"remember": true`, call `a.RestartBrowser()` (drops the
session and JWT cookies, keeps `remember_token`), and assert the next
protected request is 200. See the lemmego-testing skill.

## Before you write any of it

Run `module-api` on `auth` (and `auth/ormauth`) for exact signatures, and
`search-docs` with section `security/authentication` for the walkthrough. If
you are reaching for roles or permissions, stop and read the `lemmego-rbac`
skill — do not model them as columns on the user.
