package event_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"lemmego.org/event"
	"lemmego.org/tasker"
)

type postPublished struct{ PostID, AuthorID uint64 }

type userDeleted struct{ UserID uint64 }

func setup() (*event.Listeners, context.Context) {
	l := event.New()
	return l, event.WithListeners(context.Background(), l)
}

// Listeners run in registration order and every one of them runs: two
// failures come back joined, the listener between them still ran, and a
// listener of another type heard nothing.
func TestEveryListenerRunsAndErrorsAreJoined(t *testing.T) {
	l, ctx := setup()
	var order []string
	first, second := errors.New("first failed"), errors.New("third failed")
	event.Listen(l, func(_ context.Context, e postPublished) error {
		order = append(order, "first")
		return first
	})
	event.Listen(l, func(_ context.Context, e postPublished) error {
		order = append(order, "second")
		if e.PostID != 7 {
			t.Errorf("the second listener got %+v", e)
		}
		return nil
	})
	event.Listen(l, func(_ context.Context, e postPublished) error {
		order = append(order, "third")
		return second
	})
	event.Listen(l, func(context.Context, userDeleted) error {
		order = append(order, "other type")
		return nil
	})

	err := event.Dispatch(ctx, postPublished{PostID: 7, AuthorID: 1})
	if !errors.Is(err, first) || !errors.Is(err, second) {
		t.Fatalf("err = %v, want both failures joined", err)
	}
	if got := strings.Join(order, ","); got != "first,second,third" {
		t.Fatalf("ran %s", got)
	}
}

// One failure comes back as it is, not wrapped in a join.
func TestASingleErrorIsReturnedAsItIs(t *testing.T) {
	l, ctx := setup()
	boom := errors.New("boom")
	event.Listen(l, func(context.Context, postPublished) error { return boom })
	event.Listen(l, func(context.Context, postPublished) error { return nil })
	if err := event.Dispatch(ctx, postPublished{}); err != boom {
		t.Fatalf("err = %v, want boom itself", err)
	}
}

// A panicking listener is recovered and reported as a *PanicError among the
// errors, and the listeners after it still run.
func TestAPanicIsAnError(t *testing.T) {
	l, ctx := setup()
	ran := false
	event.Listen(l, func(context.Context, postPublished) error { panic("listener exploded") })
	event.Listen(l, func(context.Context, postPublished) error { ran = true; return nil })
	err := event.Dispatch(ctx, postPublished{})
	var p *event.PanicError
	if !errors.As(err, &p) || p.Value != "listener exploded" || len(p.Stack) == 0 {
		t.Fatalf("err = %v, want a *PanicError with the value and a stack", err)
	}
	if !strings.Contains(err.Error(), "postPublished panicked: listener exploded") {
		t.Fatalf("message: %v", err)
	}
	if !ran {
		t.Fatal("the listener after the panic did not run")
	}
}

// StopOnError skips the listeners after the one that failed.
func TestStopOnError(t *testing.T) {
	l, ctx := setup()
	ran := false
	stop := errors.New("stop")
	event.Listen(l, func(context.Context, postPublished) error { return stop }).StopOnError()
	event.Listen(l, func(context.Context, postPublished) error { ran = true; return nil })
	if err := event.Dispatch(ctx, postPublished{}); err != stop {
		t.Fatalf("err = %v", err)
	}
	if ran {
		t.Fatal("a listener after a StopOnError failure ran")
	}
}

func TestNoListenersAndNoApplication(t *testing.T) {
	_, ctx := setup()
	if err := event.Dispatch(ctx, postPublished{}); err != nil {
		t.Fatalf("no listeners: %v", err)
	}
	if err := event.Dispatch(context.Background(), postPublished{}); !errors.Is(err, event.ErrNoListeners) {
		t.Fatalf("a context with no application: %v", err)
	}
}

type notification interface{ Name() string }

type sent struct{ To string }

func (sent) Name() string { return "sent" }

// DispatchValue reaches the listeners of the value's dynamic type.
func TestDispatchValueUsesTheDynamicType(t *testing.T) {
	l, ctx := setup()
	var got string
	event.Listen(l, func(_ context.Context, e sent) error { got = e.To; return nil })
	var n notification = sent{To: "ada"}
	if err := event.DispatchValue(ctx, n); err != nil {
		t.Fatal(err)
	}
	if got != "ada" {
		t.Fatalf("the listener got %q", got)
	}
}

func TestMuted(t *testing.T) {
	l, ctx := setup()
	ran := false
	event.Listen(l, func(context.Context, postPublished) error { ran = true; return nil })
	if err := event.Dispatch(event.Muted(ctx), postPublished{}); err != nil || ran {
		t.Fatalf("a muted dispatch ran a listener (err %v)", err)
	}
	if err := event.Dispatch(ctx, postPublished{}); err != nil || !ran {
		t.Fatalf("an unmuted dispatch did not (err %v)", err)
	}
}

// tx is a transaction that runs its after-commit callbacks when committed.
type tx struct{ callbacks []func(context.Context) error }

func (t *tx) AfterCommit(fn func(context.Context) error) error {
	t.callbacks = append(t.callbacks, fn)
	return nil
}

func (t *tx) commit(ctx context.Context) error {
	var errs []error
	for _, fn := range t.callbacks {
		errs = append(errs, fn(ctx))
	}
	return errors.Join(errs...)
}

// DispatchAfterCommit holds the event until the transaction commits, and a
// transaction that never commits never dispatches it.
func TestDispatchAfterCommit(t *testing.T) {
	l, ctx := setup()
	var got []uint64
	event.Listen(l, func(_ context.Context, e postPublished) error { got = append(got, e.PostID); return nil })

	committed, rolledBack := &tx{}, &tx{}
	if err := event.DispatchAfterCommit(committed, ctx, postPublished{PostID: 1}); err != nil {
		t.Fatal(err)
	}
	if err := event.DispatchAfterCommit(rolledBack, ctx, postPublished{PostID: 2}); err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatal("dispatched before the commit")
	}
	if err := committed.commit(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != 1 {
		t.Fatalf("after the commit the listener got %v, want [1]", got)
	}
}

type notifyFollowers struct {
	PostID uint64 `json:"post_id"`
}

func (*notifyFollowers) Handle(context.Context) error { return nil }

// A queued listener turns the event into a job and hands it to the queue;
// its type is registered when the listener is, its error is the enqueue's,
// and a nil job queues nothing.
func TestListenQueued(t *testing.T) {
	l, ctx := setup()
	event.ListenQueued(l, func(e postPublished) *notifyFollowers {
		if e.PostID == 0 {
			return nil
		}
		return &notifyFollowers{PostID: e.PostID}
	})
	if !tasker.Registered[*notifyFollowers]() {
		t.Fatal("the job type was not registered with the listener")
	}
	if err := event.Dispatch(ctx, postPublished{PostID: 3}); !errors.Is(err, event.ErrNoQueue) {
		t.Fatalf("without a queue: %v", err)
	}

	var queued []tasker.Job
	full := errors.New("the queue is full")
	var refuse bool
	l.UseQueue(func(_ context.Context, job tasker.Job) error {
		if refuse {
			return full
		}
		queued = append(queued, job)
		return nil
	})
	if err := event.Dispatch(ctx, postPublished{PostID: 3}); err != nil {
		t.Fatal(err)
	}
	if err := event.Dispatch(ctx, postPublished{}); err != nil {
		t.Fatal(err)
	}
	if len(queued) != 1 || queued[0].(*notifyFollowers).PostID != 3 {
		t.Fatalf("queued %+v", queued)
	}
	refuse = true
	if err := event.Dispatch(ctx, postPublished{PostID: 4}); err != full {
		t.Fatalf("an enqueue error: %v", err)
	}
}

// A listener added while dispatches run does not disturb them: each dispatch
// reads the table it started with. Run with -race.
func TestListeningWhileDispatching(t *testing.T) {
	l, ctx := setup()
	event.Listen(l, func(context.Context, postPublished) error { return nil })
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for range 200 {
				if err := event.Dispatch(ctx, postPublished{}); err != nil {
					t.Error(err)
					return
				}
			}
		})
	}
	for range 50 {
		event.Listen(l, func(context.Context, postPublished) error { return nil })
	}
	wg.Wait()
	if got := event.Count[postPublished](l); got != 51 {
		t.Fatalf("Count = %d, want 51", got)
	}
}

// Intercept sees every event first; returning true keeps it from the
// listeners, and the restore function takes it away.
func TestIntercept(t *testing.T) {
	l, ctx := setup()
	ran := false
	event.Listen(l, func(context.Context, postPublished) error { ran = true; return nil })
	var seen []any
	restore := l.Intercept(func(_ context.Context, e any) bool { seen = append(seen, e); return true })
	if err := event.Dispatch(ctx, postPublished{PostID: 1}); err != nil {
		t.Fatal(err)
	}
	if ran || len(seen) != 1 || seen[0].(postPublished).PostID != 1 {
		t.Fatalf("ran=%v seen=%v", ran, seen)
	}
	restore()
	if err := event.Dispatch(ctx, postPublished{}); err != nil || !ran {
		t.Fatalf("after restore the listener did not run (err %v)", err)
	}
}

// Dispatching allocates nothing: the table is read, not copied, the payload
// is passed to each listener as its own type, and nothing is boxed.
func TestDispatchAllocatesNothing(t *testing.T) {
	l, ctx := setup()
	for range 3 {
		event.Listen(l, func(context.Context, postPublished) error { return nil })
	}
	e := postPublished{PostID: 1, AuthorID: 2}
	if n := testing.AllocsPerRun(200, func() { _ = event.Dispatch(ctx, e) }); n != 0 {
		t.Fatalf("a dispatch to three listeners allocated %v times", n)
	}
	if n := testing.AllocsPerRun(200, func() { _ = event.Dispatch(ctx, userDeleted{UserID: 1}) }); n != 0 {
		t.Fatalf("a dispatch to no listener allocated %v times", n)
	}
}
