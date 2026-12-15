# webhook

Outbound webhooks: send your application's events to URLs your users give
it, signed so the receiver can check they came from you.

It follows [Standard Webhooks](https://www.standardwebhooks.com): every
request carries `webhook-id`, `webhook-timestamp` and `webhook-signature`,
so receivers can verify with any Standard Webhooks library.

```go
secret, _ := webhook.NewSecret() // "whsec_…": show it to the user once, store it

sender := webhook.Sender{}
if err := sender.ValidateURL(endpoint); err != nil {
    // not https, or names a private address
}

result, err := sender.Send(ctx, endpoint, secret, webhook.Message{
    ID:   deliveryID, // the same on every retry, so receivers can de-duplicate
    Body: payload,    // JSON
})
if !result.OK() && result.Retryable {
    // try again later: no response, a timeout, 408, 429 or a 5xx
}
```

The package holds no state. Store endpoints and deliveries where your
application keeps its data, and retry from a queued job while the result
says `Retryable`.

## What it refuses

Endpoints are typed in by users, so a `Sender` will not reach loopback,
private, link-local (cloud metadata) or carrier-grade NAT addresses. The
check runs on the address actually dialled, after DNS, so a public name
that resolves to a private address is refused too. Redirects are not
followed, and no proxy from the environment is used. Plain `http` is
refused unless `AllowHTTP` is set.

`AllowPrivateNetworks` and `AllowHTTP` exist for tests and local
development.

## Receiving

```go
err := webhook.Verify(secret, r.Header, body, 0) // 0: five minutes' tolerance
```

A header may carry several space-separated signatures while a sender
rotates its secret; one matching is enough.
