---
title: Outbound requests
type: docs
prev: docs/security/encryption
next: docs/security/webhooks
weight: 106
sidebar:
  open: true
---

When your application fetches a URL one of your users typed — a webhook
endpoint, a link preview, an MCP server — that user chooses where your server
connects. Left alone, they can point it at your own network:
`http://127.0.0.1:6379`, a database on a private address, or
`http://169.254.169.254`, where cloud providers serve the instance's
credentials. This is server-side request forgery (SSRF).

`lemmego.org/netguard` keeps those requests on the public internet.

## A guarded client

```go
import "lemmego.org/netguard"

client := netguard.Client(netguard.Options{})

response, err := client.Get(userURL)
if errors.Is(err, netguard.ErrForbiddenAddress) {
    return c.SetStatus(422).JSON(app.M{"message": "That URL points to a private network."})
}
```

The client refuses loopback, private, link-local, multicast and reserved
addresses, including their IPv4-mapped IPv6 forms such as `::ffff:127.0.0.1`.
It checks the address it is about to **dial**, after DNS, so a hostname that
resolves to `127.0.0.1` is refused too, and so is a name whose DNS answer
changes between your check and the connection (a DNS rebind).

It also:

- ignores `HTTP_PROXY` and friends, since a proxy would connect to the private
  address on your behalf;
- follows a redirect only within the same host, at most five times, and checks
  each hop it dials.

## Check a URL as it is entered

Refuse a bad URL when the user saves it, before anything connects:

```go
if err := netguard.CheckURL(input.URL, netguard.Options{}); err != nil {
    return c.SetStatus(422).JSON(app.M{"message": "Enter a public https URL."})
}
```

`CheckURL` requires an absolute `https` URL with no credentials in it, and
refuses `localhost` and private addresses written out literally. It cannot see
what a name will resolve to later, so keep using the guarded client to connect.

## Options

| Option | Default | Use |
|---|---|---|
| `AllowHTTP` | `false` | Accept plain `http` URLs. |
| `AllowPrivateNetworks` | `false` | Turn the address check off, for tests and local development against `httptest` servers. |
| `DialTimeout` | 10s | Bounds connecting and the TLS handshake. |
| `ResponseHeaderTimeout` | none | Bounds the wait for response headers. |
| `Timeout` | none | Bounds each whole request, body included. Leave it unset for streamed responses and use the request's context instead. |

To use the check with a client of your own, set `netguard.Control` as your
`net.Dialer`'s `Control` function, or call `netguard.Check` on a resolved
`netip.Addr`.

## Next steps

- [Webhooks](/docs/security/webhooks) — the sender uses these same rules.
- [MCP tools](/docs/ai/mcp-tools) — connecting to MCP servers your users name.
