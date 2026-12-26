---
title: Broadcasting
type: docs
prev: docs/notifications/
next: docs/filesystem/
weight: 130
sidebar:
  open: true
---

`lemmego/broadcast` pushes events to connected clients over a live connection.
Use it for anything the browser should learn about without asking: an unread
badge, a new message, a job that has finished.

Server-sent events and WebSocket sit behind one contract, so the transport is
a configuration choice rather than a rewrite.

## Install

```shell
go get lemmego.org/broadcast
```

```go
&provider.Provider{}
```

The provider reads its settings, `provider.Settings`, from `BROADCAST_*` once,
before anything starts:

| Env variable | Field | Default |
|---|---|---|
| `BROADCAST_ALLOWED_ORIGINS` | `AllowedOrigins` | `APP_URL` |
| `BROADCAST_BUS` | `Bus` | `memory` (or `redis`) |
| `BROADCAST_HEARTBEAT` | `Heartbeat` | `15s`; at least `1s` |
| `BROADCAST_REDIS_ADDR` | `Redis.Addr` | the shared `REDIS_HOST:REDIS_PORT` |
| `BROADCAST_REDIS_PASSWORD` | `Redis.Password` | the shared `REDIS_PASSWORD` |
| `BROADCAST_REDIS_DB` | `Redis.DB` | `2` |
| `BROADCAST_REDIS_PREFIX` | `Redis.Prefix` | empty; required with the redis bus |
| `BROADCAST_REDIS_POOL_SIZE` | `Redis.PoolSize` | the bus's default |

The allowlist is never empty: with nothing set it is your application's own
`APP_URL` — see [Origins](#origins). To decide in code, give the provider a
`Configure` hook; it runs after the environment is read:

```go
&provider.Provider{
    Configure: func(s *provider.Settings, c *app.ConfigContext) {
        s.AllowedOrigins = []string{"https://example.com", "https://admin.example.com"}
    },
}
```

## Publish an event

```go
type PostUpdated struct {
    ID    uint64 `json:"id"`
    Title string `json:"title"`
}

err := broadcast.Publish(c, broadcast.Private("post", id), events.PostUpdated{ID: post.ID, Title: post.Title})
```

`broadcast.Publish` finds the hub through the context, so pass the context you
were given — a request's `c`, a job's or a command's, `a.Ctx()` in a test. The
event goes out under its type's name, here `PostUpdated`, with its JSON as the
payload. For an event that has no type of its own, name it:

```go
err := broadcast.PublishAs(c, broadcast.UserChannel("42"), "notification.created", map[string]any{"id": 7})
```

With no broadcast provider in the application, both return
`broadcast.ErrNoBroadcaster`. The hub itself is still there for code that
holds one — `hub.Publish(ctx, channel, event)` with an event built by
`broadcast.NewEvent`.

The channel `private-user.{subject}` is installed for you, so
`broadcast.UserChannel(id)` works with no configuration. It is the channel
[`lemmego/notify`](/docs/notifications/) publishes to.

{{< callout type="warning" >}}
**`Publish` sends when it is called.** Call it after the transaction that
caused it commits: inside, a browser told to refetch finds nothing, and a
rollback leaves somebody told about something that never happened. An event
that broadcasts itself, below, waits for the commit on its own.
{{< /callout >}}

## Events that broadcast themselves

Give an [event](/docs/core-concepts/event-system/) a `BroadcastOn` method and
dispatching it is enough — its listeners run, then it is published to each
channel it names:

```go
// internal/events
type PostUpdated struct {
    ID    uint64 `json:"id"`
    Title string `json:"title"`
}

func (e PostUpdated) BroadcastOn() []broadcast.Channel {
    return []broadcast.Channel{broadcast.Private("post", strconv.FormatUint(e.ID, 10))}
}

// a handler
err := orm.Transaction(c, func(ctx context.Context) error {
    if _, err := orm.Model[models.Post]().Update(ctx, &post); err != nil {
        return err
    }
    return event.Dispatch(ctx, events.PostUpdated{ID: post.ID, Title: post.Title})
})
```

Dispatched inside an `orm.Transaction`, the publish waits for the commit, and
a rollback publishes nothing; the listeners still run when the event is
dispatched. Outside a transaction it is published at once. Either way an error
from the publish comes back from `event.Dispatch` (or from the commit) with
the listeners' errors.

Two optional methods change what is sent:

| Method | Default | Use it to |
|---|---|---|
| `BroadcastAs() string` | the type's name, `PostUpdated` | keep the name the frontend switches on stable across a rename |
| `BroadcastWith() any` | the event itself, as JSON | send an identifier, or fewer fields |

Each channel gets its own copy with its own id, so a client subscribed to two
of them receives both. Whether a type broadcasts is decided once per type, so
events without `BroadcastOn` cost nothing extra.

## Subscribe from the browser

```tsx
useBroadcast(`private-user.${viewer.id}`, {
    "notification.created": () => refetchUnread(),
}, { onResync: refetchUnread });
```

### Showing whether the connection is live

Sometimes you'll want a "live" dot, or a banner while the page is
reconnecting. `useBroadcastState` gives any component the state of the tab's
shared connection — `"connecting"`, `"open"` or `"closed"` — and re-renders
it when that changes:

```tsx
import { useBroadcastState } from "@/lib/useBroadcast";

function LiveBadge() {
    const state = useBroadcastState();
    return <span className={state === "open" ? "live" : "offline"}>{state}</span>;
}
```

In Vue the composable of the same name returns a `Ref<ConnectionState>`, so
read `state.value` in script and `state` in the template.

It reports the connection, not one channel, and it is `"closed"` until some
component's `useBroadcast` opens the connection. Pass the same `prefix` or
`transport` options you gave `useBroadcast` if you overrode them there, so
both name the same connection.

Use it rather than the `onStateChange` option. Every component that calls
`useBroadcastState` hears the state, but `onStateChange` only reaches the
component whose `useBroadcast` happened to open the shared connection.

{{< callout type="info" >}}
`lemmego new` copies the client into `resources/js/lib/`. If your copy of
`useBroadcast.ts` does not export `useBroadcastState` or `usePresence`, replace it with
`broadcast/client/useBroadcast.ts` (React) or `useBroadcastVue.ts` (Vue) from
the `lemmego.org` module, and `broadcast.ts` beside it.
{{< /callout >}}

## Authorize a private channel

Register a pattern with a callback that decides whether this request may
subscribe:

```go
(&provider.Provider{}).
Channel("private-post.{id}", func(c app.Context, p provider.Params) error {
    user, ok := auth.UserAs[*models.User](c)
    if !ok {
        return broadcast.ErrUnauthenticated
    }
    return policies.Post(c).ViewRealtime(user, p.Get("id"))
})
```

The callback runs **before the connection is established**, and again for any
channel added during the connection's life. A refusal is returned as an HTTP
status, so the client sees a failed request rather than a connection that
opens and immediately closes — which a browser cannot distinguish from a
flaky network, and retries forever.

Patterns match segment by segment. They are not regular expressions, so a
pattern cannot accidentally match more than it names.

A connection that is granted some of its channels opens with those, and the
rest are reported to the client as refused. These are the statuses a
connection gets when it is not opened at all:

| Status | When |
|---|---|
| `400` | the connection names no channel (`broadcast.ErrNoChannels`) |
| `401` | every channel was refused, and a callback returned `broadcast.ErrUnauthenticated` |
| `403` | the `Origin` is not allowed, or every channel was refused |
| `429`, with `Retry-After: 5` | too many channels on one connection, or the process is at its connection limit |
| `503`, with `Retry-After: 1` | the application is shutting down |
| `500` | a callback returned any other error, such as a failed database read |

## Presence channels

A presence channel is a private channel that also knows who is on it: a
"who's viewing" list, the people in a room, the agents on a queue. Name it
`presence-…` — `broadcast.Presence("room", id)` builds one — and register who
may join and who they are:

```go
p := &provider.Provider{}
p.Presence("presence-room.{id}", func(c app.Context, params provider.Params) (broadcast.Member, error) {
    user, ok := auth.UserAs[*models.User](c)
    if !ok {
        return broadcast.Member{}, broadcast.ErrUnauthenticated
    }
    if !policies.Room(c).CanJoin(user, params.Get("id")) {
        return broadcast.Member{}, broadcast.ErrForbidden
    }
    return broadcast.Member{Info: map[string]string{"name": user.Name, "avatar": user.AvatarURL}}, nil
})
```

The callback decides as a `Channel` rule does, and returns the member every
subscriber sees: an `ID` — the signed-in user's when you leave it empty — and
`Info`, which travels to everybody on the channel, so keep it to what they may
see.

On the server, `hub.Presence().Members(ctx, channel)` lists who is there
without subscribing.

### In the browser

```tsx
import { usePresence } from "@/lib/useBroadcast";

function Viewers({ room }: { room: string }) {
    const members = usePresence(`presence-room.${room}`, {
        joining: (m) => toast(`${(m.info as { name: string }).name} joined`),
    });
    return <ul>{members.map((m) => <li key={m.id}>{(m.info as { name: string }).name}</li>)}</ul>;
}
```

`usePresence(channel, handlers?, events?)` returns everybody on the channel,
you included, kept current; in Vue it returns a `Ref<Member[]>`. The handlers:

| Handler | Called with | When |
|---|---|---|
| `here` | every member | on subscribing, and again after every reconnection — replace your list, do not merge |
| `joining` | one member | somebody's first connection arrives |
| `leaving` | one member | somebody's last connection goes |

Without the hooks, `connection.subscribe(channel, handlers, { here, joining, leaving })`
does the same, and `connection.members(channel)` returns the current list.

A member is a person, not a connection: two tabs, or a laptop and a phone,
are one member, who joins with the first connection and leaves with the last.
You are never told about yourself joining or leaving.

### Across processes

Members are kept where the bus is. The in-process bus keeps them for one
process. The redis bus keeps them in Redis, so every replica sees the same
list: each change is one atomic script, so two replicas never both announce a
member, and each replica renews its own connections. A replica that stops
without a goodbye — a crash, a lost network — has its members removed, and
their leaving announced by a replica still running, within about
`PresenceTTL` and a third (60 seconds by default; `redisbus.Config.PresenceTTL`).
A bus of your own needs `broadcast.Config.Presence`, a `PresenceStore`; a
`Presence` rule with neither fails the boot.

A client that closes its connection — a closed tab, a navigation — leaves at
once on either transport. One that vanishes without closing — a laptop lid, a
dropped network — is different. A WebSocket's heartbeat ping goes unanswered and
the member leaves within one heartbeat. An event stream's heartbeat is a write
into the kernel's buffer, which succeeds whether or not anybody is there, so
the member stays until TCP gives up on the connection, which can be many
minutes. Where presence must be prompt, use `ws`.

## Testing

`broadcasttest.Fake(a)` records what an application publishes instead of
delivering it:

```go
sent := broadcasttest.Fake(a)
a.Put("/posts/1").JSON(in).Send().AssertStatus(200)
sent.AssertBroadcast[events.PostUpdated](broadcast.Private("post", "1"), func(e events.PostUpdated) bool {
    return e.Title == "Renamed"
})
sent.AssertNothingBroadcast() // or AssertNotBroadcast[E], AssertBroadcastTimes[E]
```

It records `broadcast.Publish`, `PublishAs`, events that broadcast themselves
(when the transaction commits, never when it rolls back), the notify broadcast
channel and the hub's own `Publish`. An empty channel matches any channel. See
[Testing](/docs/testing#broadcasts).

## Choosing a transport

| | `sse` | `ws` |
|---|---|---|
| Client → server messages | no — reconnects to change channels | yes |
| Liveness detection | a write can succeed long after the peer is gone | a ping is answered |
| Dependencies | none | `coder/websocket` |
| Browser connection cap | one of ~6 per origin on HTTP/1.1 | ~255 |

Every idle connection is written to once per heartbeat — a comment line on an
event stream, which never reaches your handlers, and a ping on a WebSocket — so
that a proxy does not close it for being idle. The default, 15 seconds, sits
under the 60 seconds nginx and the usual load balancers allow; set
`BROADCAST_HEARTBEAT` (a duration with its unit) when yours allows less, or
`broadcast.Config.Heartbeat` on the provider in code, which wins. A stream that
ends — its client leaving, the server shutting down — is logged at debug level
only.

**Use `sse`** when a proxy such as nginx or Caddy terminates HTTP/2 in front
of your application. It costs one goroutine instead of two, adds no
dependency, and the browser's own reconnect handles most failures.

**Use `ws`** when you serve HTTP/1.1 directly — a single binary with no proxy.
Without HTTP/2 multiplexing, an event stream permanently occupies one of the
browser's ~6 connections per origin, shared across every open tab.

## Origins

Both transports authenticate from a **cookie**, because neither a browser
`EventSource` nor a browser `WebSocket` can set an `Authorization` header.
That makes the origin check the control that protects them, and the two
protocols are not equally exposed:

- **A WebSocket is not subject to CORS.** Any page can open one and the
  browser will attach your cookies unless `Origin` is checked. The `ws`
  transport always checks it; there is no way to turn it off.
- **An event stream is subject to CORS**, so it is same-origin by default.
  This module sends no CORS headers.

{{< callout type="warning" >}}
An empty allowlist is the difference between a private channel and a public
one, so it is a boot error rather than a permissive default. Unset, it is your
`APP_URL`; set `BROADCAST_ALLOWED_ORIGINS` to name others, comma separated, or
`*` to say deliberately that any origin may connect.

Entries may be a full URL (`https://example.com`) or a bare host
(`example.com`). A WebSocket handshake is matched against the host, so the
scheme is stripped before the comparison.
{{< /callout >}}

Two rules differ between the transports, and the WebSocket side is stricter in
both:

| Value | `sse` | `ws` |
|---|---|---|
| `[]string{"*"}` | any origin | **same-origin only** |
| `*.example.com` | not matched — the check is an exact comparison | matched |

Write hosts out in full if you need the same configuration to behave
identically on both.

## Delivery guarantees

**`Publish` means "accepted for delivery", not "delivered".** Delivery is
at-least-once, so every event carries `Event.ID` and the client deduplicates
on it.

**There is no backlog.** `Last-Event-ID` is not honoured, and the stream does
not emit `id:` at all rather than inviting the browser to send a header the
server cannot act on. Instead, every ready frame carries `resync: true` and
the client's `onResync` callback fires, so your application re-fetches current
state over HTTP. This is also the path a laptop waking from sleep needs.

**A slow client is disconnected rather than buffered.** An unbounded queue
would be a memory leak one slow client wide, and silently dropping frames
would leave a client wrong with no way to find out. A closed connection is
something the client already handles.

**A lost bus subscription closes the connections that depend on it**, because
an open stream that will never receive anything is otherwise
indistinguishable from a quiet one.

## Buses

The **in-process bus** is the default. A single binary with no Redis is a
supported configuration.

The **Redis bus** is for running more than one replica. Select it with the
environment:

```env
BROADCAST_BUS=redis
BROADCAST_REDIS_PREFIX=myapp
```

or build one yourself and hand it to the provider, which overrides
`BROADCAST_BUS`:

```go
bus, err := redisbus.New(redisbus.Config{
    Addr:   "127.0.0.1:6379",
    Prefix: "myapp",
})
if err != nil {
    return err
}

&provider.Provider{Bus: bus}
```

`Config` also takes `Client` (an existing `goredis.UniversalClient`),
`Username`, `Password`, `DB`, `PoolSize`, `Mode` and `Logger`. Use `BusFor`
instead of `Bus` when the bus needs something from the container that is not
available where providers are declared.

Two requirements:

- **`Prefix` is required.** Redis pub/sub ignores the selected database, so
  two applications sharing one Redis without a prefix deliver each other's
  events.
- **Give it its own client.** Do not pass the one your cache uses. go-redis
  dedicates a connection to each subscription for its lifetime, so sharing
  shows up as the *cache* blocking on reads.

## Capacity planning

About **10,000 connections per process** is comfortable: 16–24KB each for an
event stream, 32–40KB for a WebSocket.

Redis becomes the constraint before HTTP does, which is why
`PatternSubscribe` is the default — one Redis subscription per process with
routing done locally, rather than one Redis connection per connected user.

Beyond that, in order: a dedicated fleet of connection-holding processes;
sharded channels, so Redis carries O(shards) rather than O(users); then Redis
Streams with consumer groups, which also provides the backlog that would make
true resume possible.

## Limitations

Arbitrary client-to-server application messages (the
protocol admits three control commands; anything your application *does*
should go through an HTTP route, which already has CSRF, validation and
authorization) · a message backlog and true resume · guaranteed delivery and
acknowledgements · per-event filtering finer than the channel · compression ·
long-polling.

## Next steps

- [Notifications](/docs/notifications/) — the module that publishes here.
- [Deployment](/docs/deployment/#reverse-proxy) — proxy settings a live
  connection needs.
