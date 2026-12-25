package scheduletest_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	_ "github.com/glebarez/go-sqlite"
	"lemmego.org/app"
	"lemmego.org/apptest"
	ormconnector "lemmego.org/connectors/orm"
	"lemmego.org/event"
	"lemmego.org/tasker/queue"
	"lemmego.org/tasker/queue/queuetest"
	"lemmego.org/tasker/scheduler"
	"lemmego.org/tasker/scheduler/scheduletest"
)

type prune struct {
	Days int `json:"days"`
}

func (*prune) Handle(context.Context) error { return nil }

func init() { queue.Register[*prune]() }

var (
	mu    sync.Mutex
	calls []string
)

func boot(t *testing.T, opts ...apptest.Option) *apptest.App {
	t.Helper()
	return apptest.New(t, append([]apptest.Option{
		apptest.WithEnv(map[string]string{"DB_CONNECTION": "sqlite", "DB_DRIVER": "sqlite", "DB_URL": "", "DB_DATABASE": "./storage/must-not-be-touched.sqlite"}),
		apptest.WithScratchSQLite(),
		apptest.WithProviders(&ormconnector.Provider{}, &queue.Provider{Tasks: func(s *scheduler.Schedule) {
			s.Job(&prune{Days: 30}).DailyAt("03:00").Timezone("Asia/Dhaka")
			s.Call("sitemap", func(ctx context.Context) error {
				mu.Lock()
				calls = append(calls, "sitemap at "+app.Now(ctx).UTC().Format("15:04"))
				mu.Unlock()
				return nil
			}).Hourly()
			s.Call("flaky", func(context.Context) error { return errors.New("the feed is down") }).DailyAt("21:00")
		}}),
	}, opts...)...)
}

// Travelling the application's clock is what makes a task due in a test.
func TestTravellingTheClockRunsWhatIsDue(t *testing.T) {
	a := boot(t)
	q := queuetest.Fake(a)
	mu.Lock()
	calls = nil
	mu.Unlock()

	// 03:00 in Dhaka is 21:00 UTC the day before.
	a.FreezeTime(time.Date(2026, 12, 24, 20, 59, 0, 0, time.UTC))
	runs := scheduletest.RunDue(a)
	if len(runs) != 0 {
		t.Fatalf("at 20:59 UTC ran %+v", runs)
	}
	q.AssertNothingPushed()

	a.Travel(time.Minute)
	runs = scheduletest.RunDue(a)
	scheduletest.AssertRan(t, runs, "scheduletest_test.prune")
	scheduletest.AssertRan(t, runs, "sitemap")
	q.AssertPushed[*prune](func(j *prune) bool { return j.Days == 30 })
	mu.Lock()
	if len(calls) != 1 || calls[0] != "sitemap at 21:00" {
		t.Errorf("calls = %v; the closure reads the travelled clock through its context", calls)
	}
	mu.Unlock()

	a.Travel(30 * time.Minute)
	scheduletest.AssertNotRan(t, scheduletest.RunDue(a), "sitemap")
}

func TestAssertScheduled(t *testing.T) {
	a := boot(t)
	info := scheduletest.AssertScheduled[*prune](a, "daily at 03:00")
	if info.Location.String() != "Asia/Dhaka" {
		t.Errorf("Location = %s", info.Location)
	}
	scheduletest.AssertScheduled[*prune](a, "0 3 * * *")
	scheduletest.AssertCallScheduled(a, "sitemap", "hourly")
}

// A failed run is reported as a TaskFailed event to the application's own
// listeners.
func TestAFailedRunIsAnnouncedToTheApplication(t *testing.T) {
	var failed []scheduler.TaskFailed
	a := boot(t, apptest.WithListeners(func(l *event.Listeners) {
		event.Listen(registrar{l}, func(_ context.Context, e scheduler.TaskFailed) error {
			failed = append(failed, e)
			return nil
		})
	}))
	queuetest.Fake(a)
	a.FreezeTime(time.Date(2026, 12, 25, 21, 0, 0, 0, time.UTC))
	runs := scheduletest.RunDue(a)
	var flaky *scheduler.Run
	for i := range runs {
		if runs[i].ID == "flaky" {
			flaky = &runs[i]
		}
	}
	if flaky == nil || flaky.Err == nil {
		t.Fatalf("runs = %+v", runs)
	}
	if len(failed) != 1 || failed[0].ID != "flaky" || !strings.Contains(failed[0].Err.Error(), "the feed is down") {
		t.Fatalf("TaskFailed events = %+v", failed)
	}
}

type registrar struct{ l *event.Listeners }

func (r registrar) Events() *event.Listeners { return r.l }
