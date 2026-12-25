// Package broadcasttest fakes an application's broadcasts in a test: events
// published while it is installed are recorded, not delivered, and the test
// asserts on them.
//
//	sent := broadcasttest.Fake(a)
//	a.Put("/posts/1").JSON(in).Send().AssertStatus(200)
//	sent.AssertBroadcast[events.PostUpdated](broadcast.Private("post", "1"), func(e events.PostUpdated) bool {
//		return e.Title == "Renamed"
//	})
//
// It sits in front of the application's hub (broadcast.Hub.Intercept), so
// broadcast.Publish, broadcast.PublishAs, an event broadcast because it
// implements broadcast.Broadcastable, the notify broadcast channel and a hub
// held directly all reach it, and it is removed when the test ends. An event
// broadcast after a commit is recorded when the transaction commits, and
// never when it rolls back. A presence channel's joins and leaves are not
// publishes and are not recorded.
package broadcasttest

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"

	"lemmego.org/app"
	"lemmego.org/broadcast"
)

// Broadcast is one event published while the fake was installed.
type Broadcast = broadcast.Published

// FakeBroadcasts records what an application publishes.
type FakeBroadcasts struct {
	t   testing.TB
	log *publishedLog
}

type publishedLog struct {
	mu   sync.Mutex
	sent []Broadcast
}

// Fake makes a's hub record every publish instead of delivering it, until
// the test ends. a is an *apptest.App, or anything else with the
// application and the test. The application must have the broadcast
// provider.
func Fake(a interface {
	App() app.App
	T() *testing.T
}) *FakeBroadcasts {
	t := a.T()
	t.Helper()
	hub, ok := app.Lookup[*broadcast.Hub](a.App())
	if !ok || hub == nil {
		t.Fatal("broadcasttest: the application has no broadcast hub to fake — register the broadcast provider")
	}
	f := &FakeBroadcasts{t: t, log: &publishedLog{}}
	restore := hub.Intercept(func(_ context.Context, p broadcast.Published) bool {
		f.log.mu.Lock()
		f.log.sent = append(f.log.sent, p)
		f.log.mu.Unlock()
		return true
	})
	t.Cleanup(restore)
	return f
}

// WithT is the same fake reporting its assertions to t — a subtest's, when
// several share one App.
func (f *FakeBroadcasts) WithT(t testing.TB) *FakeBroadcasts {
	return &FakeBroadcasts{t: t, log: f.log}
}

// Broadcasts returns every publish so far, one per channel, in order.
func (f *FakeBroadcasts) Broadcasts() []Broadcast {
	f.log.mu.Lock()
	defer f.log.mu.Unlock()
	return append([]Broadcast(nil), f.log.sent...)
}

// Reset forgets every publish recorded so far.
func (f *FakeBroadcasts) Reset() {
	f.log.mu.Lock()
	f.log.sent = nil
	f.log.mu.Unlock()
}

// on is every publish of an E on channel ("" for any), decoded, matching
// preds. A value published as an E matches as it is; an event handed to the
// hub as bytes matches when its name is the one an E goes out under and its
// payload decodes into one.
func on[E any](sent []Broadcast, channel broadcast.Channel, preds []func(E) bool) []E {
	var out []E
	for _, p := range sent {
		if channel != "" && p.Channel != channel {
			continue
		}
		e, ok := p.Value.(E)
		if !ok {
			if p.Value != nil || p.Event.Name != eventName[E]() {
				continue
			}
			decoded, err := p.Event.DataAs[E]()
			if err != nil {
				continue
			}
			e = decoded
		}
		matched := true
		for _, pred := range preds {
			if !pred(e) {
				matched = false
				break
			}
		}
		if matched {
			out = append(out, e)
		}
	}
	return out
}

func eventName[E any]() string {
	var zero E
	if namer, ok := any(zero).(broadcast.BroadcastNamer); ok {
		return namer.BroadcastAs()
	}
	return broadcast.TypeName(reflect.TypeFor[E]())
}

func where(channel broadcast.Channel) string {
	if channel == "" {
		return ""
	}
	return " on " + string(channel)
}

func predicateNote(n int) string {
	if n == 0 {
		return ""
	}
	return " matching the predicates"
}

// AssertBroadcast fails the test unless an E was published on channel (any
// channel for "") — and, given predicates, one satisfying them all — and
// returns the first.
func (f *FakeBroadcasts) AssertBroadcast[E any](channel broadcast.Channel, preds ...func(E) bool) E {
	f.t.Helper()
	found := on(f.Broadcasts(), channel, preds)
	if len(found) == 0 {
		f.t.Fatalf("broadcasttest: no %s was broadcast%s%s\n%s", reflect.TypeFor[E](), where(channel), predicateNote(len(preds)), f.describe())
	}
	return found[0]
}

// AssertBroadcastTimes fails the test unless an E (matching the predicates,
// given any) was published exactly n times on channel ("" for any), one per
// channel.
func (f *FakeBroadcasts) AssertBroadcastTimes[E any](channel broadcast.Channel, n int, preds ...func(E) bool) {
	f.t.Helper()
	if got := len(on(f.Broadcasts(), channel, preds)); got != n {
		f.t.Fatalf("broadcasttest: %s was broadcast%s %d times%s, want %d\n%s", reflect.TypeFor[E](), where(channel), got, predicateNote(len(preds)), n, f.describe())
	}
}

// AssertNotBroadcast fails the test if an E (matching the predicates, given
// any) was published on channel ("" for any).
func (f *FakeBroadcasts) AssertNotBroadcast[E any](channel broadcast.Channel, preds ...func(E) bool) {
	f.t.Helper()
	if got := len(on(f.Broadcasts(), channel, preds)); got > 0 {
		f.t.Fatalf("broadcasttest: %s was broadcast%s %d times%s, want none\n%s", reflect.TypeFor[E](), where(channel), got, predicateNote(len(preds)), f.describe())
	}
}

// AssertNothingBroadcast fails the test if anything was published.
func (f *FakeBroadcasts) AssertNothingBroadcast() {
	f.t.Helper()
	if len(f.Broadcasts()) > 0 {
		f.t.Fatalf("broadcasttest: want nothing broadcast\n%s", f.describe())
	}
}

func (f *FakeBroadcasts) describe() string {
	sent := f.Broadcasts()
	if len(sent) == 0 {
		return "nothing was broadcast"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "broadcast (%d):", len(sent))
	for _, p := range sent {
		fmt.Fprintf(&b, "\n  %s on %s: %s", p.Event.Name, p.Channel, p.Event.Data)
	}
	return b.String()
}
