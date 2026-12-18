# lemmego/pay

Provider-neutral checkout and subscription state for Lemmego applications.
Stripe returns a hosted checkout URL; Paddle returns a Paddle.js client handoff.
Webhook signatures and delivery retry behavior stay with each gateway.

```go
import (
    "lemmego.org/pay"
    "lemmego.org/pay/stripe"
)

// app.Lazy builds the provider in the configure phase, where the environment
// can be read and a missing key is reported with every other problem.
app.Lazy(func(c *app.ConfigContext) app.Provider {
    env := c.Env()
    return &pay.Provider{
        Gateway: stripe.New(stripe.Config{SecretKey: env.Require("STRIPE_SECRET_KEY")}),
        Store:   func(a app.App) pay.Store { return billing.NewStore(a) },
        Secrets: []string{env.Require("STRIPE_WEBHOOK_SECRET")},
    }
}),

r.Post("/webhooks/stripe", pay.WebhookHandler())
```

`pay.From(ctx)` returns the `*pay.Billing` of the application a context
belongs to — a request's, a job's, apptest's `a.Ctx()`.

## Gateways

Stripe:

```go
import "lemmego.org/pay/stripe"

gateway := stripe.New(stripe.Config{SecretKey: stripeKey})
```

Paddle:

```go
import "lemmego.org/pay/paddle"

// env is c.Env() inside the app.Lazy builder above.
gateway := paddle.New(paddle.Config{
    APIKey:   env.Require("PADDLE_API_KEY"),
    Secrets:  []string{env.Require("PADDLE_WEBHOOK_SECRET")},
    LiveMode: env.Bool("PADDLE_LIVE_MODE", false),
})
```

Paddle uses catalog prices for both recurring and one-time purchases. Its
`Checkout` returns a `ClientCheckout` payload for Paddle.js; Stripe returns a
hosted URL. Set `CheckoutRequest.Quantity` for multi-unit purchases; omitted
quantities default to one. Paddle trials are configured on the price. Paddle does not support
per-checkout cancel URLs or idempotency keys, so those requests return
`pay.ErrUnsupported` instead of silently ignoring the options. The Paddle
customer portal uses the exit destination configured in Paddle.

The shared webhook handler reads the signature header exposed by the gateway.
Paddle signature keys can be configured on `paddle.Config` or supplied through
`pay.Provider.Secrets`. Paddle rejects invalid signatures with an HTTP 200
acknowledgement after recording a warning, because Paddle retries non-2xx
responses; storage failures remain 500 so Paddle retries them.

## Changing a subscription price

Price changes are an optional gateway capability; they are not part of
`pay.Gateway`, so processors that cannot safely update a subscription do not
claim that they can. The Paddle and Stripe adapters implement this capability.
Use the billing facade and handle `pay.ErrUnsupported`:

```go
err := billing.ChangeSubscriptionPrice(ctx, pay.SubscriptionPriceChange{
    SubscriptionID: subscription.ID,
    CurrentPriceID: subscription.PriceID,
    TargetPriceID:  targetPrice.ID,
    BillingMode:    pay.ChangeProratedImmediately,
})
```

The current price is required as a stale-state check. Gateways must preserve
other subscription items and reject missing or ambiguous current items. Use
`ChangeWithoutBilling` for a trial change where the customer must not be
charged yet. A successful provider response is not proof that the local plan
changed: update entitlements from the signed subscription webhook.

## Three mistakes to avoid

The expensive mistakes in billing are not in the API calls — they are in what
your application believes afterwards, which is what most of this page is
about.

**1. Entitlement comes from the webhook, never from the redirect.** A browser
returning to a success URL proves only that a browser was sent there: the
person can close the tab, the redirect can be lost, and the URL can be visited
again tomorrow by anyone who remembers it. The webhook is signed, retried
until acknowledged, and is the only thing `Handle` will write from.

**2. A delivery arrives more than once, and out of order.** Gateways retry
deliveries and do not promise ordering. So `Store.Seen`
deduplicates on the event id, and `Store.Apply` has to let an older event lose
against a newer one — **as a condition on the write, not a read followed by a
write.** A read-then-write guard has a window exactly wide enough to lose the
newer event.

**3. A signature is checked over the exact bytes received**, with the
timestamp inside the MAC and a tolerance around it. Without the tolerance a
captured signature is valid forever; without the raw bytes the check passes
only by luck, since decoding and re-encoding the same JSON changes the
signature.

## Install

```bash
go get lemmego.org/pay
```

**With no `Gateway`, every paid path refuses with `ErrNoGateway` and the rest
of the application runs.** That default matters for a development boot and for
tests: an application whose home page will not render without Stripe
credentials is one nobody can contribute to.

`Store` is a function, not a value, because the provider list is built before
the container exists and a store needs a connection.

`Livemode` is derived from the gateway when unset, which is strictly better
than configuring it: a flag that can disagree with the key in use eventually
does, and the failure is a test-mode event granting a real subscription.

## Money is an integer, always

```go
type Money struct {
    Amount   int64  // in the currency's smallest unit
    Currency string
}
```

Never a float. A `float64` holds `0.1` as
`0.1000000000000000055511151231257827`, and a sum of a few thousand
subscription amounts drifts by enough to show the wrong figure — which for a
badge calling itself *verified* is the whole value gone.

**`Factor(currency)` is not a nicety.** Stripe reports a ¥5,000 subscription
as `5000`, not `500000`, so dividing by 100 gives ¥50 — wrong by two orders of
magnitude, in the direction that makes a Japanese founder's revenue look like
a rounding error. Zero-decimal and three-decimal currencies are both handled.

```go
m.Major()            // whole units, truncated
m.Add(other)         // refuses mixed currency: ErrMixedCurrency
m.Sub(other)         // floors at zero
m.Mul(n)
m.DivRound(n)        // rounds half away from zero
m.Percent(17.5)
```

There is **no exchange rate in this module and there should not be**: a rate is
a time-varying external fact, and a revenue figure that silently depends on
one is not verifiable by the person reading it.

## Subscription status

```go
s.Status.Entitling()   // active, trialing — may they use the feature?
s.Status.Earning()     // active, past_due — does this count as revenue?
```

They differ on `past_due`. Somebody whose card has just failed is still a
paying customer for the purposes of a revenue figure, and is better nudged
than cut off mid-sentence — but entitlement is the stricter question, so it
says no.

```go
s.MonthlyRevenue()   // normalised to a month, discounts and quantity applied
s.EntitledUntil()    // the period end
```

## Grace period

```go
const pay.GracePeriod = 48 * time.Hour
```

A missed renewal webhook — a deploy during a delivery, a 500 from your own
handler — should cost two days of grace, not revoke a paying customer's
access. Read entitlement through it:

```go
func (u *User) ProActive() bool {
    if !u.IsPro {
        return false
    }
    if u.ProUntil == nil {
        return true
    }
    return time.Now().UTC().Before(u.ProUntil.Add(pay.GracePeriod))
}
```

The inverse mistake is worse: granting Pro forever because no webhook ever
arrived to take it away.

## The webhook

```go
r.Post("/webhooks/stripe", pay.WebhookHandler())
```

| Outcome | Status | Why |
|---|---|---|
| Verified and applied | 200 | |
| Already seen | 200 | A retry must do nothing, and must not be retried again |
| Event this app ignores | 200 | Acknowledged, not an error |
| Bad signature | **400 for Stripe; 200 for Paddle** | Paddle retries every non-2xx; a bad signature cannot recover on retry |
| Store failed | **500** | So the gateway retries. Never acknowledge a write that did not happen |
| Test-mode event in live mode | refused | A free subscription otherwise |

Exempt the route from CSRF, and write the reason next to the exemption — the
request is signed, which is a stronger check than a CSRF token, and payment
providers cannot send one.

`MaxWebhookBody` caps the body at 1 MiB.

## `Store` is yours to implement

```go
type Store interface {
    Seen(ctx Context, event *Event) (first bool, err error)
    Apply(ctx Context, event *Event) error
}
```

`Seen` is **a unique index on the event id and nothing cleverer**.

`Apply` is one statement. In Postgres:

```sql
INSERT INTO subscriptions (…, event_at) VALUES (…)
ON CONFLICT (id) DO UPDATE SET …, event_at = excluded.event_at
WHERE excluded.event_at >= subscriptions.event_at
```

The `WHERE` on the `DO UPDATE` is the whole point: it is the guard, applied by
the database, with no window.

## Verified revenue is a separate interface

```go
type RevenueReader interface { … }
type Authorizer   interface { … }   // the OAuth pair
```

`RevenueReader` is **not** part of `Gateway`. Charging a customer and reading
somebody's books are different authorisations with different blast radii, so
your application can be able to do the first without being able to do the
second.

```go
revenue := paystripe.NewRevenue(gateway, clientID, clientSecret)
url, err := revenue.AuthorizeURL(state, redirectURI)   // read_only; state required
account, err := revenue.Exchange(ctx, code)            // stores only the account id
total, err := pay.Total(ctx, revenue, account, time.Now())
```

Connect is asked for `read_only` and **the returned scope is checked**, not
assumed. No access token is stored — only the account id.

`MaxAccountSubscriptions` caps a listing at 10,000 so one large account cannot
be an unbounded loop.

### Bands, not figures

```go
band, ok := pay.BandFor(total.Monthly)
```

The ladder is coarse at the bottom and open at the top, because the
interesting distinction for a reader is the order of magnitude — and **a
ladder fine enough to separate $4,900 from $5,100 is a ladder that reveals the
figure it was meant to hide.** Somebody's exact MRR plus a public plan price
is their customer count.

`ok` is false for a currency the dollar ladder does not cover, and for no
revenue at all. **Do not treat that as the bottom band**: "no revenue
verified" and "under $100" are different claims, and only one of them is about
money. An account billing in an uncovered currency is verified and shown
*without* a band — fewer claims, all of them true.

If you publish a leaderboard, order by band and then by who verified first,
never by amount. Ordering within a band publishes an ordering finer than the
band.

## Stripe driver

`pay/stripe` is `net/http` and no SDK. `APIVersion` is pinned
(`2024-06-20`), `Livemode()` is read off the key prefix, checkout sends an
idempotency key, and an API error carries its status and reports whether it is
retryable.

## Testing without a network

```go
import "lemmego.org/pay/paytest"

gateway := paytest.New("whsec_test")
payload := gateway.Event("evt_1", "customer.subscription.updated", now, sub, "user_42")
signature := gateway.Sign(payload, now)

err := billing.Handle(ctx, payload, signature)
```

`paytest.Gateway` **verifies with the same code the real driver uses**, so a
test that passes against the fake is a test of the real signature scheme. It
records `Checkouts()` and `Portals()` so you can assert on what would have
been sent. `paytest.Reader` implements `RevenueReader` and `Authorizer`.

## Limitations

No refunds, invoices, metered usage, tax, one-off charges, a cancel flow of
our own, or any local copy of a price. Each is either the gateway's hosted
page doing a better job than we would, or a Stripe endpoint whose presence
here would make the interface Stripe-shaped — at which point it is no longer
an abstraction, just a longer way to spell the SDK.

Read the price from the gateway rather than mirroring it in an env var. Two
copies of a price disagree eventually, and the one your checkout uses is not
the one your pricing page shows.

## Testing the module

```bash
go test ./...
GOWORK=off go test ./...   # as a published module
```

Notable cases: a retried delivery is applied once, an older event does not
overwrite a newer one, a forged delivery is refused, a test-mode event is
refused in live mode, a failed store is **not** acknowledged, and with no
gateway everything refuses and nothing panics.
