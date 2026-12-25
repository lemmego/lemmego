// Package queuetest fakes an application's queue in a test: jobs dispatched
// while it is installed are recorded, not enqueued, and the test asserts on
// them — or runs them on the spot with RunPushed.
//
//	q := queuetest.Fake(a)
//	a.Post("/posts").JSON(in).Send().AssertStatus(201)
//	q.AssertPushed[*jobs.NotifyFollowers](func(j *jobs.NotifyFollowers) bool { return j.PostID == 1 })
//
// The fake is a tasker.Driver swapped into the application's own manager
// (tasker.Manager.SwapDriver), so queue.Dispatch, mail.Queue and everything
// else that queues work reach it unchanged, and the real driver is put back
// when the test ends. Each App has its own manager, so a fake never sees
// another test's jobs.
package queuetest

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"lemmego.org/app"
	"lemmego.org/clock"
	"lemmego.org/tasker"
)

// Pushed is one job dispatched while the queue was faked.
type Pushed struct {
	// Row is the job as the driver received it: kind, queue, the encoded
	// payload, tags, metadata, attempts.
	Row *tasker.JobRow
	// Delay is how long after its dispatch the job was due — WithDelay, or
	// the job's own Delay.
	Delay time.Duration
	// DueAt is when the job is due by the application's clock: the instant
	// it was dispatched plus Delay. With the clock frozen it is exact.
	DueAt time.Time
}

// FakeQueue records the jobs an application dispatches.
type FakeQueue struct {
	t     testing.TB
	ctx   context.Context
	mgr   *tasker.Manager
	clock *clock.Clock
	log   *jobLog
}

// jobLog is what a FakeQueue and its WithT views share.
type jobLog struct {
	mu     sync.Mutex
	pushed []Pushed
	nextID tasker.JobID
}

// Fake swaps a recording driver into a's queue and puts the real one back
// when the test ends. The application must have a queue (the queue provider);
// a test fails at once if it has none.
//
// a is an *apptest.App, or anything else with the application, the test and
// a context carrying the application.
func Fake(a interface {
	App() app.App
	T() *testing.T
	Ctx() context.Context
}) *FakeQueue {
	t := a.T()
	t.Helper()
	mgr, ok := app.Lookup[*tasker.Manager](a.App())
	if !ok || mgr == nil {
		t.Fatal("queuetest: the application has no queue to fake — register the queue provider (QUEUE_DRIVER)")
	}
	q := &FakeQueue{t: t, ctx: a.Ctx(), mgr: mgr, clock: a.App().Clock(), log: &jobLog{}}
	previous := mgr.SwapDriver(&driver{q: q})
	t.Cleanup(func() { mgr.SwapDriver(previous) })
	return q
}

// WithT is the same fake reporting its assertions to t — a subtest's, when
// several share one App.
func (q *FakeQueue) WithT(t testing.TB) *FakeQueue {
	view := *q
	view.t = t
	return &view
}

func (q *FakeQueue) record(rows ...*tasker.JobRow) {
	now := q.clock.Now()
	l := q.log
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, row := range rows {
		l.nextID++
		copied := *row
		copied.ID = l.nextID
		row.ID = l.nextID
		delay := row.ScheduledAt.Sub(row.CreatedAt)
		if delay < 0 {
			delay = 0
		}
		l.pushed = append(l.pushed, Pushed{Row: &copied, Delay: delay, DueAt: now.Add(delay)})
	}
}

// Pushed returns every job dispatched so far, in order.
func (q *FakeQueue) Pushed() []Pushed {
	q.log.mu.Lock()
	defer q.log.mu.Unlock()
	return append([]Pushed(nil), q.log.pushed...)
}

// Count is how many jobs were dispatched.
func (q *FakeQueue) Count() int {
	q.log.mu.Lock()
	defer q.log.mu.Unlock()
	return len(q.log.pushed)
}

// Reset forgets every job recorded so far.
func (q *FakeQueue) Reset() {
	q.log.mu.Lock()
	q.log.pushed = nil
	q.log.mu.Unlock()
}

// kindOf names the job type J in a failure message: its Go type, and when
// it is not registered, that.
func kindOf[J tasker.Job]() string {
	name := reflect.TypeFor[J]().String()
	if !tasker.Registered[J]() {
		return name + " (not registered: queue.Register[" + name + "]())"
	}
	return name
}

// Jobs decodes every dispatched job of type J, in order — decoded from its
// payload, as a worker would see it, so a job that does not survive the
// round trip fails the test here.
func (q *FakeQueue) Jobs[J tasker.Job]() []J {
	q.t.Helper()
	return decodeAll[J](q.t, q.Pushed(), "")
}

// decodeAll decodes the recorded jobs of type J: the rows written with the
// kind J's registration gives it, or its v0.7 kind when the manager writes
// legacy kinds.
func decodeAll[J tasker.Job](t testing.TB, pushed []Pushed, queue tasker.QueueName) []J {
	t.Helper()
	kind, legacy, ok := tasker.KindsFor[J]()
	if !ok {
		return nil
	}
	var out []J
	for _, p := range pushed {
		if (p.Row.Kind != kind && (legacy == "" || p.Row.Kind != legacy)) || (queue != "" && p.Row.Queue != queue) {
			continue
		}
		var job J
		if err := json.Unmarshal(p.Row.Payload, &job); err != nil {
			t.Fatalf("queuetest: a %s was pushed whose payload does not decode back into it: %v\npayload: %s", kindOf[J](), err, p.Row.Payload)
		}
		out = append(out, job)
	}
	return out
}

func matching[J any](jobs []J, preds []func(J) bool) []J {
	if len(preds) == 0 {
		return jobs
	}
	var out []J
	for _, job := range jobs {
		ok := true
		for _, pred := range preds {
			if !pred(job) {
				ok = false
				break
			}
		}
		if ok {
			out = append(out, job)
		}
	}
	return out
}

// AssertPushed fails the test unless a job of type J was dispatched — and,
// given predicates, one that satisfies all of them — and returns the first
// such job, decoded:
//
//	job := q.AssertPushed[*jobs.SendInvoice](func(j *jobs.SendInvoice) bool { return j.OrderID == order.ID })
func (q *FakeQueue) AssertPushed[J tasker.Job](preds ...func(J) bool) J {
	q.t.Helper()
	found := matching(decodeAll[J](q.t, q.Pushed(), ""), preds)
	if len(found) == 0 {
		q.t.Fatalf("queuetest: no %s was pushed%s\n%s", kindOf[J](), predicateNote(len(preds)), q.describe())
	}
	return found[0]
}

// AssertPushedOn is AssertPushed for jobs dispatched onto the named queue.
func (q *FakeQueue) AssertPushedOn[J tasker.Job](queue tasker.QueueName, preds ...func(J) bool) J {
	q.t.Helper()
	found := matching(decodeAll[J](q.t, q.Pushed(), queue), preds)
	if len(found) == 0 {
		q.t.Fatalf("queuetest: no %s was pushed onto queue %q%s\n%s", kindOf[J](), queue, predicateNote(len(preds)), q.describe())
	}
	return found[0]
}

// AssertPushedTimes fails the test unless exactly n jobs of type J (matching
// the predicates, given any) were dispatched.
func (q *FakeQueue) AssertPushedTimes[J tasker.Job](n int, preds ...func(J) bool) {
	q.t.Helper()
	if got := len(matching(decodeAll[J](q.t, q.Pushed(), ""), preds)); got != n {
		q.t.Fatalf("queuetest: %s was pushed %d times%s, want %d\n%s", kindOf[J](), got, predicateNote(len(preds)), n, q.describe())
	}
}

// AssertNotPushed fails the test if a job of type J (matching the
// predicates, given any) was dispatched.
func (q *FakeQueue) AssertNotPushed[J tasker.Job](preds ...func(J) bool) {
	q.t.Helper()
	if got := len(matching(decodeAll[J](q.t, q.Pushed(), ""), preds)); got > 0 {
		q.t.Fatalf("queuetest: %s was pushed %d times%s, want none\n%s", kindOf[J](), got, predicateNote(len(preds)), q.describe())
	}
}

// AssertNothingPushed fails the test if any job was dispatched.
func (q *FakeQueue) AssertNothingPushed() {
	q.t.Helper()
	if q.Count() > 0 {
		q.t.Fatalf("queuetest: want nothing pushed\n%s", q.describe())
	}
}

// AssertCount fails the test unless exactly n jobs, of any type, were
// dispatched.
func (q *FakeQueue) AssertCount(n int) {
	q.t.Helper()
	if got := q.Count(); got != n {
		q.t.Fatalf("queuetest: %d jobs were pushed, want %d\n%s", got, n, q.describe())
	}
}

// RunPushed runs every recorded job on the calling goroutine, in order, as a
// worker would — decoded through the job registry, with the application on
// its context, through the middleware and hooks — and forgets each one as it
// runs. A job one of them dispatches is recorded and run too. It returns the
// first job's error, after running the rest; a row whose kind no
// registration answers to is an error, as it would be on a worker.
func (q *FakeQueue) RunPushed() error {
	var first error
	for range 1000 {
		q.log.mu.Lock()
		pending := q.log.pushed
		q.log.pushed = nil
		q.log.mu.Unlock()
		if len(pending) == 0 {
			return first
		}
		for _, p := range pending {
			if err := q.mgr.Execute(q.ctx, p.Row); err != nil && first == nil {
				first = fmt.Errorf("queuetest: %s: %w", p.Row.Kind, err)
			}
		}
	}
	return fmt.Errorf("queuetest: RunPushed stopped after 1000 rounds: jobs keep dispatching jobs (%w)", first)
}

func predicateNote(n int) string {
	if n == 0 {
		return ""
	}
	return " matching the predicates"
}

func (q *FakeQueue) describe() string {
	pushed := q.Pushed()
	if len(pushed) == 0 {
		return "nothing was pushed"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "pushed (%d):", len(pushed))
	for _, p := range pushed {
		fmt.Fprintf(&b, "\n  %s on %q", p.Row.Kind, p.Row.Queue)
		if p.Delay > 0 {
			fmt.Fprintf(&b, " due in %s", p.Delay)
		}
		fmt.Fprintf(&b, ": %s", p.Row.Payload)
	}
	return b.String()
}
