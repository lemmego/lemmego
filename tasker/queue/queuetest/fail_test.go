package queuetest

import (
	"context"
	"encoding/json"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"testing"

	"lemmego.org/tasker"
)

// recorder is a testing.TB whose Fatalf records the failure and stops the
// goroutine, as the real one does, so an assertion can be seen to fail.
type recorder struct {
	testing.TB
	mu     sync.Mutex
	failed bool
	msg    string
}

func (r *recorder) Helper() {}
func (r *recorder) Fatalf(format string, args ...any) {
	r.mu.Lock()
	r.failed, r.msg = true, fmt.Sprintf(format, args...)
	r.mu.Unlock()
	runtime.Goexit()
}
func (r *recorder) Fatal(args ...any) { r.Fatalf("%s", fmt.Sprint(args...)) }

// fails runs assertion against a fake reporting to a recorder and returns
// what it reported, if anything.
func fails(t *testing.T, q *FakeQueue, assertion func(*FakeQueue)) (bool, string) {
	t.Helper()
	rec := &recorder{TB: t}
	fake := q.WithT(rec)
	done := make(chan struct{})
	go func() {
		defer close(done)
		assertion(fake)
	}()
	<-done
	return rec.failed, rec.msg
}

func TestAFailedAssertionFailsTheTestAndSaysWhatWasPushed(t *testing.T) {
	q := &FakeQueue{t: t, log: &jobLog{}}
	payload, _ := json.Marshal(map[string]string{"Month": "2026-11"})
	q.record(&tasker.JobRow{Kind: "*queuetest.monthly", Queue: "default", Payload: payload})

	for name, assertion := range map[string]func(*FakeQueue){
		"pushed":          func(q *FakeQueue) { q.AssertPushed[*other]() },
		"pushed matching": func(q *FakeQueue) { q.AssertPushed[*monthly](func(j *monthly) bool { return j.Month == "2026-12" }) },
		"pushed on":       func(q *FakeQueue) { q.AssertPushedOn[*monthly]("reports") },
		"times":           func(q *FakeQueue) { q.AssertPushedTimes[*monthly](2) },
		"not pushed":      func(q *FakeQueue) { q.AssertNotPushed[*monthly]() },
		"nothing pushed":  func(q *FakeQueue) { q.AssertNothingPushed() },
		"count":           func(q *FakeQueue) { q.AssertCount(0) },
	} {
		failed, msg := fails(t, q, assertion)
		if !failed {
			t.Errorf("%s: the assertion passed", name)
			continue
		}
		if !strings.Contains(msg, `*queuetest.monthly on "default": {"Month":"2026-11"}`) {
			t.Errorf("%s: the failure does not list what was pushed:\n%s", name, msg)
		}
	}
	for name, assertion := range map[string]func(*FakeQueue){
		"pushed":     func(q *FakeQueue) { q.AssertPushed[*monthly](func(j *monthly) bool { return j.Month == "2026-11" }) },
		"pushed on":  func(q *FakeQueue) { q.AssertPushedOn[*monthly]("default") },
		"times":      func(q *FakeQueue) { q.AssertPushedTimes[*monthly](1) },
		"not pushed": func(q *FakeQueue) { q.AssertNotPushed[*other]() },
		"count":      func(q *FakeQueue) { q.AssertCount(1) },
	} {
		if failed, msg := fails(t, q, assertion); failed {
			t.Errorf("%s: a true assertion failed: %s", name, msg)
		}
	}
}

// A payload that does not decode back into its job fails the assertion.
func TestAPayloadThatDoesNotDecodeFails(t *testing.T) {
	q := &FakeQueue{t: t, log: &jobLog{}}
	q.record(&tasker.JobRow{Kind: "*queuetest.monthly", Payload: []byte(`{"Month": 7}`)})
	if failed, msg := fails(t, q, func(q *FakeQueue) { q.AssertPushed[*monthly]() }); !failed || !strings.Contains(msg, "does not decode") {
		t.Fatalf("an undecodable payload passed (%v): %s", failed, msg)
	}
}

type monthly struct{ Month string }

func (*monthly) Handle(context.Context) error { return nil }

type other struct{}

func (*other) Handle(context.Context) error { return nil }

func init() {
	tasker.Register[*monthly]()
	tasker.Register[*other]()
}
