// Package scheduletest drives and inspects an application's schedule in a
// test, by the application's clock:
//
//	func TestThePruneRunsAtThree(t *testing.T) {
//	    a := testapp.New(t)
//	    q := queuetest.Fake(a)
//	    scheduletest.AssertScheduled[*jobs.Prune](a, "daily at 03:00")
//
//	    a.FreezeTime(time.Date(2026, 12, 25, 2, 59, 0, 0, time.UTC))
//	    scheduletest.RunDue(a) // nothing is due at 02:59
//	    a.Travel(time.Minute)
//	    scheduletest.RunDue(a)
//	    q.AssertPushed[*jobs.Prune]()
//	}
//
// RunDue runs what the scheduler would run in the clock's current minute,
// and returns once every run has finished: a queued job has been dispatched
// (onto queuetest's fake, when there is one), a command or a closure has
// returned.
package scheduletest

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"lemmego.org/app"
	"lemmego.org/tasker"
	"lemmego.org/tasker/scheduler"
)

// Harness is an *apptest.App, or anything else with the application, the
// test and a context carrying the application.
type Harness interface {
	App() app.App
	T() *testing.T
	Ctx() context.Context
}

// Scheduler is the application's scheduler; the test fails at once if it
// has none (no queue.Provider.Tasks or Schedule).
func Scheduler(h Harness) *scheduler.Scheduler {
	t := h.T()
	t.Helper()
	sched, ok := app.Lookup[*scheduler.Scheduler](h.App())
	if !ok || sched == nil {
		t.Fatal("scheduletest: the application has no scheduler — set queue.Provider.Tasks")
	}
	return sched
}

// RunDue runs the tasks due in the current minute of the application's
// clock, as the running scheduler would, and returns their runs once all
// have finished. A run that failed does not fail the test; its Err says
// why.
func RunDue(h Harness) []scheduler.Run {
	h.T().Helper()
	return Scheduler(h).RunDue(h.Ctx())
}

// AssertRan fails the test unless runs include one of the task named name
// that succeeded, and returns it.
func AssertRan(t testing.TB, runs []scheduler.Run, name string) scheduler.Run {
	t.Helper()
	var names []string
	for _, run := range runs {
		if run.ID == name {
			if run.Err != nil {
				t.Fatalf("scheduletest: %s ran and failed: %v", name, run.Err)
			}
			return run
		}
		names = append(names, run.ID)
	}
	t.Fatalf("scheduletest: %s did not run; ran %s", name, list(names))
	return scheduler.Run{}
}

// AssertNotRan fails the test if runs include one of the task named name.
func AssertNotRan(t testing.TB, runs []scheduler.Run, name string) {
	t.Helper()
	for _, run := range runs {
		if run.ID == name {
			t.Fatalf("scheduletest: %s ran at %s, want it not to", name, run.At.Format("2006-01-02 15:04 MST"))
		}
	}
}

// AssertScheduled fails the test unless a job of type J is scheduled at
// frequency — its description ("daily at 03:00", "every 5 minutes", "on
// weekdays at 08:00") or its cron expression ("0 3 * * *") — and returns
// the task, whose Location, Queue and Next a test can check further.
func AssertScheduled[J tasker.Job](h Harness, frequency string) scheduler.TaskInfo {
	t := h.T()
	t.Helper()
	want := reflect.TypeFor[J]()
	return find(t, Scheduler(h), frequency, want.String(), func(info scheduler.TaskInfo) bool {
		return info.Kind == scheduler.KindJob && info.Job != nil && reflect.TypeOf(info.Job) == want
	})
}

// AssertCommandScheduled fails the test unless the command line (its name,
// and its arguments if given) is scheduled at frequency.
func AssertCommandScheduled(h Harness, line, frequency string) scheduler.TaskInfo {
	t := h.T()
	t.Helper()
	return find(t, Scheduler(h), frequency, "the command "+line, func(info scheduler.TaskInfo) bool {
		cmd, ok := info.Job.(*scheduler.CommandJob)
		if !ok {
			return false
		}
		got := strings.Join(append([]string{cmd.Name}, cmd.Args...), " ")
		return got == line || cmd.Name == line
	})
}

// AssertCallScheduled fails the test unless the closure named name is
// scheduled at frequency.
func AssertCallScheduled(h Harness, name, frequency string) scheduler.TaskInfo {
	t := h.T()
	t.Helper()
	return find(t, Scheduler(h), frequency, "the closure "+name, func(info scheduler.TaskInfo) bool {
		return info.Kind == scheduler.KindCall && info.Name == name
	})
}

func find(t testing.TB, sched *scheduler.Scheduler, frequency, what string, match func(scheduler.TaskInfo) bool) scheduler.TaskInfo {
	t.Helper()
	tasks := sched.Tasks()
	var found []scheduler.TaskInfo
	for _, info := range tasks {
		if !match(info) {
			continue
		}
		if info.Description == frequency || info.Expression == frequency {
			return info
		}
		found = append(found, info)
	}
	if len(found) > 0 {
		var at []string
		for _, info := range found {
			at = append(at, info.Name+": "+info.Description+" ("+info.Expression+", "+info.Location.String()+")")
		}
		t.Fatalf("scheduletest: %s is scheduled, but not %q:\n  %s", what, frequency, strings.Join(at, "\n  "))
	}
	var all []string
	for _, info := range tasks {
		all = append(all, info.Name+": "+info.Description)
	}
	t.Fatalf("scheduletest: %s is not scheduled; the schedule is %s", what, list(all))
	return scheduler.TaskInfo{}
}

func list(items []string) string {
	if len(items) == 0 {
		return "nothing"
	}
	return "\n  " + strings.Join(items, "\n  ")
}
