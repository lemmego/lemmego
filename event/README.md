# event

Typed in-process events: the payload's type is the subscription.

```go
type UserRegistered struct{ Name, Email string } // internal/events

func Register(l *event.Listeners) { // internal/listeners, wired as app.Bundle{Listeners: listeners.Register}
	event.Listen(l, func(ctx context.Context, e events.UserRegistered) error {
		return audit.Record(ctx, "user.registered", e.Email)
	})
	event.ListenQueued(l, func(e events.UserRegistered) *jobs.SendWelcome {
		return &jobs.SendWelcome{Email: e.Email}
	})
}

if err := event.Dispatch(c, events.UserRegistered{Name: u.Name, Email: u.Email}); err != nil {
	return err
}
```

- Listeners run synchronously, in registration order, and **every one runs**.
  `Dispatch` returns their errors joined (`errors.Join`; one error is returned
  as itself). A panic is recovered as `*event.PanicError`. `StopOnError()`
  skips the listeners after a failing one.
- Each application owns a `*event.Listeners` (`a.Events()`); every context it
  hands out — a request's, a job's, a command's — carries it, so
  `Dispatch(ctx, e)` reaches the right application. A context without one
  gets `ErrNoListeners`.
- `ListenQueued` registers the job type and enqueues the job on the
  application's queue (`ErrNoQueue` without the queue provider).
- `DispatchAfterCommit(tx, ctx, e)` waits for a transaction's commit;
  `DispatchValue` dispatches by dynamic type; `Muted(ctx)` silences events.
  `TransactionFrom(ctx)` returns the ambient transaction (the ORM connector
  installs the resolver), for work that must wait for its commit.
- `l.OnType(fn)` registers an observer asked once per event type for a
  listener to run after that type's own — how the broadcast provider publishes
  every event with `BroadcastOn`. The answer is cached; a type nobody observes
  still dispatches with no allocation.
- Dispatch takes no lock and copies nothing: the table is copy-on-write
  behind an atomic pointer. A dispatch to three listeners is about 35 ns with
  no allocations; with no listener, about 10 ns.
- `event/eventtest`: `ev := eventtest.Fake(a)`, `ev.AssertDispatched[E](pred)`,
  `AssertDispatchedTimes`, `AssertNotDispatched`, `AssertNothingDispatched`,
  `Only[E]()` and `Except[E]()`.

The framework dispatches `app.ServerStartedEvent` and `app.ServerStoppingEvent`.
The v0.7 string events (`a.On`, `a.DispatchContext`) still work and are
deprecated; v0.9.0 removes them.
