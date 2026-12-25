package eventtest_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	_ "github.com/glebarez/go-sqlite"
	"lemmego.org/app"
	"lemmego.org/apptest"
	ormconnector "lemmego.org/connectors/orm"
	"lemmego.org/event"
	"lemmego.org/event/eventtest"
	"lemmego.org/tasker/queue"
	"lemmego.org/tasker/queue/queuetest"
)

type userRegistered struct {
	UserID uint64
	Email  string
}

type orderPaid struct{ OrderID uint64 }

type sendWelcome struct {
	UserID uint64 `json:"user_id"`
}

func (*sendWelcome) Handle(context.Context) error { return nil }

// heard is what the listeners below heard, per App.
type heard struct {
	mu     sync.Mutex
	events []string
}

func (h *heard) add(s string) {
	h.mu.Lock()
	h.events = append(h.events, s)
	h.mu.Unlock()
}

func (h *heard) String() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return strings.Join(h.events, ",")
}

var errAudit = errors.New("audit is down")

// boot is an application whose /register handler dispatches userRegistered
// and orderPaid and returns their listeners' errors, with a sync listener
// that fails, another that records, and a queued listener.
func boot(t *testing.T) (*apptest.App, *heard) {
	t.Helper()
	h := &heard{}
	a := apptest.New(t,
		apptest.WithEnv(map[string]string{"DB_CONNECTION": "sqlite", "DB_DRIVER": "sqlite", "DB_URL": "", "DB_DATABASE": "./storage/must-not-be-touched.sqlite"}),
		apptest.WithScratchSQLite(),
		apptest.WithProviders(&ormconnector.Provider{}, &queue.Provider{}),
		apptest.WithListeners(func(l *event.Listeners) {
			event.Listen(l, func(_ context.Context, e userRegistered) error {
				h.add("audit")
				return errAudit
			})
			event.Listen(l, func(_ context.Context, e userRegistered) error {
				h.add("record " + e.Email)
				return nil
			})
			event.ListenQueued(l, func(e userRegistered) *sendWelcome { return &sendWelcome{UserID: e.UserID} })
			event.Listen(l, func(_ context.Context, e orderPaid) error {
				h.add("paid")
				return nil
			})
		}),
		apptest.WithRoutes(func(a app.App) {
			a.Router().Post("/register", func(c app.Context) error {
				err := event.Dispatch(c, userRegistered{UserID: 7, Email: "ada@example.com"})
				err = errors.Join(err, event.Dispatch(c, orderPaid{OrderID: 9}))
				if err != nil {
					return c.JSON(map[string]string{"error": err.Error()})
				}
				return c.NoContent()
			})
		}),
	)
	return a, h
}

// Without the fake, a handler's dispatch runs the sync listeners in order,
// gets the failing one's error back while the rest still run, and the queued
// listener puts its job on the application's queue.
func TestRealDispatchFromAHandler(t *testing.T) {
	a, h := boot(t)
	q := queuetest.Fake(a)
	res := a.Post("/register").Send()
	res.AssertStatus(200)
	if !strings.Contains(res.Text(), "audit is down") {
		t.Fatalf("the handler did not get the listener's error: %s", res.Text())
	}
	if got := h.String(); got != "audit,record ada@example.com,paid" {
		t.Fatalf("heard %q", got)
	}
	q.AssertPushed[*sendWelcome](func(j *sendWelcome) bool { return j.UserID == 7 })
}

// Faked, nothing reaches a listener or the queue, and the assertions see
// what was dispatched.
func TestFakeRecordsInsteadOfDelivering(t *testing.T) {
	a, h := boot(t)
	q := queuetest.Fake(a)
	ev := eventtest.Fake(a)
	a.Post("/register").Send().AssertStatus(204)

	e := ev.AssertDispatched[userRegistered](func(e userRegistered) bool { return e.Email == "ada@example.com" })
	if e.UserID != 7 {
		t.Fatalf("AssertDispatched returned %+v", e)
	}
	ev.AssertDispatchedTimes[userRegistered](1)
	ev.AssertDispatched[orderPaid]()
	ev.AssertNotDispatched[userRegistered](func(e userRegistered) bool { return e.UserID == 8 })
	if got := len(ev.Events[orderPaid]()); got != 1 {
		t.Fatalf("Events[orderPaid] = %d", got)
	}
	if got := h.String(); got != "" {
		t.Fatalf("a faked event reached its listeners: %q", got)
	}
	q.AssertNothingPushed()
}

// Only fakes the types named; every other event reaches its listeners.
func TestOnlyFakesTheTypesNamed(t *testing.T) {
	a, h := boot(t)
	queuetest.Fake(a)
	ev := eventtest.Fake(a, eventtest.Only[userRegistered]())
	a.Post("/register").Send().AssertStatus(204)
	if got := h.String(); got != "paid" {
		t.Fatalf("heard %q, want only orderPaid's listener", got)
	}
	ev.AssertDispatched[userRegistered]()
	ev.AssertDispatched[orderPaid]()
	if d := ev.Dispatched(); len(d) != 2 || d[0].Delivered || !d[1].Delivered {
		t.Fatalf("Dispatched = %+v", d)
	}
}

// Except fakes everything but the types named.
func TestExceptLetsTheTypesNamedThrough(t *testing.T) {
	a, h := boot(t)
	queuetest.Fake(a)
	eventtest.Fake(a, eventtest.Except[orderPaid]())
	a.Post("/register").Send().AssertStatus(204)
	if got := h.String(); got != "paid" {
		t.Fatalf("heard %q", got)
	}
}

// A failed assertion fails the test and lists what was dispatched.
func TestAFailedAssertionListsWhatWasDispatched(t *testing.T) {
	a, _ := boot(t)
	ev := eventtest.Fake(a)
	if err := event.Dispatch(a.Ctx(), orderPaid{OrderID: 9}); err != nil {
		t.Fatal(err)
	}
	r := &recorder{TB: t}
	runFatal(func() { ev.WithT(r).AssertDispatched[userRegistered]() })
	if !r.failed || !strings.Contains(r.msg, "no eventtest_test.userRegistered was dispatched") ||
		!strings.Contains(r.msg, "eventtest_test.orderPaid {OrderID:9}") {
		t.Fatalf("failed=%v message:\n%s", r.failed, r.msg)
	}
	r = &recorder{TB: t}
	runFatal(func() { ev.WithT(r).AssertNothingDispatched() })
	if !r.failed {
		t.Fatal("AssertNothingDispatched passed after a dispatch")
	}
	r = &recorder{TB: t}
	runFatal(func() { ev.WithT(r).AssertDispatchedTimes[orderPaid](2) })
	if !r.failed || !strings.Contains(r.msg, "dispatched 1 times, want 2") {
		t.Fatalf("AssertDispatchedTimes: %v %s", r.failed, r.msg)
	}
	ev.Reset()
	ev.AssertNothingDispatched()
}

// Two Apps in one process have their own listeners: neither hears the
// other's events, and a fake on one leaves the other alone.
func TestTwoAppsDoNotHearEachOther(t *testing.T) {
	a1, h1 := boot(t)
	a2, h2 := boot(t)
	queuetest.Fake(a1)
	queuetest.Fake(a2)
	ev := eventtest.Fake(a1)
	if err := event.Dispatch(a2.Ctx(), orderPaid{OrderID: 1}); err != nil {
		t.Fatal(err)
	}
	if h1.String() != "" || h2.String() != "paid" {
		t.Fatalf("a1 heard %q, a2 heard %q", h1, h2)
	}
	ev.AssertNothingDispatched()
}

// The framework's lifecycle reaches typed listeners: a string ServerStopping
// dispatch is announced as ServerStoppingEvent too.
func TestLifecycleEventsAreTyped(t *testing.T) {
	a, _ := boot(t)
	stopping := false
	event.Listen(a, func(context.Context, app.ServerStoppingEvent) error { stopping = true; return nil })
	a.App().Dispatch(app.ServerStopping)
	if !stopping {
		t.Fatal("ServerStoppingEvent was not dispatched")
	}
}

// recorder is a testing.TB whose Fatalf records the failure and stops the
// goroutine, as the real one does.
type recorder struct {
	testing.TB
	failed bool
	msg    string
}

func (r *recorder) Helper() {}
func (r *recorder) Fatalf(format string, args ...any) {
	r.failed = true
	r.msg = fmt.Sprintf(format, args...)
	panic(stopped{})
}

type stopped struct{}

func runFatal(fn func()) {
	defer func() {
		if r := recover(); r != nil {
			if _, ok := r.(stopped); !ok {
				panic(r)
			}
		}
	}()
	fn()
}
