package scheduletest

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"lemmego.org/tasker/scheduler"
)

type fakeT struct {
	testing.TB
	msg string
}

func (f *fakeT) Helper() {}
func (f *fakeT) Fatalf(format string, args ...any) {
	f.msg = fmt.Sprintf(format, args...)
	panic(f)
}

func failure(t *testing.T, fn func(tb testing.TB)) string {
	t.Helper()
	ft := &fakeT{TB: t}
	func() {
		defer func() {
			if r := recover(); r != nil && r != ft {
				panic(r)
			}
		}()
		fn(ft)
	}()
	return ft.msg
}

// A failed assertion says what is scheduled instead.
func TestAFailedAssertionSaysWhatIsScheduled(t *testing.T) {
	sched := scheduler.New(nil)
	plan := scheduler.NewSchedule(nil)
	plan.Call("sitemap", func(context.Context) error { return nil }).DailyAt("03:00").Timezone("Asia/Dhaka")
	if err := sched.Load(plan); err != nil {
		t.Fatal(err)
	}
	isCall := func(info scheduler.TaskInfo) bool { return info.Name == "sitemap" }
	msg := failure(t, func(tb testing.TB) { find(tb, sched, "hourly", "the closure sitemap", isCall) })
	if !strings.Contains(msg, `the closure sitemap is scheduled, but not "hourly"`) || !strings.Contains(msg, "sitemap: daily at 03:00 (0 3 * * *, Asia/Dhaka)") {
		t.Fatalf("message = %q", msg)
	}
	msg = failure(t, func(tb testing.TB) {
		find(tb, sched, "hourly", "the closure nope", func(scheduler.TaskInfo) bool { return false })
	})
	if !strings.Contains(msg, "the closure nope is not scheduled; the schedule is") || !strings.Contains(msg, "sitemap: daily at 03:00") {
		t.Fatalf("message = %q", msg)
	}
	msg = failure(t, func(tb testing.TB) { AssertRan(tb, nil, "sitemap") })
	if !strings.Contains(msg, "sitemap did not run; ran nothing") {
		t.Fatalf("message = %q", msg)
	}
}
