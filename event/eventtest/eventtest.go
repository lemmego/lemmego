// Package eventtest fakes an application's events in a test: events
// dispatched while it is installed are recorded, not delivered, and the
// test asserts on them.
//
//	ev := eventtest.Fake(a)
//	a.Post("/register").JSON(in).Send().AssertStatus(201)
//	ev.AssertDispatched[events.UserRegistered](func(e events.UserRegistered) bool { return e.Email == "ada@example.com" })
//
// The fake sits in front of the application's own listener table
// (event.Listeners.Intercept), so event.Dispatch from a handler, a job or a
// service reaches it unchanged, and it is removed when the test ends. Each
// App has its own table, so a fake never sees another test's events.
//
// By default no listener runs. Only[E] fakes just the types named and lets
// every other event reach its listeners; Except[E] fakes everything but the
// types named. Either way every dispatched event is recorded.
//
// Typed events only: the deprecated string events (app.DispatchContext)
// are not recorded.
package eventtest

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"

	"lemmego.org/app"
)

// Dispatched is one event dispatched while the fake was installed.
type Dispatched struct {
	// Event is the value dispatched.
	Event any
	// Delivered reports whether it went on to its listeners, which it does
	// only for a type Only or Except left real.
	Delivered bool
}

// Option chooses which events the fake keeps from their listeners.
type Option func(*options)

type options struct {
	only   map[reflect.Type]bool
	except map[reflect.Type]bool
}

// Only fakes events of type E and lets every other event reach its
// listeners. Give it once per type.
func Only[E any]() Option {
	return func(o *options) {
		if o.only == nil {
			o.only = map[reflect.Type]bool{}
		}
		o.only[reflect.TypeFor[E]()] = true
	}
}

// Except lets events of type E reach their listeners and fakes every other
// event. Give it once per type.
func Except[E any]() Option {
	return func(o *options) {
		if o.except == nil {
			o.except = map[reflect.Type]bool{}
		}
		o.except[reflect.TypeFor[E]()] = true
	}
}

// FakeEvents records the events an application dispatches.
type FakeEvents struct {
	t   testing.TB
	log *eventLog
}

type eventLog struct {
	mu         sync.Mutex
	dispatched []Dispatched
}

// Fake installs the fake on a's events until the test ends. a is an
// *apptest.App, or anything else with the application and the test.
func Fake(a interface {
	App() app.App
	T() *testing.T
}, opts ...Option) *FakeEvents {
	t := a.T()
	t.Helper()
	var o options
	for _, opt := range opts {
		if opt != nil {
			opt(&o)
		}
	}
	if len(o.only) > 0 && len(o.except) > 0 {
		t.Fatal("eventtest: give Only or Except, not both")
	}
	f := &FakeEvents{t: t, log: &eventLog{}}
	restore := a.App().Events().Intercept(func(_ context.Context, e any) bool {
		typ := reflect.TypeOf(e)
		faked := true
		switch {
		case len(o.only) > 0:
			faked = o.only[typ]
		case len(o.except) > 0:
			faked = !o.except[typ]
		}
		f.log.mu.Lock()
		f.log.dispatched = append(f.log.dispatched, Dispatched{Event: e, Delivered: !faked})
		f.log.mu.Unlock()
		return faked
	})
	t.Cleanup(restore)
	return f
}

// WithT is the same fake reporting its assertions to t — a subtest's, when
// several share one App.
func (f *FakeEvents) WithT(t testing.TB) *FakeEvents {
	view := *f
	view.t = t
	return &view
}

// Dispatched returns every event dispatched so far, in order.
func (f *FakeEvents) Dispatched() []Dispatched {
	f.log.mu.Lock()
	defer f.log.mu.Unlock()
	return append([]Dispatched(nil), f.log.dispatched...)
}

// Reset forgets every event recorded so far.
func (f *FakeEvents) Reset() {
	f.log.mu.Lock()
	f.log.dispatched = nil
	f.log.mu.Unlock()
}

// Events returns every dispatched event of type E, in order.
func (f *FakeEvents) Events[E any]() []E {
	var out []E
	for _, d := range f.Dispatched() {
		if e, ok := d.Event.(E); ok {
			out = append(out, e)
		}
	}
	return out
}

func matching[E any](events []E, preds []func(E) bool) []E {
	if len(preds) == 0 {
		return events
	}
	var out []E
	for _, e := range events {
		ok := true
		for _, pred := range preds {
			if !pred(e) {
				ok = false
				break
			}
		}
		if ok {
			out = append(out, e)
		}
	}
	return out
}

// AssertDispatched fails the test unless an event of type E was dispatched —
// and, given predicates, one that satisfies all of them — and returns the
// first such event:
//
//	e := ev.AssertDispatched[events.OrderPaid](func(e events.OrderPaid) bool { return e.OrderID == order.ID })
func (f *FakeEvents) AssertDispatched[E any](preds ...func(E) bool) E {
	f.t.Helper()
	found := matching(f.Events[E](), preds)
	if len(found) == 0 {
		f.t.Fatalf("eventtest: no %s was dispatched%s\n%s", reflect.TypeFor[E](), predicateNote(len(preds)), f.describe())
	}
	return found[0]
}

// AssertDispatchedTimes fails the test unless exactly n events of type E
// (matching the predicates, given any) were dispatched.
func (f *FakeEvents) AssertDispatchedTimes[E any](n int, preds ...func(E) bool) {
	f.t.Helper()
	if got := len(matching(f.Events[E](), preds)); got != n {
		f.t.Fatalf("eventtest: %s was dispatched %d times%s, want %d\n%s", reflect.TypeFor[E](), got, predicateNote(len(preds)), n, f.describe())
	}
}

// AssertNotDispatched fails the test if an event of type E (matching the
// predicates, given any) was dispatched.
func (f *FakeEvents) AssertNotDispatched[E any](preds ...func(E) bool) {
	f.t.Helper()
	if got := len(matching(f.Events[E](), preds)); got > 0 {
		f.t.Fatalf("eventtest: %s was dispatched %d times%s, want none\n%s", reflect.TypeFor[E](), got, predicateNote(len(preds)), f.describe())
	}
}

// AssertNothingDispatched fails the test if any event was dispatched.
func (f *FakeEvents) AssertNothingDispatched() {
	f.t.Helper()
	if len(f.Dispatched()) > 0 {
		f.t.Fatalf("eventtest: want nothing dispatched\n%s", f.describe())
	}
}

func predicateNote(n int) string {
	if n == 0 {
		return ""
	}
	return " matching the predicates"
}

func (f *FakeEvents) describe() string {
	dispatched := f.Dispatched()
	if len(dispatched) == 0 {
		return "nothing was dispatched"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "dispatched (%d):", len(dispatched))
	for _, d := range dispatched {
		fmt.Fprintf(&b, "\n  %T %+v", d.Event, d.Event)
		if d.Delivered {
			b.WriteString(" (delivered)")
		}
	}
	return b.String()
}
