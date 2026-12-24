---
title: Grants
type: docs
prev: docs/oauth2/clients
next: docs/oauth2/protecting-routes
weight: 154
sidebar:
  open: true
---

## Authorization code with PKCE

The flow for an application acting on behalf of a user.

### 1. Send the user to the authorization endpoint

The client generates a random `code_verifier`, derives its S256 challenge, and
redirects:

```text
GET /oauth/authorize
  ?response_type=code
  &client_id=Eg7w1IXAhqieDRJ5cHRY6A
  &redirect_uri=https://app.example.com/callback
  &scope=orders:read
  &state=<random, checked by the client on return>
  &code_challenge=E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM
  &code_challenge_method=S256
```

A signed-out visitor is redirected to `login_route` with a `redirect`
parameter, and with the page remembered under `auth.IntendedKey`, so a login
handler that ends with `auth.Intended` lands them back here afterwards.

A request with no `scope` asks for the client's registered scopes, or for
`default_scopes` when those are configured — which a server whose clients
never send a scope needs, or they receive nothing.

Only `S256` is accepted. RFC 7636 also defines `plain`, and makes it the
default when `code_challenge_method` is omitted — so an omitted method is
rejected rather than treated as "no PKCE requested".

### 2. The user approves

They see [the consent screen](/docs/oauth2/consent-screen) and approve or
refuse. Either way they are redirected back:

```text
https://app.example.com/callback?code=<code>&state=xyz&iss=https%3A%2F%2Fauth.example.com
https://app.example.com/callback?error=access_denied&state=xyz&iss=https%3A%2F%2Fauth.example.com
```

`iss` is RFC 9207's authorization server issuer identifier, the same value as
`issuer` in the discovery document. A client that talks to several
authorization servers checks it before sending the code anywhere, which is
what stops a mix-up attack.

{{< callout type="info" >}}
Errors discovered *before* `redirect_uri` is validated — an unknown
`client_id`, a redirect that matches nothing — are rendered as a page and not
redirected anywhere. Redirecting them would make the authorization endpoint an
open redirector, which is what RFC 6749 §4.1.2.1 is about.
{{< /callout >}}

### 3. Exchange the code

```bash
curl -u "$CLIENT_ID:$CLIENT_SECRET" \
  -d grant_type=authorization_code \
  -d code="$CODE" \
  -d redirect_uri=https://app.example.com/callback \
  -d code_verifier="$VERIFIER" \
  https://auth.example.com/oauth/token
```

```json
{
  "access_token": "eyJhbGciOiJSUzI1NiIsImtpZCI6...",
  "token_type": "Bearer",
  "expires_in": 3600,
  "refresh_token": "5Nc8TQ...",
  "scope": "orders:read"
}
```

A code is valid for 60 seconds and is single use.

### What the exchange checks

- The code has not been used. A second attempt is refused **and revokes
  everything issued from that code** — a replay means the code leaked, so the
  tokens from the first, apparently legitimate exchange are no longer
  trustworthy. RFC 6749 §4.1.2 requires the denial and recommends the
  revocation.
- The client redeeming it is the client it was issued to. Otherwise one
  application could redeem another's code.
- `redirect_uri` is the one bound to the code, so a code stolen through one
  redirect cannot be redeemed through another.
- The `code_verifier` derives to the stored challenge, compared in constant
  time.

{{< callout type="warning" >}}
The code is consumed *before* those checks, so a failed check still spends it.
That is intentional: an attacker holding a stolen code but not the verifier
gets one attempt, not an unlimited number of guesses.
{{< /callout >}}

## Refresh token

```bash
curl -u "$CLIENT_ID:$CLIENT_SECRET" \
  -d grant_type=refresh_token \
  -d refresh_token="$REFRESH_TOKEN" \
  https://auth.example.com/oauth/token
```

The presented token is spent and a new one returned. **Store the new one** —
the old one no longer works.

Presenting a spent token revokes every token from the same authorization,
including the successor the honest client holds. One of the two holders is an
attacker and the server cannot tell which, so both must authenticate again
(RFC 6819 §5.2.2.3).

Both refusals are `invalid_grant`, and the description tells them apart:

| The refresh token was | `error_description` |
|---|---|
| spent, and presented again | `this refresh token has already been used; every token from the same authorization has been revoked` |
| revoked without being spent — `RevokeAuthorization`, `RevokeClient`, or the family revocation after a reuse | `this refresh token has been revoked` |

A user disconnecting an application is the second, so it isn't reported as a
theft.

A client that refreshes from two workers at once presents the same token
twice. With [`reuse_grace_period`](/docs/oauth2/configuration/#reusegraceperiod-oauth_reuse_grace_period--default-0s)
set, the second presentation within that window gets a new pair instead of
revoking the grant, and the grant is left with one usable refresh token: the
one returned last.

Scopes may be narrowed on refresh and never widened:

```bash
-d scope="orders:read"     # narrower than granted: allowed
-d scope="orders:write"    # not granted originally: invalid_scope
```

## Client credentials

```bash
curl -u "$CLIENT_ID:$CLIENT_SECRET" \
  -d grant_type=client_credentials \
  -d scope="invoices:read" \
  https://auth.example.com/oauth/token
```

No user, so no refresh token. The token's `sub` is the client id, per RFC 9068
§2.2 — which is ambiguous on its own, so code asking "is there a user here?"
should use `Principal.IsClientCredentials()` rather than comparing claims.

## Device authorization

For a CLI, a TV app, or anything without a browser. An application with no
such clients can set `device_flow` to `false` (`DisableDeviceFlow` in Go),
which unmounts the device endpoints and drops them from the discovery
document.

### 1. The device asks for a code

```bash
curl -u "$CLIENT_ID:$CLIENT_SECRET" \
  -d scope="profile" \
  https://auth.example.com/oauth/device/code
```

```json
{
  "device_code": "GmRhmhcxhw...",
  "user_code": "BCDF-GHJK",
  "verification_uri": "https://auth.example.com/oauth/device",
  "verification_uri_complete": "https://auth.example.com/oauth/device?user_code=BCDF-GHJK",
  "expires_in": 600,
  "interval": 5
}
```

The device shows the code and the URI — or a QR code pointing at
`verification_uri_complete`, so the user types nothing.

The user code is eight characters from a twenty-character alphabet with no
vowels, so it cannot spell a word, and none of the pairs people confuse
reading aloud: no `O` against `0`, no `I` or `L` against `1`. It is
case-insensitive, and the dash is optional.

### 2. The user enters it

They visit the verification URI, type the code, and approve. Attempts are rate
limited per address — a user code carries about 35 bits, which is not enough
to survive unlimited guessing, and RFC 8628 §5.1 requires the limit for
exactly that reason.

### 3. The device polls

```bash
curl -u "$CLIENT_ID:$CLIENT_SECRET" \
  -d grant_type=urn:ietf:params:oauth:grant-type:device_code \
  -d device_code="$DEVICE_CODE" \
  https://auth.example.com/oauth/token
```

| Response | Meaning |
|---|---|
| `authorization_pending` | Keep waiting |
| `slow_down` | Polling too fast — add five seconds and continue |
| `access_denied` | The user refused |
| `expired_token` | Ten minutes passed; start again |
| a token | Done |

`slow_down` is enforced, not merely advised: polling early raises the stored
interval by five seconds, so a device that ignores the response finds the
window growing.

## Personal access tokens

Not an HTTP grant — there is no client to authenticate and no redirect to
follow. Issue one from your own settings page:

```go
response, token, err := server.IssuePersonalAccessToken(ctx, oauth2.PersonalAccessTokenRequest{
    UserID:   userID,
    Name:     "Claude Desktop",
    Scopes:   oauth2.ParseScopes("mcp"),
    TTL:      90 * 24 * time.Hour,             // zero is ttl.personal_token
    Resource: "https://acme.example.com/mcp",  // empty is the default audience
})
// response.AccessToken is shown to the user once
// token.ID is the jti, which is what revokes it later
```

Tokens are issued against the client whose id is
`oauth2.PersonalAccessClientID` (`personal-access-client`), which
`oauth:client --personal` creates; without it, issuing fails. `TTL` may
shorten the configured lifetime (a year by default) but never extend it. A
`Resource` goes through the same resolver as the authorize flow, under the
issuer on `ctx`, so the token's `aud` is that resource and only
`ProtectWith` with that `Audience` (or `VerifyFor`) accepts it. No refresh
token is issued. `CreatePersonalAccessToken(ctx, userID, name, scopes)` is the
same with the defaults.

The name is stored on the row so a user can recognise which token to revoke:

```go
tokens, err := server.PersonalAccessTokens(ctx, userID)     // live ones, newest first
err = server.RevokePersonalAccessToken(ctx, userID, tokenID) // ErrNotFound if not theirs
```

Each token's `LastUsedAt` is when it last authenticated a request, to within
five minutes, or `nil` if it never has — see
[When a token was last used](/docs/oauth2/tokens-and-keys#when-a-token-was-last-used).

## Connected applications

`Authorizations` lists the applications a user has granted access that still
hold a live access or refresh token — one entry per client, with the union of
the scopes, the audience, and when the grant started and runs out. Personal
access tokens are not included.

```go
grants, err := server.Authorizations(ctx, userID)
for _, g := range grants {
    fmt.Println(g.Client.Name, g.Scopes, g.Audience, g.ExpiresAt, g.LastUsedAt)
}

err = server.RevokeAuthorization(ctx, userID, clientID)
```

`RevokeAuthorization` revokes every access **and refresh** token the user
granted that client, so it cannot refresh its way back in; other users'
grants to it are untouched. Under an `IssuerResolver`, grants from every host
are listed; filter on `Audience` or `Client.Issuer` to show one host's.

`LastUsedAt` is the latest use of any access token from the grant, including
ones the application has since refreshed away, so it stays put while the
current access token is expired and the refresh token keeps the grant alive.
Use from an earlier grant the user disconnected doesn't count: an application
connected again starts at `nil`.

## Next steps

- [Protecting routes](/docs/oauth2/protecting-routes) — checking the token you
  just issued.
- [Tokens and keys](/docs/oauth2/tokens-and-keys) — what is inside one, and how
  it dies.
- [Consent screen](/docs/oauth2/consent-screen) — the screen the code flow goes
  through.
