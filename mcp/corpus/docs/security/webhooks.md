---
title: Webhooks
type: docs
prev: docs/security/outbound-requests
next: docs/security/audit-log
weight: 106
sidebar:
  open: true
---

A **webhook** is a request your application sends to somebody else's server
when something happens in it: a customer is created, an order ships, a post
gets a comment. Your user types in a URL — say
`https://hooks.example.com/orders` — and from then on, each time the event
happens, your application sends that URL a `POST` with a JSON body describing
it. It is how other systems hear about your events without asking every
minute.

Two things make this harder than an HTTP call. The receiver needs to know a
request really came from you and was not altered or replayed, so every
request carries a **signature**: a short code computed from the body and a
secret only you and that user share. And the URL was typed in by a stranger,
so it might point at your own internal network instead of the internet.

`lemmego.org/webhook` handles both. It signs requests the
[Standard Webhooks](https://www.standardwebhooks.com) way, so receivers can
check them with any Standard Webhooks library, and its `Sender` refuses to
reach private addresses. It keeps no state: you store the endpoints and the
deliveries in your own tables, and retry a failed delivery from a queued job.

## Install

```shell
go get lemmego.org/webhook
```

There is no provider to register. The package is a few functions and a
`Sender` value.

## Check the URL a user gives you

Call `ValidateURL` when the user saves an endpoint, so they see a mistake in
the form rather than in a failed delivery hours later:

```go
import (
    "errors"

    "lemmego.org/webhook"
)

var sender = webhook.Sender{}

func endpointError(rawURL string) string {
    err := sender.ValidateURL(rawURL)
    switch {
    case err == nil:
        return ""
    case errors.Is(err, webhook.ErrForbiddenAddress):
        return "That address is on a private network. Use a public URL."
    default: // webhook.ErrInvalidURL
        return "Enter a full https:// URL."
    }
}
```

`ValidateURL` accepts an absolute `https` URL whose host is not `localhost`
or a private IP address written out. It does not look the name up: a public
name that resolves to a private address passes here and is refused when
`Send` connects, because DNS can change between the two.

## Give the user a secret

Each endpoint gets its own signing secret. Make one with `NewSecret`, show it
to the user once so they can paste it into their receiver, and store it:

```go
secret, err := webhook.NewSecret() // "whsec_" followed by 24 random bytes in base64
if err != nil {
    return err
}
```

You need the secret itself to sign each delivery, so you can't store a hash
of it the way you would a password. Encrypt it before it goes into the
database, and decrypt it when you send:

```go
import "lemmego.org/encryption"

sealed, err := encryption.Encrypt([]byte(secret)) // store sealed, not secret

plain, err := encryption.Decrypt(sealed)          // when sending
secret := string(plain)
```

See [Encryption](/docs/security/encryption) for the key this uses.

## Send a message

Pass `Send` the endpoint, its secret and a `Message`:

```go
import (
    "context"
    "encoding/json"

    "lemmego.org/webhook"
)

func deliver(ctx context.Context, endpointURL, secret, deliveryID string) (webhook.Result, error) {
    body, err := json.Marshal(map[string]any{
        "id":   deliveryID,
        "type": "order.shipped",
        "data": map[string]any{"order_id": "ord_1042"},
    })
    if err != nil {
        return webhook.Result{}, err
    }
    return webhook.Sender{}.Send(ctx, endpointURL, secret, webhook.Message{
        ID:   deliveryID, // the same on every retry, so the receiver can ignore a repeat
        Body: body,
    })
}
```

`Send` makes one attempt: a `POST` with your body and these headers.

| Header | Value |
|---|---|
| `Content-Type` | `application/json` |
| `User-Agent` | `Lemmego-Webhook`, or `Sender.UserAgent` |
| `webhook-id` | `Message.ID` |
| `webhook-timestamp` | `Message.Timestamp` in Unix seconds; now, when you leave it zero |
| `webhook-signature` | `v1,` and the base64 HMAC-SHA256 of `id.timestamp.body` |

Keep `Message.ID` the same on every attempt at one delivery. The receiver
uses it to recognise a delivery it has already handled.

### Read the result

`Send` returns a `Result` for every attempt that got as far as the network:

| Field | Meaning |
|---|---|
| `StatusCode` | The receiver's status, or `0` when no response came back |
| `Response` | The first 1 KiB of the response body, to show the user why a receiver refused |
| `Duration` | How long the attempt took |
| `Retryable` | Whether a later attempt might succeed |

`result.OK()` is true for a `2xx`. `Retryable` is true when no response came
back, the attempt timed out, or the receiver answered `408`, `429` or a
`5xx`. Any other status is the receiver refusing the message, and sending it
again won't change that.

An error means the attempt could not be made or finished. A connection that
failed or timed out still comes with a `Result` whose `Retryable` is true. An
invalid URL, a bad secret, or `webhook.ErrForbiddenAddress` comes with a
`Result` that is not retryable.

### Sender options

The zero `Sender` is ready to use. Its fields change the defaults:

| Field | Default | Effect |
|---|---|---|
| `Timeout` | 10 seconds | Bounds one attempt, from connecting to the last byte |
| `AllowHTTP` | off | Permits plain `http` endpoints |
| `AllowPrivateNetworks` | off | Lets endpoints reach loopback and private addresses |
| `UserAgent` | `Lemmego-Webhook` | The `User-Agent` header |

Leave `AllowHTTP` and `AllowPrivateNetworks` off in production. Over plain
`http`, the payload and its signature cross the network readable.

## Retry from a queued job

Receivers go down, deploy, and rate-limit you. Send each delivery from a
[queued job](/docs/queue) rather than from the request that caused the
event, and let the queue try again while the `Result` says it is worth it.

The usual shape is two tables of your own: **endpoints** (the URL, the sealed
secret, which events it wants) and **deliveries** (one row per event per
endpoint, with the payload, a status and the last response). When the event
happens, insert a delivery row and dispatch a job carrying its id:

```go
package jobs

import (
    "context"
    "fmt"
    "time"

    "lemmego.org/tasker"
    "lemmego.org/tasker/queue"
    "lemmego.org/webhook"
)

type DeliverWebhook struct {
    DeliveryID string `json:"delivery_id"`
}

// Eight attempts, waiting about a minute after the first failure and
// doubling each time, up to six hours apart.
func (j *DeliverWebhook) MaxAttempts() int { return 8 }

func (j *DeliverWebhook) RetryBackoff() tasker.BackoffConfig {
    return tasker.BackoffConfig{Strategy: tasker.BackoffExponential, Base: time.Minute, MaxDelay: 6 * time.Hour}
}

func (j *DeliverWebhook) Handle(ctx context.Context) error {
    // findDelivery and saveAttempt are your own: they read and write your
    // deliveries table, and findDelivery decrypts the endpoint's secret.
    d, err := findDelivery(ctx, j.DeliveryID)
    if err != nil {
        return err
    }
    result, sendErr := webhook.Sender{}.Send(ctx, d.URL, d.Secret, webhook.Message{
        ID:   d.ID,
        Body: d.Payload,
    })
    switch {
    case result.OK():
        return saveAttempt(ctx, d, "succeeded", result, nil)
    case result.Retryable:
        if err := saveAttempt(ctx, d, "retrying", result, sendErr); err != nil {
            return err
        }
        // An error tells the queue to run this job again after the backoff.
        return fmt.Errorf("webhook delivery %s: retrying (status %d)", d.ID, result.StatusCode)
    default:
        // Refused, or not sendable at all: retrying won't help.
        return saveAttempt(ctx, d, "failed", result, sendErr)
    }
}

// Failed runs once the queue has used up every attempt.
func (j *DeliverWebhook) Failed(ctx context.Context, payload []byte, err error) error {
    return markDeliveryFailed(ctx, j.DeliveryID) // yours, too
}

func init() {
    queue.RegisterJob("*jobs.DeliverWebhook", func() tasker.Job { return &DeliverWebhook{} })
}
```

Dispatch it once the delivery row is saved, and after any transaction it was
saved in has committed, so the worker can find the row:

```go
queue.Dispatch(ctx, &jobs.DeliverWebhook{DeliveryID: delivery.ID})
```

`MaxAttempts` and `RetryBackoff` together make the job a
`tasker.ShouldRetryWithBackoff`. Without them, a job gets the queue's default
of three attempts, backing off from two seconds. `Failed` makes it a `tasker.ShouldFail`. The
[queue page](/docs/queue#retry--backoff) lists the other interfaces a job can
implement.

Return `nil` for a delivery you are giving up on. An error is the queue's
signal to try again, and a receiver answering `400` will answer `400` to
every attempt.

## Verify a webhook you receive

If your application receives webhooks from a Standard Webhooks sender —
another Lemmego application, or your own, in a test — check each one with
`Verify` before you act on it. Read the raw body first, since the signature
covers the exact bytes. Here `ordersSecret` returns the `whsec_` secret the
sender gave you, from your configuration:

```go
import (
    "io"

    "lemmego.org/app"
    "lemmego.org/webhook"
)

func ReceiveOrders(c app.Context) error {
    body, err := io.ReadAll(io.LimitReader(c.Request().Body, 1<<20))
    if err != nil {
        return c.BadRequest(err)
    }
    if err := webhook.Verify(ordersSecret(), c.Request().Header, body, 0); err != nil {
        return c.Unauthorized(err)
    }
    id := c.Request().Header.Get(webhook.HeaderID)
    // If you've already handled id, stop here. Otherwise decode body and act on it.
    _ = id
    return c.NoContent()
}
```

The last argument is how far the `webhook-timestamp` may be from your clock.
`0` means `webhook.DefaultTolerance`, five minutes. A request outside it is
refused, so an attacker who captured one can't replay it tomorrow.

| Error | Meaning |
|---|---|
| `webhook.ErrMissingHeaders` | One of `webhook-id`, `webhook-timestamp` or `webhook-signature` is missing |
| `webhook.ErrTimestamp` | The timestamp is unreadable, too old, or too far in the future |
| `webhook.ErrInvalidSignature` | No signature matches: the body or headers were changed, or it was signed with another secret |
| `webhook.ErrInvalidSecret` | The secret you passed is empty or not a `whsec_` secret |

A sender rotating its secret can put several space-separated signatures in
`webhook-signature`; `Verify` accepts the request if any one matches.

A sender's server never has your CSRF token, so exclude the receiving route
from [CSRF protection](/docs/security/csrf):

```go
middleware.VerifyCSRF(&middleware.CSRFOpts{ExcludePatterns: []string{"/api/.*", "/webhooks/.*"}})
```

To build a signature yourself — for a request in a test, say — call
`webhook.Sign(secret, id, timestamp, body)`. It returns the
`webhook-signature` header value.

## Private addresses

A user who can type in a URL can type in `http://169.254.169.254/`, the
address where cloud servers publish their own credentials, or the address of
your database's admin panel. If your server dutifully sent a request there
and showed the user the response, they would be reading your internal network
through it. This is called server-side request forgery.

`Sender` refuses, with `webhook.ErrForbiddenAddress`, to connect to:

- loopback addresses (`127.0.0.1`, `::1`) and `localhost`
- private networks (`10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`, `fc00::/7`)
- link-local addresses (`169.254.0.0/16`, `fe80::/10`), which include cloud metadata services
- carrier-grade NAT (`100.64.0.0/10`), multicast and unspecified addresses

The check runs on the address the connection actually dials, after DNS, so
`internal.example.com` pointing at `10.0.0.5` is refused too. Redirects are
not followed: a `3xx` comes back as the `Result`, not OK and not retryable.
`HTTP_PROXY` and the other proxy variables in the environment are ignored,
because a proxy would dial the private address on the sender's behalf.

### Local receivers in tests and development

A test receiver from `httptest.NewServer` listens on `http://127.0.0.1`, which
the default `Sender` refuses twice over. Turn both checks off for the test:

```go
import (
    "context"
    "io"
    "net/http"
    "net/http/httptest"
    "testing"

    "lemmego.org/webhook"
)

func TestDeliveryIsSigned(t *testing.T) {
    secret, _ := webhook.NewSecret()
    receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
        body, _ := io.ReadAll(r.Body)
        if err := webhook.Verify(secret, r.Header, body, 0); err != nil {
            w.WriteHeader(http.StatusUnauthorized)
            return
        }
        w.WriteHeader(http.StatusNoContent)
    }))
    defer receiver.Close()

    sender := webhook.Sender{AllowHTTP: true, AllowPrivateNetworks: true}
    result, err := sender.Send(context.Background(), receiver.URL, secret, webhook.Message{
        ID:   "msg_1",
        Body: []byte(`{"type":"ping"}`),
    })
    if err != nil || !result.OK() {
        t.Fatalf("delivery failed: status %d, err %v", result.StatusCode, err)
    }
}
```

In your application, build the `Sender` in one place and turn the two fields
on only from a setting that is off unless you set it, such as
`WEBHOOKS_ALLOW_LOCAL=true` in your development `.env`. A production
deployment that never sets it keeps the protection.

## Limits

- **Nothing is stored for you.** Endpoints, deliveries, retry state and a
  delivery history to show your users are your tables. The package sends one
  attempt and tells you how it went.
- **Every message is a `POST` of JSON**, signed with the one secret you pass.
- **An attempt is bounded by `Timeout`**, ten seconds by default. Only the
  first 1 KiB of the response is kept, and at most 64 KiB more is read.
- **A failing endpoint is not disabled for you.** If you want to stop sending
  to an endpoint after days of failures, count them in your deliveries table
  and switch it off yourself.

## Next steps

- [Queue & background jobs](/docs/queue) — running the delivery job, and
  watching retries on the dashboard.
- [Encryption](/docs/security/encryption) — sealing the secrets you store.
- [Audit log](/docs/security/audit-log) — recording who added or changed an
  endpoint.
