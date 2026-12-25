## When to use this skill

When pushing events to a connected client over SSE or WebSocket, showing who
is on a page (presence), or when a private channel is letting the wrong person
in.

## Pick the transport deliberately — they are not equally exposed

Both authenticate from a **cookie**, because neither a browser `EventSource`
nor a browser `WebSocket` can set an `Authorization` header. That makes the
origin check load-bearing:

- **A WebSocket is not subject to CORS.** Any page can open one and the browser
  attaches your cookies unless `Origin` is checked. The `ws` transport keeps
  the library's own check and there is **no way to turn it off**.
- **An event stream *is* subject to CORS**, so it is same-origin by default and
  this module sends no CORS headers at all.

Default to SSE. Reach for the WebSocket when the client genuinely needs to send
frames, not merely because it sounds more capable.

## The origin allowlist is never empty

`provider.Settings.AllowedOrigins` comes from `BROADCAST_ALLOWED_ORIGINS`
(comma separated) and defaults to the application's `APP_URL`; a
`Configure` hook on the provider, `func(s *provider.Settings, c
*app.ConfigContext)`, sets it in code. An empty allowlist is the difference
between a private channel and a public one, so it **fails the boot**. The
redis bus is `BROADCAST_BUS=redis` and requires `BROADCAST_REDIS_PREFIX`.
Entries are a URL
(`https://app.example.com`) or a bare host (`app.example.com`) — a WebSocket
handshake matches on host, so the scheme is stripped before it gets there.

`[]string{"*"}` is honoured for an event stream and means same-origin; it is
stricter on the WebSocket side. Do not reach for `*` to make a local setup
work — name the host.

## Private channels

A channel named with the `private-` prefix is authorized by a rule on the
provider, which gets a real `app.Context` (auth, session, container):

    p.Channel("private-post.{id}", func(c app.Context, params provider.Params) error {
        user, ok := auth.UserAs[*models.User](c)
        if !ok {
            return broadcast.ErrUnauthenticated
        }
        return policies.Post(c).ViewRealtime(user, params.Get("id"))
    })

`private-user.{subject}` (the signed-in user's own) is installed for you. A
name no rule matches is refused like "not yours". A hub built by hand takes a
`broadcast.Authorizer`; `DenyAll()` is its zero value. Authorisation runs on **subscribe**, not
on publish, so a long-lived connection keeps whatever it was granted — revoke
by closing the connection, not by changing a permission row.

On the client, `useBroadcastState()` (React and Vue) reports the shared
connection's state — `connecting`, `open`, `closed` — to every component that
asks, which `ConnectOptions.onStateChange` does only for the component that
opened it. A request naming no channel is a 400 (`ErrNoChannels`).

## Publishing

    err := broadcast.Publish(c, broadcast.Private("post", id), events.PostUpdated{ID: post.ID})
    err := broadcast.PublishAs(c, "demo", "demo.message", app.M{"text": "hi"})

`Publish` finds the hub from the context (a request's `c`, a job's, `a.Ctx()`
in a test — never `context.Background()`, which gives `ErrNoBroadcaster`) and
sends the event under its type's name with its JSON as the payload. It sends
**now**: call it after the commit, never inside a transaction.

**Prefer an event that broadcasts itself.** Give a typed event
`BroadcastOn() []broadcast.Channel` and `event.Dispatch` runs its listeners,
then publishes it to those channels — inside `orm.Transaction` only once it
commits, and never on rollback. `BroadcastAs() string` fixes the wire name
(do this: the frontend switches on it, and a Go rename must not break it);
`BroadcastWith() any` sends a smaller payload. Each channel gets its own event
id. Do not also call `Publish` for the same event.

Keep the payload small: `MaxEventBytes` is 64 KB and `MaxChannelBytes` is 190, and an oversized
event is `ErrBadEvent` rather than a truncated frame.

An event is a **signal, not a data transfer**. Send "order 41 changed" and let
the client refetch; sending the whole order means every schema change is also a
wire-format change, and the client that renders from the event diverges from
the one that renders from the API.

## Presence channels

`presence-…` channels (`broadcast.Presence("room", id)`) say who is on them:

    p.Presence("presence-room.{id}", func(c app.Context, params provider.Params) (broadcast.Member, error) {
        user, ok := auth.UserAs[*models.User](c)
        if !ok {
            return broadcast.Member{}, broadcast.ErrUnauthenticated
        }
        return broadcast.Member{Info: app.M{"name": user.Name}}, nil // ID: the signed-in user
    })

`Info` goes to everybody on the channel — nothing private in it. A member is a
person, not a connection: two tabs join once and leave with the last. The
client: `usePresence(channel, { here, joining, leaving })` returns the live
list (React and Vue); `here` repeats after every reconnection, so replace
rather than merge; a connection is never told about itself.
`hub.Presence().Members(ctx, ch)` lists them server-side. Members live in the
bus: in-process for one instance, Redis (atomic scripts, renewed connections,
a dead replica swept within ~`PresenceTTL`, default 60s) for several. A custom
bus needs `Config.Presence`, or a `Presence` rule fails the boot. Presence is
for "who is here", not for storing state: anything durable belongs in a table.

## Testing

    sent := broadcasttest.Fake(a)
    sent.AssertBroadcast[events.PostUpdated](broadcast.Private("post", "1"), func(e events.PostUpdated) bool { return e.Title == "x" })
    sent.AssertNothingBroadcast() // AssertNotBroadcast[E], AssertBroadcastTimes[E]

It records every publish (facade, self-broadcasting events after the commit,
notify's broadcast channel, `hub.Publish`) instead of delivering it; `""` as
the channel matches any.

## Buses

`NewMemoryBus()` is in-process: correct for one instance, wrong the moment
there are two, because a client connected to instance A never sees an event
published on instance B. Use the Redis bus for more than one process.
`ErrBusUnavailable` is what a degraded bus reports.

## What it does not do

Do not design around these: arbitrary client-to-server
application messages, a message backlog or true resume, guaranteed delivery and
acks, per-event filtering beyond the channel, compression, long-polling.

Two of those have homes elsewhere. Anything the client wants to *do* goes
through an HTTP route, which already has CSRF, validation and authorization.
Guaranteed delivery is `tasker`'s job, and an in-app notification is already
durable in Postgres.

A heartbeat every 15 seconds (`BROADCAST_HEARTBEAT`, a duration with its unit)
keeps intermediaries from closing an idle stream. It finds a dead WebSocket
within one heartbeat, because a ping is answered; it cannot find a dead event
stream, whose writes land in the kernel's buffer, so an SSE client that vanished
without closing stays in its presence channels until TCP gives up. Use `ws`
where presence must be prompt, and do not write a second heartbeat.

## Check first

`search-docs` section `broadcast`, `module-api` on `broadcast`.
