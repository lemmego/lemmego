package event_test

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"lemmego.org/event"
)

type observedA struct{ N int }
type observedB struct{}

// An observer is asked once per event type, its listener runs after the
// type's own, its error is joined with theirs, and a muted context, a
// failing StopOnError listener or an intercepting fake keeps it from
// running; DispatchValue reaches it as Dispatch does.
func TestOnTypeIsAskedOncePerTypeAndRunsAfterTheListeners(t *testing.T) {
	l := event.New()
	ctx := event.WithListeners(context.Background(), l)
	var order []string
	asked := map[reflect.Type]int{}
	l.OnType(func(t reflect.Type) func(context.Context, any) error {
		asked[t]++
		if t != reflect.TypeFor[observedA]() {
			return nil
		}
		return func(_ context.Context, e any) error {
			order = append(order, "observer")
			if e.(observedA).N < 0 {
				return errors.New("observer failed")
			}
			return nil
		}
	})
	event.Listen(l, func(_ context.Context, e observedA) error {
		order = append(order, "listener")
		if e.N == 2 {
			return errors.New("listener failed")
		}
		return nil
	})

	for range 3 {
		if err := event.Dispatch(ctx, observedA{N: 1}); err != nil {
			t.Fatal(err)
		}
		if err := event.Dispatch(ctx, observedB{}); err != nil {
			t.Fatal(err)
		}
	}
	if asked[reflect.TypeFor[observedA]()] != 1 || asked[reflect.TypeFor[observedB]()] != 1 {
		t.Fatalf("observer asked %v; want once per type", asked)
	}
	if got := strings.Join(order, ","); got != "listener,observer,listener,observer,listener,observer" {
		t.Fatalf("ran %s", got)
	}

	order = nil
	err := event.Dispatch(ctx, observedA{N: 2})
	if err == nil || !strings.Contains(err.Error(), "listener failed") || strings.Join(order, ",") != "listener,observer" {
		t.Fatalf("a failing listener: %v, ran %v; want its error and the observer still run", err, order)
	}
	order = nil
	if err := event.DispatchValue(ctx, any(observedA{N: -1})); err == nil || !strings.Contains(err.Error(), "observer failed") || strings.Join(order, ",") != "listener,observer" {
		t.Fatalf("DispatchValue: %v, ran %v", err, order)
	}

	order = nil
	if err := event.Dispatch(event.Muted(ctx), observedA{N: 1}); err != nil || len(order) != 0 {
		t.Fatalf("a muted dispatch ran %v (%v)", order, err)
	}
	restore := l.Intercept(func(context.Context, any) bool { return true })
	if err := event.Dispatch(ctx, observedA{N: 1}); err != nil || len(order) != 0 {
		t.Fatalf("an intercepted dispatch ran %v (%v)", order, err)
	}
	restore()

	l2 := event.New()
	event.Listen(l2, func(context.Context, observedA) error { return errors.New("stop") }).StopOnError()
	l2.OnType(func(reflect.Type) func(context.Context, any) error {
		return func(context.Context, any) error { order = append(order, "observer"); return nil }
	})
	if err := event.DispatchTo(l2, nil, observedA{}); err == nil || len(order) != 0 {
		t.Fatalf("a failing StopOnError listener let the observer run: %v", order)
	}
}

// A type nobody listens to or observes costs no allocation, observers
// registered or not.
func TestDispatchWithOnlyAnUninterestedObserverDoesNotAllocate(t *testing.T) {
	l := event.New()
	l.OnType(func(reflect.Type) func(context.Context, any) error { return nil })
	ctx := event.WithListeners(context.Background(), l)
	_ = event.Dispatch(ctx, observedB{})
	if n := testing.AllocsPerRun(100, func() { _ = event.Dispatch(ctx, observedB{}) }); n != 0 {
		t.Fatalf("%v allocations per dispatch", n)
	}
}

type fakeTx struct{ callbacks []func(context.Context) error }

func (f *fakeTx) AfterCommit(fn func(context.Context) error) error {
	f.callbacks = append(f.callbacks, fn)
	return nil
}

type txKey struct{}

func TestTransactionFromAsksTheInstalledResolver(t *testing.T) {
	if _, ok := event.TransactionFrom(context.Background()); ok {
		t.Fatal("a transaction with no resolver installed")
	}
	tx := &fakeTx{}
	event.SetTransactionResolver(func(ctx context.Context) (event.AfterCommitter, bool) {
		v, ok := ctx.Value(txKey{}).(*fakeTx)
		return v, ok
	})
	t.Cleanup(func() { event.SetTransactionResolver(nil) })
	got, ok := event.TransactionFrom(context.WithValue(context.Background(), txKey{}, tx))
	if !ok || got != tx {
		t.Fatalf("TransactionFrom = %v, %v", got, ok)
	}
}
