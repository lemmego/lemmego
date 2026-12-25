## When to use this skill

When announcing that something happened (a user registered, an order was
paid) so other code can react, or when listening for the framework's own
lifecycle events. Events are typed: there are no event names.

## The shape

An event is a plain struct in `internal/events`; a listener is a function of
it, registered in `internal/listeners.Register`, which the bundle calls
(`app.Bundle{Listeners: listeners.Register}`) before any provider runs:

    // internal/events
    type UserRegistered struct{ Name, Email string }

    // internal/listeners
    func Register(l *event.Listeners) {
        event.Listen(l, func(ctx context.Context, e events.UserRegistered) error {
            return audit.Record(ctx, "user.registered", e.Email)
        })
        event.ListenQueued(l, func(e events.UserRegistered) *jobs.SendWelcome {
            return &jobs.SendWelcome{Email: e.Email}
        })
    }

    // a handler
    if err := event.Dispatch(c, events.UserRegistered{Name: u.Name, Email: u.Email}); err != nil {
        return err
    }

A provider can listen too: `event.Listen(a, ...)` takes the
`*app.ProviderContext`, the `app.App` or the `*event.Listeners`.

## Errors come back, and every listener runs

Listeners run synchronously, in registration order, and **all of them run**.
`Dispatch` returns their errors joined (`errors.Is` finds each; one failure is
returned as itself). A panic is recovered as an `*event.PanicError` and the
rest still run. `.StopOnError()` on a listener skips those after it when it
fails. So handle the returned error — do not discard it the way the old
string emitter forced you to.

## Dispatch needs the application's context

`event.Dispatch(ctx, e)` finds the listeners through `ctx`: pass `c`, a job's
`ctx` or a command's. A `context.Background()` (a goroutine you started)
returns `event.ErrNoListeners`; use `app.ContextWithApp(ctx, a)`.

## Slow work goes on the queue

The request waits for every sync listener. Use `event.ListenQueued`, which
registers the job type and enqueues the job; its error is the enqueue's, a
nil job queues nothing, and without the queue provider it returns
`event.ErrNoQueue`. The job runs with the application's context, not the
request's transaction or user: put IDs in the job.

## Inside a transaction

    tx, _ := orm.TxFrom(ctx)
    err := event.DispatchAfterCommit(tx, ctx, events.OrderPaid{OrderID: id})

fires only after commit, never on rollback. `event.Muted(ctx)` silences
events (seeders).

## Events that reach the browser

An event type with `BroadcastOn() []broadcast.Channel` is also published to
those channels on every dispatch, after its listeners, with the broadcast
provider registered — and inside `orm.Transaction` only once it commits (no
`DispatchAfterCommit` needed for that part; the listeners still run at
dispatch). `BroadcastAs()` names it on the wire, `BroadcastWith()` picks the
payload. The publish error is joined with the listeners'. A module that acts
on a capability of any event type registers once with
`a.Events().OnType(func(t reflect.Type) func(ctx, any) error)`, asked once per
type and cached. See lemmego-broadcast.

## Lifecycle and module events

`app.ServerStartedEvent`, `app.ServerStoppingEvent` (release long-lived
connections there). `notify.Provider{Events: true}` delivers `notify.Sent`,
`notify.Failed`, `notify.Sending`. `observeevents.WatchEvent[E](a, recorder)`
shows an event in observe.

## String events are deprecated

`a.On(name, fn)`, `a.Dispatch`/`a.DispatchContext(ctx, name, payload)` and the
`app.ServerStopping`-style names still work in v0.8 and are removed in v0.9.
Do not write new code with them; move listeners to `event.Listen`.

## Testing

`ev := eventtest.Fake(a)` records instead of delivering;
`ev.AssertDispatched[events.UserRegistered](pred)`. See the testing skill.

## Check first

`search-docs` "Event System", `module-api` on `event`.
