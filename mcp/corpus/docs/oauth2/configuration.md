---
title: Configuration
type: docs
prev: docs/oauth2/installation
next: docs/oauth2/clients
weight: 152
sidebar:
  open: true
---

The provider reads its configuration, `oauth2.Config`, from `OAUTH_*` once,
before anything starts, so a deployment changes a setting with an environment
variable rather than by editing Go. A value that cannot be read stops the
boot with every other configuration problem.

What only code can say — the consent screen's scopes, say — goes in a
`Configure` hook. It runs after the environment is read and changes only the
fields it sets, so the secure defaults stay on unless you turn them off:

```go
&oauth2.Provider{
    Configure: func(cfg *oauth2.Config, c *app.ConfigContext) {
        cfg.Scopes = map[string]string{"orders:read": "See your orders"}
    },
}
```

The result is published as `*oauth2.Config`; read it with
`app.Lookup[*oauth2.Config](a)`. The tables below name each setting's field
and environment variable.

## Endpoints and identity

| Field | Variable | Default | |
|---|---|---|---|
| `RoutePrefix` | `OAUTH_ROUTE_PREFIX` | `/oauth` | Where the endpoints mount. The discovery document and the JWKS always stay at the root. |
| `Issuer` | `OAUTH_ISSUER` | `APP_URL` | The `iss` claim of every token. |
| `Audience` | `OAUTH_AUDIENCE` | empty | The `aud` claim of every token. |
| `LoginRoute` | `OAUTH_LOGIN_ROUTE` | `/login` | Where a signed-out visitor to the consent screen is sent. |

### One issuer per host

An application serving several hosts as separate authorization servers sets
`Provider.Issuer` rather than `Config.Issuer`. It names the issuer for each request,
or refuses the host:

```go
&oauth2.Provider{
    Issuer: func(r *http.Request) (string, bool) {
        tenant, ok := tenants.ByHost(r.Host)
        if !ok {
            return "", false
        }
        return "https://" + tenant.Host, true
    },
}
```

Tokens issued on a host carry its issuer, `Protect` accepts only tokens whose
issuer is the host's own, and the discovery document names that host's
endpoints. On a host the resolver refuses, every OAuth2 endpoint — the consent
screen included — answers 404.

## Keys

| Field | Variable | Default |
|---|---|---|
| `KeysPath` | `OAUTH_KEYS_PATH` | `./storage/oauth` |
| `KeyLength` | `OAUTH_KEY_LENGTH` | `2048` |

2048 is also the floor: a smaller key is refused both when generating and when
loading one generated elsewhere.

## Lifetimes

| Field | Variable | Default |
|---|---|---|
| `AccessTokenTTL` | `OAUTH_ACCESS_TOKEN_TTL` | `1h` |
| `RefreshTokenTTL` | `OAUTH_REFRESH_TOKEN_TTL` | `336h` (14 days) |
| `AuthCodeTTL` | `OAUTH_AUTH_CODE_TTL` | `60s` |
| `DeviceCodeTTL` | `OAUTH_DEVICE_CODE_TTL` | `600s` |
| `PersonalTokenTTL` | `OAUTH_PERSONAL_TOKEN_TTL` | `8760h` (a year) |

These are durations and need a unit. A bare number is rejected with a message
saying so rather than being guessed at as seconds.

## Security settings

### `RequirePKCE` (`OAUTH_REQUIRE_PKCE`) — default `true`

PKCE is required of every client, not only public ones. RFC 9700 recommends
it universally. A public client always requires it regardless of this setting,
because its client id is not a secret and PKCE is the only thing binding an
authorization code to the application that requested it.

### `RefreshRotation` (`OAUTH_REFRESH_ROTATION`) — default `true`

Each refresh spends the presented token and issues a new one. Presenting a
spent token revokes **everything** issued from the same authorization,
including the token the honest client is holding.

That is deliberate, not an over-reaction: one of the two holders is an
attacker and the server cannot tell which, so both are made to authenticate
again.

Turning rotation off leaves the refresh token valid indefinitely and is
meaningfully weaker. It exists for clients that genuinely cannot store a new
token.

### `ReuseGracePeriod` (`OAUTH_REUSE_GRACE_PERIOD`) — default `0s`

How long after its rotation a spent refresh token, presented again, is
answered rather than taken for theft — for a client that refreshes from two
workers at once, or crashes between receiving a new token and saving it
(RFC 9700 §4.14.2). At `0s` every second presentation is reuse and revokes
the family.

Within the period, a spent token gets a new access token and a new refresh
token only if it is the **immediate predecessor** of the family's live one:
the token it was rotated to must be unrevoked, unrotated and unexpired. Only
hashes are stored, so that successor can't be handed back; it is rotated to
the new refresh token instead, atomically, so the family still has exactly
one live refresh token. The scopes are the successor's.

Anything else is reuse, as at `0s`: a token presented after the period, one
two rotations back, or one whose family was revoked. A refresh token that was
revoked rather than spent is refused as revoked, whatever the period.

Any non-zero value measurably weakens reuse detection, because a stolen token
is usable for that long without triggering it. Keep it to seconds.

### `Revocation` (`OAUTH_REVOCATION`) — default `always`

How much work each authenticated request does to find out whether a token has
been revoked.

| Value | Cost | Consequence |
|---|---|---|
| `always` | One indexed read per request | Revoking takes effect immediately |
| `cached` | One read per cache TTL | Reopens a revocation window that long |
| `never` | None | Revoking does nothing until the token expires |

`always` is the cost of revocation meaning what it says. Choose
another only if you have decided that trade knowingly.

{{< callout type="info" >}}
`cached` is accepted but not implemented yet: it currently behaves exactly
like `always`, reading the row on every request.
{{< /callout >}}

### `ManagementRoutes` (`OAUTH_MANAGEMENT_ROUTES`) — default `true`

Mounts the page at `{route_prefix}/clients` where a signed-in user registers
and revokes their own clients. It lists only their own, so it needs no
administrator role. Turn it off if the application registers clients another
way or shows them in its own interface.

### `LoopbackLocalhost` (`OAUTH_LOOPBACK_LOCALHOST`) — default `false`

Accepts `http://localhost` redirect URIs as loopback ones, on any port. Off,
only `127.0.0.1` and `[::1]` are — see
[Redirect URIs](/docs/oauth2/clients#redirect-uris) for why, and when to turn
it on.

### `OAUTH_DEVICE_FLOW` — default `true`

`false` (`DisableDeviceFlow: true` in Go) unmounts `{route_prefix}/device/code` and `{route_prefix}/device` and
drops the device grant from the discovery document.

### `SkipConsentForFirstParty` (`OAUTH_SKIP_FIRST_PARTY_CONSENT`) — default `true`

A client marked `--first-party` is one your own application owns, so there is
nobody to ask.

## Scopes

A scope must be registered before a client can request it. One that is not
registered is refused with `invalid_scope` rather than quietly dropped —
silently dropping it would leave a client believing it has access it was never
granted.

Register them in the provider's `Configure` hook:

```go
&oauth2.Provider{
    Configure: func(cfg *oauth2.Config, c *app.ConfigContext) {
        cfg.Scopes = map[string]string{
            "orders:read":  "See your orders",
            "orders:write": "Place orders on your behalf",
            "profile":      "Read your profile",
        }
    },
}
```

or on the server, which suits scopes that come from somewhere other than
configuration:

```go
server.TokensCan(map[string]string{
    "reports:export": "Export your reports",
})
```

The description is what a user reads on the consent screen, so write it as a
sentence addressed to them.

### Default scopes

```env
OAUTH_DEFAULT_SCOPES="orders:read profile"   # or cfg.DefaultScopes in Go
```

What an authorization request asks for when it names no scope. Without it,
such a request gets the client's registered scopes, or none. A client limited
to particular scopes gets only the defaults it is allowed.

### The wildcard

`*` grants every registered scope, and **only a first-party client may request
it**. Passport allows any client to; a third-party application that can ask
for everything makes the consent screen a lie.

## CORS

| Field | Variable | Default |
|---|---|---|
| `CORSOrigins` | `OAUTH_CORS_ORIGINS` | empty |

A comma-separated list of origins allowed to call `/oauth/token` and
`/oauth/device/code` from a browser. Empty means none.

Credentials are never allowed on these endpoints: a browser-based client here
is a public client using PKCE, not one authenticating with a cookie.
`/oauth/introspect` gets no CORS at all, because RFC 7662 restricts it to
confidential clients and a browser is not one.

## Dynamic client registration

Off by default. Set it with the environment, or on `Config.Registration` in a
`Configure` hook:

| Field | Variable | Default | |
|---|---|---|---|
| `Registration.Enabled` | `OAUTH_REGISTRATION_ENABLED` | `false` | Mounts `{route_prefix}/register` and advertises it. |
| `Registration.Limit` | `OAUTH_REGISTRATION_LIMIT` | `20` | Registrations per client IP in each window. |
| `Registration.Window` | `OAUTH_REGISTRATION_WINDOW` | `1h` | |
| `Registration.MaxRedirectURIs` | `OAUTH_REGISTRATION_MAX_REDIRECT_URIS` | `5` | |
| `Registration.UnusedClientTTL` | `OAUTH_REGISTRATION_UNUSED_CLIENT_TTL` | `24h` | How long a registered client that was never used survives a purge. |
| `Registration.AllowConfidential` | `OAUTH_REGISTRATION_ALLOW_CONFIDENTIAL` | `false` | Lets a registrant ask for a client secret. |

[Clients](/docs/oauth2/clients#dynamic-registration) explains what the
endpoint accepts and why.

## Housekeeping

| Field | Variable | Default |
|---|---|---|
| `PruneAfterHours` | `OAUTH_PRUNE_AFTER_HOURS` | `168` (a week) |
| `TablePrefix` | `OAUTH_TABLE_PREFIX` | `oauth_` |

```bash
lemmego run oauth:purge --dry-run   # look first
lemmego run oauth:purge
```

Expired rows are not removed automatically. Run `oauth:purge` from cron, or
schedule it yourself — it is not wired into the queue, because many projects
turn the queue off and the server must not depend on it.

{{< callout type="warning" >}}
`table_prefix` is read at boot and cannot be changed after the tables exist
without migrating them. It is there for a project whose schema already has
something called `oauth_clients`.
{{< /callout >}}

## Next steps

- [Clients](/docs/oauth2/clients) — the five kinds and what each may do.
- [Tokens and keys](/docs/oauth2/tokens-and-keys) — rotation, JWKS and
  revocation.
