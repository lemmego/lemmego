---
title: Signed URLs
type: docs
prev: docs/security/csrf
next: docs/security/encryption
weight: 104
sidebar:
  open: true
---

Some links have to work for someone who is not signed in, and must not work
for anyone who merely guesses them: "verify your email address", "unsubscribe
from this list", "download your export". A **signed URL** solves this. When
you build the link, your application adds an expiry time and a
**signature** — a short code computed from the link and a secret key only your
server knows. When the link comes back, the server computes the code again. If
anybody changed the path, a query parameter or the expiry, the codes no longer
match and the request is refused.

The `signedurl` package does this with three functions: `Sign` to make a link,
`Middleware` to guard a route with it, and `Verify` to check one by hand.

## Choose a key

Signing needs a secret. Your project's `APP_KEY` is a good one — it is random,
already in `.env`, and never sent to a browser. Read it from the application
your code is running in: `c.Config().Key` in a handler, `a.Config().Key` where
you hold the `app.App`, and from any context that carries the application — a
request's `c.RequestContext()`, a job's or a command's:

```go
import (
    "context"

    "lemmego.org/app"
)

func signingKey(ctx context.Context) []byte {
    return []byte(app.ConfigFrom(ctx).Key)
}
```

Changing the key invalidates every link signed with the old one. An empty key
is refused: `Sign` and `Verify` return `signedurl.ErrNoSecret`, and the
middleware answers every request with 403, rather than accepting links anyone
could forge.

## Sign a link

Pass `Sign` the full URL, the key and when the link should stop working:

```go
import (
    "context"
    "net/url"
    "time"

    "lemmego.org/app"
    "lemmego.org/signedurl"
)

func unsubscribeLink(ctx context.Context, subscriberID string) (string, error) {
    base := app.ConfigFrom(ctx).URL
    link := base + "/newsletter/unsubscribe/" + url.PathEscape(subscriberID)
    return signedurl.Sign(link, signingKey(ctx), time.Now().Add(7*24*time.Hour))
}
```

The result is the same URL with two query parameters added:

```text
https://example.com/newsletter/unsubscribe/42?expires=1797000000&signature=3f9a…
```

Use an absolute URL when the link goes into an email. Query parameters you
include are kept and signed along with the path:

```go
signedurl.Sign(base+"/reports/"+reportID+"/download?format=csv", signingKey(ctx), time.Now().Add(15*time.Minute))
```

Signing a URL that already has `expires` or `signature` parameters replaces
them, so you can re-sign a link to extend it.

## Protect a route

Put `signedurl.Middleware` in front of the handler. It takes a function that
returns the key, not the key itself; read the key from the application your
routes are registered on:

```go
func Routes(a app.App) {
    key := func() []byte { return []byte(a.Config().Key) }
    a.Router().Get("/newsletter/unsubscribe/{id}", signedurl.Middleware(key), handlers.Unsubscribe)
}
```

A request whose link was altered, signed with another key, carries no
signature or has expired gets a **403**. By the time your handler runs, you
know the link is one your application issued and that it is still valid.

## Verify by hand

Call `signedurl.Verify` yourself when you want to answer an expired link
differently from a forged one — offering to send a fresh verification email,
say:

```go
func verifyEmail(c app.Context) error {
    err := signedurl.Verify(c.Request(), []byte(c.Config().Key), time.Now())
    switch {
    case errors.Is(err, signedurl.ErrExpired):
        return c.Redirect("/verify-email/resend")
    case err != nil:
        return c.Forbidden(err)
    }
    // The link is genuine: mark the address verified.
    return c.Redirect("/dashboard")
}
```

| Error | Meaning |
|---|---|
| `signedurl.ErrInvalid` | The link was changed, signed with another key, or has no signature |
| `signedurl.ErrExpired` | The link is intact but its expiry has passed |
| `signedurl.ErrNoSecret` | You passed an empty key |

## What the signature covers

The signature covers the **path** and **every query parameter**, in any order.
Change the subscriber id, add a parameter, or push `expires` forward, and the
link stops working.

It does **not** cover the scheme or host. A link signed for
`https://example.com` still verifies when it arrives as `http://example.com`
behind a proxy, or on another host your application serves. If a link must
only work on one host — one tenant's subdomain, for example — put that host
or the tenant's id in the path or a query parameter so the signature covers
it.

## Limits

- **A link can be used more than once until it expires.** The signature
  proves your application issued the link; it does not record that it has
  been used. For a one-off action, make the handler idempotent (verifying an
  already-verified address does nothing), or store a used marker and check it.
- **Anyone holding the link can use it.** That is the point of a link in an
  email, but keep expiries short for anything sensitive, such as a download of
  private data.
- **Expiry is checked to the second against the server's clock.** Keep your
  servers' clocks in sync.

## Next steps

- [Mail](/docs/mail/) — sending the link.
- [Routing](/docs/http/routing) — adding the route it points at.
- [Encryption](/docs/security/encryption) — when the value itself must stay
  secret, not just unaltered.
