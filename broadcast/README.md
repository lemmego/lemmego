# lemmego/broadcast

Events, delivered to your clients over a live connection. Server-sent events
and WebSocket, behind one contract, over an in-process or a Redis bus.

Reach for it when something that happens on the server has to reach a browser
that is not asking: a notification badge, a live count, a job finishing.

## Register it

```go
// bootstrap/providers.go
bc := &provider.Provider{}
bc.Channel("private-post.{id}", func(c app.Context, p provider.Params) error {
    user, ok := auth.UserAs[*models.User](c)
    if !ok {
        return broadcast.ErrUnauthenticated
    }
    return policies.Post(c).ViewRealtime(user, p.Get("id"))
})

return []app.Provider{ …, bc }
```

`Channel` returns the provider, so you can chain as many as you have.

You get `private-user.{subject}` without configuring anything, so
`broadcast.UserChannel(id)` works out of the box — it is what `lemmego/notify`
publishes to.

## Publish an event

```go
err := broadcast.Publish(c, broadcast.Private("post", id), events.PostUpdated{ID: post.ID})
err := broadcast.PublishAs(c, broadcast.UserChannel("42"), "notification.created", map[string]any{"id": 7})
```

`Publish` finds the application's hub through the context (a resolver the
provider installs, so this package stays standard library only; a process-wide
fallback for a context with no application; `ErrNoBroadcaster` otherwise) and
sends the event under its type's name with its JSON as the payload. It sends
now — after the commit, never inside a transaction. `hub.Publish(ctx, ch,
event)` with `NewEvent` is still there for code holding a hub.

### Events that broadcast themselves

```go
func (e PostUpdated) BroadcastOn() []broadcast.Channel {
    return []broadcast.Channel{broadcast.Private("post", strconv.FormatUint(e.ID, 10))}
}

err := event.Dispatch(ctx, events.PostUpdated{ID: post.ID}) // listeners, then each channel
```

With the provider registered, an event type implementing `Broadcastable` is
published on every dispatch, after its listeners, its error joined with
theirs — and inside an ambient `orm.Transaction` once it commits, never on
rollback. `BroadcastAs() string` and `BroadcastWith() any` change the name and
the payload. Each channel's copy has its own id. Whether a type broadcasts is
decided once per type (`event.Listeners.OnType`).

### Presence channels

```go
p.Presence("presence-room.{id}", func(c app.Context, params provider.Params) (broadcast.Member, error) {
    user, ok := auth.UserAs[*models.User](c)
    if !ok {
        return broadcast.Member{}, broadcast.ErrUnauthenticated
    }
    return broadcast.Member{Info: map[string]string{"name": user.Name}}, nil
})
```

```tsx
const members = usePresence(`presence-room.${id}`, { joining: (m) => toast(m.id) });
```

A subscriber is told everybody here (`here`), then each member joining and
leaving; a member is a person, joining with their first connection and leaving
with their last, and nobody is told about themselves. A member with no ID is
the signed-in user. Members are kept in a `PresenceStore`: the in-process bus
for one process, the redis bus for several (one Lua script per change, Redis's
clock, connections renewed three times per `PresenceTTL`, a dead process's
members swept and announced). `hub.Presence().Members(ctx, ch)` lists them.

### Testing

```go
sent := broadcasttest.Fake(a)
sent.AssertBroadcast[events.PostUpdated](broadcast.Private("post", "1"))
sent.AssertNothingBroadcast()
```

And in the browser:

```tsx
useBroadcast(`private-user.${viewer.id}`, {
    "notification.created": () => refetchUnread(),
}, { onResync: refetchUnread });
```

`client/` holds the browser half: `broadcast.ts`, which imports nothing, plus a
React hook in `useBroadcast.ts` and a Vue composable in `useBroadcastVue.ts`
with the signature above. Both expose one `useBroadcast`, `usePresence` and
`useBroadcastState`, so a framework is a different import and not a different
call.

There is no npm package to install — a Go module carries Go code — so these are
copied into a project. `lemmego new` does it for you: the client ships in the
broadcast overlay for every frontend, and the hook or the composable is written
according to which one the project chose.

## Choosing a transport

Both transports pass the same conformance suite, so the choice is about your
deployment rather than your code.

| | `sse` | `ws` |
|---|---|---|
| client→server | no — reconnects to change channels | yes |
| liveness | a write succeeds into the kernel buffer long after the peer is gone | a ping is answered |
| dependencies | none | `coder/websocket` |
| browser connection cap | one of ~6 per origin on HTTP/1.1 | ~255 |

Every idle connection is written to once per heartbeat — a comment line on an
event stream, which never reaches a client handler, and a ping on a WebSocket —
every 15 seconds unless `BROADCAST_HEARTBEAT` (a duration with its unit, at
least `1s`) or `Config.Heartbeat` in code says otherwise; keep it under your
proxy's idle timeout. A WebSocket peer that has gone misses its pong and is
gone within one heartbeat. An event stream's client that closes its connection
leaves at once, but one that vanishes without closing — a laptop lid, a dropped
network — stays connected, and in its presence channels, until the kernel's
buffer fills or TCP gives up, which can be many minutes: prefer `ws` where
presence must be prompt.

Behind nginx or Caddy terminating HTTP/2, prefer `sse`: one goroutine instead
of two, no dependency, and the browser's own reconnect does half the work.

In a single binary with no proxy there is no HTTP/2, so an event stream
permanently occupies one of about six connections per origin *across every
tab* — use `ws` there.

The browser picks the transport, once, where the application boots:

```ts
import { configureBroadcast } from "./lib/broadcast";

configureBroadcast({ transport: "ws" });
```

Every `useBroadcast` after that uses it, and they share one connection. An
option passed to a single call still wins, and gets a connection of its own.

### If you wrap the response writer

If you wrap the `http.ResponseWriter` in middleware of your own, a WebSocket
upgrade needs `http.Hijacker` to survive the wrapper, and **a type assertion
traverses nothing**: an `Unwrap` method is not enough on its own, because the
WebSocket library asserts directly. Forward `Hijack` (and `Flush`, which an
event stream needs) from your wrapper, and add
`var _ http.Hijacker = (*yourWriter)(nil)` so the compiler holds you to it.
Without that, `ws` answers **501 Not Implemented** and `sse` may answer 500.

## Security

Both transports authenticate from a **cookie**, because neither a browser
`EventSource` nor a browser `WebSocket` can set an `Authorization` header.
That makes the origin check load-bearing, and the two protocols are not
equally exposed:

- **A WebSocket is not subject to CORS.** Any page can open one and the
  browser attaches your cookies unless `Origin` is checked. The `ws` transport
  keeps the library's own check, and this module gives you no way to turn it
  off.
- **An event stream *is* subject to CORS**, so it is same-origin by default
  and this module sends no CORS headers at all.

The allowlist is `provider.Settings.AllowedOrigins`, read from
`BROADCAST_ALLOWED_ORIGINS` (comma separated) and defaulting to the
application's `APP_URL`. It is never empty — an empty allowlist is the
difference between a private channel and a public one, so it fails the boot.
`*` says deliberately that any origin may connect. Set it in code with a
`Configure` hook:

```go
&provider.Provider{Configure: func(s *provider.Settings, c *app.ConfigContext) {
    s.AllowedOrigins = []string{"https://app.example.com"}
}}
```

Write entries as a URL (`https://app.example.com`) or as a bare host (`app.example.com`); a WebSocket
handshake is matched against the host, so the scheme is stripped before it
gets there.

Two differences between the transports, both stricter on the WebSocket side:

- `[]string{"*"}` is honoured for an event stream, and means **same-origin
  only** for a WebSocket. Forwarding it as a handshake pattern would let any
  origin on the internet open an authenticated socket.
- A glob (`*.example.com`) works for a WebSocket, where the library supports
  it, and not for an event stream, whose check is an exact comparison. Write
  the hosts out if you need both.

Authorization runs **before the protocol is established**, and again for any
channel added mid-connection. A refusal is an HTTP status, because a browser
gets almost nothing out of a connection that was accepted and then closed and
its reconnect logic cannot tell that from a flaky network — so
accept-then-close is a reconnect loop against an endpoint that will never
admit it.

Channel patterns match **segment by segment**, never as regular expressions.
An unanchored pattern in an authorization matcher *grants* access rather than
skipping a check, so `private-post.{id}` can match nothing but one segment
where `{id}` is.

## What it promises

**`Publish` means "accepted for delivery", never "delivered."** No API here
means delivered. Delivery is at-least-once, which is why `Event.ID` exists and
why the client deduplicates on it.

**There is no backlog, so `Last-Event-ID` is not honoured** — and the stream
does not emit `id:` at all, rather than inviting the browser to send a header
the server cannot answer. Every ready frame carries `resync: true` instead and
the client calls `onResync`, so your application re-fetches. That is also the
path a laptop waking from sleep needs.

**A slow client is closed, not buffered.** An unbounded queue is a memory leak
one slow client wide, and a dropped frame is an event nobody can know they
missed. A closed connection is something your client already handles.

**A lost bus subscription closes the connections on it.** An open stream
receiving nothing is the worst failure here, and it is indistinguishable from
a quiet channel unless something says so.

## Buses

The **in-process bus is the default**, and a single binary with no Redis is a
supported mode rather than a degraded one.

The **Redis bus** is for more than one replica: set `BROADCAST_BUS=redis`
and `BROADCAST_REDIS_PREFIX`, with `BROADCAST_REDIS_ADDR` (default the shared
`REDIS_*` connection), `BROADCAST_REDIS_PASSWORD`, `BROADCAST_REDIS_DB`
(default 2) and `BROADCAST_REDIS_POOL_SIZE`, or hand the provider a bus of
your own with `Bus` or `BusFor`, which override `BROADCAST_BUS`. It reads with `Receive` rather
than ranging over `Channel`, because `Channel` reconnects on its own and never
closes: events published while the connection was down are gone, and a
subscriber left open would receive nothing with no way to know. A
re-subscription is reported as a gap for the same reason.

`BROADCAST_REDIS_PREFIX` is required, because pub/sub ignores the selected database — two
applications sharing one Redis with no prefix deliver each other's events.

The bus never borrows your cache's Redis client. go-redis dedicates a
connection to each subscription for its lifetime and does not return it, so
the symptom of sharing one is your *cache* blocking on a read.

## Capacity planning

About **10,000 connections per process** is comfortable: ~16–24KB each for an
event stream, ~32–40KB for a WebSocket, one goroutine against two. The wall
arrives at Redis before it arrives at HTTP, which is why `PatternSubscribe` is
the default — one subscription per process, routed locally, rather than one
Redis connection per connected user.

Past that: a dedicated fleet of connection-holding processes, then sharded
channels so Redis carries O(shards) rather than O(users), then Redis Streams
with consumer groups, which also buys the backlog that would make resume real.

## Limitations

Arbitrary client→server application messages (v0 admits
three control commands; anything your application wants to *do* goes through
an HTTP route, which already has CSRF, validation and authorization) · a
message backlog and true resume · guaranteed delivery and acks (that is
`tasker`'s job, and a notification is already durable in Postgres) ·
per-event filtering beyond the channel · compression · long-polling · a lossy
per-channel mode, though `Frame.Seq` is already in the wire format for the day
there is one.
