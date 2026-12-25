---
title: Event System
type: docs
prev: docs/core-concepts/dependency-injection
next: docs/http/
weight: 27
sidebar:
  open: true
---

Sometimes something happens in one part of your application and two unrelated
parts care. A user signs up, and you want to send a welcome email *and* add
them to a mailing list. You could call both from the sign-up handler, but then
the handler has to know about every consequence, and it grows every time you
add one.

An **event system** inverts that. The handler announces what happened — "a
user registered" — and anything interested listens. The announcer does not
know who is listening, and you add a new consequence without touching the
handler.

In Lemmego an **event** is a plain Go struct, and a **listener** is a function
that takes one. The struct's type is the subscription: a listener of
`UserRegistered` hears every `UserRegistered` you dispatch, and the compiler
checks both ends.

```go
type UserRegistered struct{ Name, Email string }           // the event

event.Listen(l, func(ctx context.Context, e events.UserRegistered) error {
    return newsletter.Subscribe(ctx, e.Email)               // a listener
})

err := event.Dispatch(c, events.UserRegistered{Name: u.Name, Email: u.Email})
```

## Where events and listeners live

A new project has two packages for them:

- `internal/events` holds the event structs, one per thing that happened.
- `internal/listeners` has a `Register` function that adds every listener.
  The bundle in `bootstrap/app.go` calls it before any provider runs:

```go
// bootstrap/app.go
return app.Bundle{
    // …
    Listeners: listeners.Register,
}
```

```go
// internal/listeners/listeners.go
package listeners

import (
    "context"

    "example.com/app/internal/events"
    "lemmego.org/event"
)

func Register(l *event.Listeners) {
    event.Listen(l, func(ctx context.Context, e events.UserRegistered) error {
        return audit.Record(ctx, "user.registered", e.Email)
    })
}
```

A provider can add listeners too, from `Provide`: `event.Listen(a, …)` takes
the provider's context, the application, or the `*event.Listeners` itself.

## Dispatching an event

Call `event.Dispatch` with the context you were given — a handler's `c`, a
job's `ctx`, a command's — and the event:

```go
func register(c app.Context) error {
    // … create the user …
    if err := event.Dispatch(c, events.UserRegistered{Name: user.Name, Email: user.Email}); err != nil {
        return err
    }
    return c.JSON(user)
}
```

The context tells `Dispatch` which application's listeners to run, so two
applications in one process — two tests running side by side — never hear each
other's events. A context that carries no application, such as a
`context.Background()` a goroutine started with, gets `event.ErrNoListeners`;
derive one with `app.ContextWithApp(ctx, a)`.

## Listener order and errors

Listeners of an event run **one after another, on the dispatching
goroutine**, in the order you registered them, and **every one of them runs**.
`Dispatch` returns their errors joined with `errors.Join`, so you can test for
any of them with `errors.Is`; with one failure you get that error itself, and
with none, `nil`.

A listener that panics doesn't take the request down: the panic is recovered
and returned among the errors as an `*event.PanicError`, which carries the
value and the stack, and the listeners after it still run.

If a listener's failure should stop the ones registered after it, mark it:

```go
event.Listen(l, checkQuota).StopOnError()
```

{{< callout type="warning" >}}
The request waits for every listener. Keep listeners short — if the work is
slow, or should be retried when it fails, queue it.
{{< /callout >}}

## Queued listeners

`event.ListenQueued` turns the event into a [job](/docs/queue) and puts it on
the queue, so the work runs on a worker and is retried there:

```go
event.ListenQueued(l, func(e events.UserRegistered) *jobs.SendWelcomeEmail {
    return &jobs.SendWelcomeEmail{Email: e.Email}
})
```

The job type is registered when the listener is. The listener's error is the
queue's — a job that could not be queued — and returning `nil` queues
nothing. The job runs on a worker with the application's context (its
configuration, its default database connection), not the request's, so put
everything the job needs in its fields. An application without the queue
provider gets `event.ErrNoQueue` from a queued listener.

## After a transaction commits

An event announced inside a transaction should not fire if the transaction
rolls back. `event.DispatchAfterCommit` holds it until the commit:

```go
err := orm.Transaction(c, func(ctx context.Context) error {
    // … write the order …
    tx, _ := orm.TxFrom(ctx)
    return event.DispatchAfterCommit(tx, ctx, events.OrderPlaced{OrderID: order.ID})
})
```

The listeners' errors are the transaction's after-commit errors: by then the
data is committed.

## Events that reach the browser

An event with a `BroadcastOn() []broadcast.Channel` method is also published
to those channels whenever it is dispatched, after its listeners — and, when it
is dispatched inside an `orm.Transaction`, only once that commits:

```go
func (e PostUpdated) BroadcastOn() []broadcast.Channel {
    return []broadcast.Channel{broadcast.Private("post", strconv.FormatUint(e.ID, 10))}
}
```

The broadcast provider registers this once for every event type that has the
method; see [Broadcasting](/docs/broadcast/#events-that-broadcast-themselves).

## Silencing events

A seeder or an import that writes many records may not want their events to
fire. Dispatch with a muted context:

```go
ctx = event.Muted(ctx)
```

## Lifecycle events

The framework dispatches these structs from package `app`:

| Event | When it fires |
|---|---|
| `app.ServerStartedEvent` | After the HTTP server starts listening |
| `app.ServerStoppingEvent` | When a shutdown signal arrives, before the server stops accepting requests |

`ServerStoppingEvent` is the moment to let go of long-lived connections, such
as server-sent event streams, which would otherwise hold the shutdown open.
Its listeners run on the signal-handling goroutine, so release connections
there; don't drain queues.

```go
event.Listen(a, func(ctx context.Context, _ app.ServerStoppingEvent) error {
    hub.CloseAll()
    return nil
})
```

## Events from other modules

Some modules dispatch events of their own. With `notify.Provider{Events: true}`,
`notify.Sending`, `notify.Sent` and `notify.Failed` reach your listeners;
[cache events](/docs/cache/events) work the same way. To see events in the
[observe](/docs/observe/) dashboard, watch them by type:
`observeevents.WatchEvent[events.UserRegistered](a, recorder)`.

## Testing

`eventtest.Fake(a)` records the events a test dispatches instead of running
their listeners:

```go
ev := eventtest.Fake(a)
a.Post("/api/register").JSON(in).Send().AssertStatus(200)
ev.AssertDispatched[events.UserRegistered](func(e events.UserRegistered) bool {
    return e.Email == "ada@example.com"
})
```

See [Testing](/docs/testing) for the other assertions, and for faking only
some event types.

## String events

Earlier releases named events with strings — `a.On("user.registered", fn)`
and `a.DispatchContext(ctx, "user.registered", payload)`, with an `any`
payload and errors that were logged rather than returned. They still work and
are deprecated; the next release removes them. The
[upgrade notes](/docs/appendix/upgrading#framework-v080--events-are-typed-and-string-events-are-deprecated)
show how to move a listener across.

## Next steps

- [Queue](/docs/queue) — for work that must not run on the caller's goroutine.
- [Testing](/docs/testing) — fakes for events, jobs, mail and notifications.
- [The HTTP layer](/docs/http/) — the pipeline a request travels once boot is
  done.
