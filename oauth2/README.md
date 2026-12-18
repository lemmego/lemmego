# lemmego/oauth2

An OAuth 2.0 authorization server for [Lemmego](https://lemmego.org), in the
spirit of Laravel Passport: your application issues and revokes the tokens
third parties use to call its API.

This is the server side. Signing in to *someone else's* provider — "log in
with GitHub" — is auth's social sign-in, and keeping tokens to call someone
else's API on a user's behalf is [`oauth2/client`](client): both are the
client side, a different and much smaller thing.

> **Status: usable, undocumented.** Everything below works: it has been driven
> end to end in a scaffolded project — install, publish, migrate, create a
> client, issue a token over HTTP, introspect it, revoke it. What is missing is
> documentation on lemmego.org and a tagged release. See
> [What is missing](#what-is-missing).

## What it does

| Grant | Notes |
|---|---|
| Authorization code + PKCE | S256 only. Required of every client by default, not just public ones. |
| Refresh token | Rotating, with reuse detection. |
| Client credentials | Confidential clients only; no refresh token, per RFC 6749 §4.4.3. |
| Device authorization | RFC 8628, for CLIs, TVs and headless devices. |
| Personal access tokens | Long-lived tokens a user makes for themselves. |

### Standards

| | |
|---|---|
| RFC 6749, 6750 | The framework and bearer tokens |
| RFC 7009 | Revocation |
| RFC 7591 | Dynamic client registration — public clients, off by default |
| RFC 7636 | PKCE, S256 only |
| RFC 7638 | JWK thumbprints as key ids |
| RFC 7662 | Introspection, confidential clients only |
| RFC 8252 | Loopback redirects on any port; `localhost` behind `LoopbackLocalhost` |
| RFC 8414 | Server metadata, per issuer |
| RFC 8628 | Device authorization, which `DisableDeviceFlow` removes |
| RFC 8707 | Resource indicators, one resource per token |
| RFC 9068 | JWT access tokens |
| RFC 9207 | `iss` on every authorization response |
| RFC 9700 | Current best practice |
| RFC 9728 | Protected resource metadata and the `resource_metadata` challenge |

Two grants are not implemented: the **implicit** grant, which is obsolete,
and the **password** grant, which RFC 9700 deprecates because it requires the
client to handle the user's credentials directly. Passport dropped both too.
They are absent rather than disabled, so no configuration can turn them on.

## Getting started

```bash
go get lemmego.org/oauth2
```

Register the provider in `bootstrap/providers.go`, **below** the database
connector — providers run in order, and this one resolves the connection the
connector registers:

```go
&ormconnector.Provider{},
&oauth2.Provider{},
```

Then:

```bash
lemmego run oauth:install                        # signing keys, and what to do next
lemmego run publish --tags=oauth2-migrations     # the migration
go build ./...                                   # the migration must be compiled in
lemmego run migrate up
lemmego run oauth:client --name "My App" --redirect-uri https://app.example.com/cb
```

The build is the step people miss: the migration was written by a running binary
that does not contain it yet.

There is no configuration file. The provider reads `oauth2.Config` from
`OAUTH_*` once, before anything starts — `OAUTH_ISSUER` falling back to
`APP_URL`, `OAUTH_ACCESS_TOKEN_TTL`, `OAUTH_REQUIRE_PKCE` and the rest — and a
`Configure` hook decides what only code can say, such as the scopes:

```go
&oauth2.Provider{Configure: func(cfg *oauth2.Config, c *app.ConfigContext) {
    cfg.Scopes = map[string]string{"orders:read": "See your orders"}
}}
```

The hook changes a fully built configuration, so PKCE and refresh-token
rotation stay on unless it turns them off.

### Commands

| Command | Does |
|---|---|
| `oauth:install` | Generates signing keys and prints the remaining steps |
| `oauth:keys` | Generates keys; `--rotate` retires the current one instead |
| `oauth:client` | Registers a client; `--public`, `--personal`, `--client-credentials`, `--device` |
| `oauth:purge` | Deletes expired rows; `--dry-run` to look first |
| `oauth:routes` | Prints the mounted endpoints, the issuer and the active key |

`oauth:keys` writes the private key with `O_EXCL`, so a second run fails
rather than replacing it — replacing a signing key invalidates every access
token in flight and every refresh token ever issued. `--rotate` is the
supported way to change keys, and the retired key keeps verifying its own
tokens until they expire.

## Endpoints

| Endpoint | Mounted as | Why |
|---|---|---|
| `{prefix}/token` | raw handler | no CSRF, no session, RFC 6749 error bodies |
| `{prefix}/device/code` | raw handler | machine to machine |
| `{prefix}/revoke` | raw handler | RFC 7009 |
| `{prefix}/introspect` | raw handler | RFC 7662; no CORS, confidential clients only |
| `/.well-known/jwks.json` | raw handler, at the root | public and cacheable, with a strong ETag |
| `/.well-known/oauth-authorization-server` | raw handler, at the root | RFC 8414 requires the root |
| `{prefix}/authorize` | typed route | browser flow: CSRF, session, consent |
| `{prefix}/device` | typed route | the user-code screen |

The split is the design rather than a workaround. A raw handler never enters
the framework's `Handler` pipeline, so CSRF verification never sees the token
endpoint — correct, and correct *by construction* rather than because a
project remembered to add an exclusion pattern. A protocol endpoint whose
correctness depends on someone editing `bootstrap/middleware.go` is a
foot-gun.

The cost, stated rather than hidden: a raw handler is not counted by the
framework's in-flight request tracking, so a graceful shutdown will not wait
for a token exchange. Those take milliseconds.

The human-facing routes do want the pipeline, being first-party, cookie
authenticated and browser driven.

## One issuer per host

By default every token carries the configured `issuer`. An application that
is several authorization servers at once — one per tenant host, say — sets
`Provider.Issuer` instead:

```go
&oauth2.Provider{
    Issuer: func(r *http.Request) (string, bool) {
        tenant, ok := tenants.ByHost(r.Host)
        if !ok {
            return "", false // not an authorization server: every endpoint 404s
        }
        return "https://" + tenant.Host, true
    },
}
```

The resolved issuer is the `iss` of every token issued on that host, the
issuer `Verify` and `Protect` demand, and the base of every URL in the
discovery document. One signing key serves every host, so the `iss` check is
what stops a token minted on one tenant from opening another. A request the
resolver refuses gets 404 from every endpoint this package mounts, including
the consent screen.

`WithIssuer` and `IssuerFrom` carry the issuer on a context, for code that
calls the server directly rather than through its handlers.

## Resource indicators

A client may name the API it wants a token for with an RFC 8707 `resource`
parameter. The token's `aud` is then that resource rather than the default
audience, and only `VerifyFor(ctx, token, resource)` accepts it — so a token
for one API on the host is refused by another. Without a `resource`, `aud`
is the configured audience exactly as before, and `Verify` checks it.

`Provider.Resource` decides which resources exist and what audience each maps
to. Without it, any absolute URL on the issuer's own origin is accepted as
itself. A refused resource is `invalid_target`. The audience is fixed at
consent: the code exchange and every refresh may repeat the resource but not
change it, and a refreshed token keeps the audience of the one it replaced.
Revocation and introspection answer for tokens of every audience.

## Protecting your API

```go
r.Group("/api").UseBefore(oauth2Provider.Protect("orders:read"))
```

The provider registers itself in the application's container as it boots,
beside its `*Server`, `*Config` and `Store`, so a route definition reaches it
from the application it is given:

```go
func APIRoutes(a app.App) {
	oauth, ok := oauth2.Get(a) // app.Lookup[*oauth2.Provider](a)
	if !ok {
		return
	}
	a.Router().Group("/api").UseBefore(oauth.Protect("orders:read"))
}
```

`Protect` sets both the `*Principal` and auth's own user key, so a handler
already written against `auth.AuthUser` keeps working against a bearer token
unchanged — and `auth` never learns this package exists, which keeps the
dependency pointing one way. The user row itself is loaded by auth's own
user loader, the same as for a session.

`ProtectWith` takes `ProtectOptions`: `Scopes`; `Audience`, which checks
tokens with `VerifyFor` so one issued for another resource is refused;
`ResourceMetadata`, the URL sent as `resource_metadata` in every challenge;
and `Realm`. `Protect(scopes...)` is `ProtectWith` with only `Scopes`.

Refusals carry RFC 6750 and RFC 9728 challenges: no token is 401
`Bearer realm="api", resource_metadata="…", scope="…"`; a bad, expired or
wrong-audience token is 401 `error="invalid_token"`; a valid token missing a
scope is 403 `error="insufficient_scope", scope="…"`.

`ProtectedResourceHandler(describe)` serves the RFC 9728 metadata document a
client finds through `resource_metadata` — public, any origin, cached five
minutes, under the request's issuer, 404 when `describe` returns false — and
`ProtectedResourceMetadataURL(resource)` says where to mount it:
`https://h/mcp` is described at
`https://h/.well-known/oauth-protected-resource/mcp`.

## Managing clients

A signed-in user manages their own clients at `{prefix}/clients` — a plain Go
template page, no JavaScript, in the same style as the consent screen.

It lists **their own** clients and nobody else's. That is what makes it safe
without an administrator role: a page showing every client would leak the
existence of every integration to whoever reached it. A client belonging to
someone else is reported as "No such client" rather than "forbidden", so the
page cannot be used to discover which client ids exist.

Being a typed route rather than a raw handler, it inherits the framework's
CSRF protection and session — and carries its own token as well, because the
REST preset installs no CSRF middleware and a page that can register an OAuth
client is not one to leave unprotected.

Set `management_routes` to `false` to turn it off, or replace the page with
`ClientsView`.

## Dynamic client registration

`Registration.Enabled` mounts RFC 7591 registration at `{prefix}/register`
and advertises it as `registration_endpoint`. It exists for clients nobody
registered ahead of time — an AI assistant connecting to an MCP server is the
usual one — and since anyone can call it, it accepts little: public clients
(`none`) unless `AllowConfidential`, the authorization code and refresh grants
only, at most `MaxRedirectURIs` redirect URIs through the same validation as
every other, scopes from the configured set, and a `client_name` stripped of
control and formatting characters and cut to 100 runes. `logo_uri`,
`client_uri`, `tos_uri` and `software_statement` are ignored and never stored,
because a link or an image on a consent screen that anyone can set is a
phishing kit. Errors use RFC 7591's `invalid_redirect_uri` and
`invalid_client_metadata`.

Registrations are rate limited per client IP through the package's limiter.
The IP is `ratelimit.ClientIPFromRequest`'s, so once the application has
called `ratelimit.TrustProxies` the limit counts the forwarded client exactly
as its own rate limits do, with no hook; `Provider.ClientIP` replaces that. A registered
client is `Dynamic` and bound to the issuer it registered under, and the
authorize and token endpoints treat it as unknown under any other.
`Server.Prune` — what `oauth:purge` runs — also deletes dynamic clients older
than `UnusedClientTTL` (24h) that hold no code or token.

## Redirect URIs

Matched by exact string equality, except that a loopback redirect
(`127.0.0.1`, `[::1]`) may arrive on any port, per RFC 8252 section 7.3.
`http://localhost` is not loopback by default, as RFC 8252 section 8.3
recommends; `LoopbackLocalhost` makes it one, for the native and CLI clients
— MCP clients among them — that register it anyway. The host must then be
exactly `localhost`: `localhost.evil.test` and `localhost@evil.test` are not.

## Authorization responses and defaults

Every authorization response — the code, a refusal, an error — carries RFC
9207's `iss`, and the metadata says so with
`authorization_response_iss_parameter_supported`. `DefaultScopes` is what a
request naming no scope asks for; without it, such a request gets the
client's registered scopes as before. `DisableDeviceFlow` unmounts the device
endpoints and drops them from the metadata.

## The consent screen

The default is one self-contained HTML document: inline styles, no
JavaScript, no external assets. Self-containment is what makes it work
whatever the project's frontend, since a Templ or Inertia application has no
Go template cache to render through and no page component for this route.

Override it with `ConsentView` and `DeviceView`. An Inertia project must,
because its pages live in a JavaScript bundle this package knows nothing
about; `ConsentPage(c, data)` hands the `ConsentData` — which also carries
`Issuer`, the requested `Resource` and the resulting `Audience` — to the
application's own renderer, so it can answer with `inertia.Respond`.

`Owner(c) (id, error)` says who is consenting, ahead of the older
`ResourceOwner`. `ErrLoginRequired` sends the visitor to `login_route`; any
other error is a 403, since a signed-in visitor sent to sign in would loop.
The login redirect keeps its `redirect` parameter and also stores the page
under `auth.IntendedKey`, so `auth.Intended` returns the visitor to consent.

The decision is rebuilt from the session, not from the posted body — a page
that displayed `read` cannot post back `read write admin`. The form carries
this package's own single-use nonce alongside the framework's CSRF token,
because the REST preset installs no CSRF middleware at all.

## Tokens

Access tokens are RS256 JWTs following RFC 9068 (`typ: at+jwt`), whose `jti`
is a row in `oauth_access_tokens`. That row is what makes revocation real: the
signature proves the token was issued, and the row proves it still counts.

The cost is one RSA verification and one indexed primary-key read per
authenticated request. `revocation` can be set to `never` (under which
revoking does nothing until the token expires), and the configuration comment
says so in those words. `cached` is accepted, but no cache is implemented: it
currently behaves exactly like `always`.

The `kid` is the **RFC 7638 JWK thumbprint** rather than a name. The same key
therefore has the same `kid` in every process with no state to keep in sync —
and a `kid` is only ever a lookup into a map of keys already loaded, never a
path or a filename, so `"kid": "../../etc/passwd"` resolves to nothing and is
rejected before anything touches a filesystem.

Rotation moves the active key aside; its public half stays in the ring and in
the JWKS, so tokens it signed keep verifying until they expire.

A refresh token is spent when it is used. Presenting a spent one again is
reuse — one of its two holders is not the client — so every token of that
authorization is revoked and the error says `this refresh token has already
been used; every token from the same authorization has been revoked`. A
refresh token revoked without being spent — by `RevokeAuthorization`,
`RevokeClient` or the family revocation that follows a reuse — answers
`invalid_grant` with `this refresh token has been revoked` instead, so a
disconnected client is not reported as a thief.

`OAUTH_REUSE_GRACE_PERIOD` (`Config.ReuseGracePeriod`, default `0s`, which keeps
the behaviour above exactly) forgives a client that refreshes from two
workers at once, or crashes before saving what a refresh returned (RFC 9700
section 4.14.2). A spent token presented again no later than that after its
rotation is answered with a new pair instead of revoking anything, provided
it is the **immediate predecessor** of the family's live refresh token: its
successor must be unrevoked, unrotated and unexpired, and the rotation —
the successor's `created_at` — within the period. Only hashes are stored, so
the successor itself cannot be handed back; it is rotated, atomically, to a
new refresh token returned with a new access token, which leaves the family
exactly one live refresh token. Scopes are the successor's, narrowable as on
any refresh. A token two rotations back, one whose family was revoked, or one
presented after the period is handled as reuse, as without a grace period. If
a third refresh in the same burst moves the successor on first, that caller
gets `the refresh token is invalid or has expired` and the family is left
alone.

Each access token records when it was last used. `Verify`, `VerifyFor` — and
so `Protect` — set `AccessToken.LastUsedAt` on the row they have just read,
but only when it is unset or older than `LastUsedInterval` (five minutes), and
the `UPDATE` repeats that condition, so a client calling all day costs one
write per token per interval rather than one per request. The write is best
effort: a failure is logged and the request still authenticates. Revocation
and introspection do not count as use, and under `revocation: never` no row
is read, so nothing is recorded. A `Store` of your own opts in by
implementing `AccessTokenToucher`, which `storetest.Run` checks when present.

## Personal access tokens and connected applications

`IssuePersonalAccessToken(ctx, PersonalAccessTokenRequest{UserID, Name,
Scopes, TTL, Resource})` issues a token against the client
`PersonalAccessClientID` (`personal-access-client`, made by
`oauth:client --personal`). `TTL` can only shorten `ttl.personal_token`;
`Resource` resolves to the token's audience under the issuer on the context.
`CreatePersonalAccessToken` is the same with the defaults.
`PersonalAccessTokens(ctx, userID)` lists a user's live ones and
`RevokePersonalAccessToken(ctx, userID, id)` revokes one, answering
`ErrNotFound` for a token that is not theirs.

`Authorizations(ctx, userID)` lists the applications a user granted access
that still hold a live access or refresh token, one per client, without
personal access tokens; `RevokeAuthorization(ctx, userID, clientID)` revokes
that user's access and refresh tokens for the client.

Both say when they were last used: a personal access token's
`AccessToken.LastUsedAt`, and an `Authorization`'s `LastUsedAt` — the latest
across every access token of the live grant, including ones since refreshed
away, but not a grant the user disconnected before connecting again. Either is
nil for one never used, and accurate to `LastUsedInterval`.

## Persistence

The store is written against `database/sql` and a dialect, resolved through
`db`:

```go
conn, ok := db.Resolve(a)      // whichever ORM opened the connection
store, err := oauth2.NewSQLStore(conn)
```

It does not depend on an ORM or on GPA. GPA is off by default in a scaffolded
project, makes the provider and the native handle mutually exclusive under
GORM and Bun, and cannot hand out a repository through an interface at all,
since Go forbids generic methods on interfaces — so a framework package that
needs its own tables cannot build on it.

`Store` exposes **transitions, not CRUD**. Consuming an authorization code,
rotating a refresh token and claiming a device poll each have to be atomic
against a concurrent identical request, so each is one method whose result
distinguishes "it worked" from "it was already used" and from "it never
existed". In SQL each is a single conditional `UPDATE` whose affected row
count is the decision. Exposing `Get` and `Update` instead would let every
caller re-implement that race, and one of them would get it wrong.

An in-memory `Store` ships for tests and for trying the server out.

## The migration is yours

`lemmego publish --tags=oauth2-migrations` writes a real migration into your
configured migration path, with the schema spelled out as ordinary
`migration.Create` calls — the same form as the `create_users_table` migration
a scaffolded project already has.

The file is then **yours**: add a column, widen a type, drop the device-code
table if you will never use the device grant. Nothing in this package reads it
back. A stub that called into the package would have looked like ownership and
given none of it, since changing anything would have meant forking.

What the server does expect is that the columns it reads and writes still
exist with compatible types. Removing a table disables the grant that uses it;
removing a column the server writes fails at runtime rather than at migrate
time.

## Upgrading an existing database

Resource indicators and dynamic registration added five columns — the
audience and resource here, and `dynamic` and `issuer` on clients. A project
whose migration predates them adds them itself — the published migration is
the project's own, and nothing re-runs it:

```sql
ALTER TABLE oauth_clients        ADD COLUMN dynamic BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE oauth_clients        ADD COLUMN issuer VARCHAR(255) NULL;
ALTER TABLE oauth_auth_codes     ADD COLUMN resource TEXT NULL;
ALTER TABLE oauth_access_tokens  ADD COLUMN audience TEXT NULL;
ALTER TABLE oauth_refresh_tokens ADD COLUMN audience TEXT NULL;
```

Rows written before then read as the default audience, which is what their
tokens carry, and existing clients as static ones bound to no issuer.

Listing a user's connected applications reads refresh tokens by `user_id`,
which a fresh migration now indexes. An existing database adds the index
itself:

```sql
CREATE INDEX oauth_refresh_tokens_user_id_index ON oauth_refresh_tokens (user_id);
```

A `Store` of your own gains one method, `RefreshTokensForUser`, which
`storetest.Run` checks.

Recording when an access token was last used added a nullable column. Every
query of the access token table reads it, so add it **before** deploying the
version that does — until then every token fails to verify:

```sql
-- MySQL
ALTER TABLE oauth_access_tokens ADD COLUMN last_used_at DATETIME(6) NULL;
-- PostgreSQL
ALTER TABLE oauth_access_tokens ADD COLUMN last_used_at TIMESTAMP(6) NULL;
-- SQLite
ALTER TABLE oauth_access_tokens ADD COLUMN last_used_at DATETIME(6) NULL;
```

Existing tokens read as never used until their next request.

## Testing

```bash
go test ./...                       # in-memory and SQLite
GOWORK=off go test ./...            # as a published module

export OAUTH2_POSTGRES_DSN="postgres://$USER@127.0.0.1:5432/lemmego_oauth2_test?sslmode=disable"
export OAUTH2_MYSQL_DSN="root@tcp(127.0.0.1:3306)/lemmego_oauth2_test?parseTime=true&loc=UTC"
go test -run TestIntegration ./...  # the same contract on MySQL and PostgreSQL
```

`storetest` holds the contract every `Store` must satisfy, and both
implementations run it on all three dialects. It has already earned its keep
twice: it caught the in-memory store silently overwriting a duplicate token id
where SQL rejects it, and it caught the schema builder rendering SQLite DDL
for every dialect.

Time comes from an injectable clock, so expiry is tested by advancing a
variable rather than by sleeping.

### What the adversarial suite proves

Code replay (and that it revokes the whole family), code substitution across
clients, `redirect_uri` substitution at exchange, PKCE downgrade, stripping,
`plain`, and the classic bug of comparing the verifier against the challenge
instead of deriving it; refresh reuse, refresh bound to its client, scope
elevation at exchange and at refresh; concurrent exchange issuing exactly one
token; `alg:none`, HMAC confusion using four encodings of the public key,
algorithm substitution within the RSA family, `kid` injection, `typ`
confusion, cross-issuer and cross-audience tokens, a forged `jti` failing
closed, and a JWKS carrying no private material.

**This proves the listed attacks are blocked. It does not prove the absence of
attacks** — that is the risk taken in hand-rolling a protocol implementation
rather than using an audited one such as `ory/fosite`.

## What is missing

- Documentation on lemmego.org.
- A tagged release. The module is not yet versioned, so `go get` resolves it
  only from a branch.
- Client ID Metadata Documents, the registration the 2025-11-25 MCP
  specification prefers to RFC 7591. Dynamic registration is what is
  implemented.
- Several resources in one token. RFC 8707 allows a client to name more than
  one; this server refuses that with `invalid_target` rather than pick one.
- RFC 7592 registration management: a dynamically registered client cannot
  read, update or delete its own registration. An unused one is pruned.

## Licence

Same as the rest of Lemmego.
