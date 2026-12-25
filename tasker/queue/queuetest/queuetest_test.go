package queuetest_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	_ "github.com/glebarez/go-sqlite"
	"lemmego.org/app"
	"lemmego.org/apptest"
	ormconnector "lemmego.org/connectors/orm"
	"lemmego.org/tasker"
	"lemmego.org/tasker/queue"
	"lemmego.org/tasker/queue/queuetest"
)

type welcome struct {
	UserID int `json:"user_id"`
}

var welcomed atomic.Int64

func (j *welcome) Handle(ctx context.Context) error {
	if _, ok := app.FromContext(ctx); !ok {
		return errors.New("the job's context carries no application")
	}
	welcomed.Add(int64(j.UserID))
	return nil
}

type report struct{ Month string }

func (j *report) Handle(context.Context) error { return nil }

type broken struct{}

func (j *broken) Handle(context.Context) error { return errors.New("broken") }

func init() {
	queue.RegisterJob("*queuetest_test.welcome", func() tasker.Job { return &welcome{} })
	queue.RegisterJob("*queuetest_test.broken", func() tasker.Job { return &broken{} })
	// report is registered by type, as jobs_gen.go registers a job; welcome
	// and broken the v0.7 way, by name. The fake reads both.
	queue.Register[*report]()
}

func boot(t *testing.T) *apptest.App {
	t.Helper()
	return apptest.New(t,
		apptest.WithEnv(map[string]string{"DB_CONNECTION": "sqlite", "DB_DRIVER": "sqlite", "DB_URL": "", "DB_DATABASE": "./storage/must-not-be-touched.sqlite"}),
		apptest.WithScratchSQLite(),
		apptest.WithProviders(&ormconnector.Provider{}, &queue.Provider{}),
		apptest.WithRoutes(func(a app.App) {
			a.Router().Post("/register", func(c app.Context) error {
				if _, err := queue.Dispatch(c, &welcome{UserID: 7}); err != nil {
					return err
				}
				if _, err := queue.Dispatch(c, &report{Month: "2026-12"}, tasker.OnQueue("reports"), tasker.WithDelay(10*time.Minute)); err != nil {
					return err
				}
				return c.NoContent()
			})
		}),
	)
}

func TestJobsArePushedNotRun(t *testing.T) {
	a := boot(t)
	q := queuetest.Fake(a)
	at := a.FreezeTime(time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC))

	a.Post("/register").Send().AssertStatus(204)

	job := q.AssertPushed[*welcome](func(j *welcome) bool { return j.UserID == 7 })
	if job.UserID != 7 {
		t.Fatalf("AssertPushed returned %+v", job)
	}
	q.AssertPushedOn[*report]("reports", func(j *report) bool { return j.Month == "2026-12" })
	q.AssertPushedTimes[*welcome](1)
	q.AssertNotPushed[*broken]()
	q.AssertNotPushed[*welcome](func(j *welcome) bool { return j.UserID == 8 })
	q.AssertCount(2)
	if got := q.Jobs[*report](); len(got) != 1 || got[0].Month != "2026-12" {
		t.Fatalf("Jobs[*report] = %+v", got)
	}
	pushed := q.Pushed()
	if pushed[1].Delay != 10*time.Minute || !pushed[1].DueAt.Equal(at.Add(10*time.Minute)) {
		t.Fatalf("the delayed report is due in %s at %v, want 10m at %v", pushed[1].Delay, pushed[1].DueAt, at.Add(10*time.Minute))
	}
	if welcomed.Load() != 0 {
		t.Fatal("a faked job ran")
	}
}

func TestNothingPushed(t *testing.T) {
	a := boot(t)
	q := queuetest.Fake(a)
	q.AssertNothingPushed()
	q.AssertCount(0)
}

// RunPushed runs what was pushed as a worker would, with the application on
// the context, and returns a job's error.
func TestRunPushedRunsTheJobs(t *testing.T) {
	a := boot(t)
	q := queuetest.Fake(a)
	welcomed.Store(0)
	if _, err := queue.Dispatch(a.Ctx(), &welcome{UserID: 3}); err != nil {
		t.Fatal(err)
	}
	if err := q.RunPushed(); err != nil {
		t.Fatal(err)
	}
	if got := welcomed.Load(); got != 3 {
		t.Fatalf("RunPushed ran the job to %d, want 3", got)
	}
	q.AssertNothingPushed()

	if _, err := queue.Dispatch(a.Ctx(), &broken{}); err != nil {
		t.Fatal(err)
	}
	if err := q.RunPushed(); err == nil {
		t.Fatal("RunPushed hid a failing job's error")
	}
}

// The real driver is back when the test that faked the queue ends.
func TestTheRealDriverIsRestored(t *testing.T) {
	var mgr *tasker.Manager
	var real tasker.Driver
	t.Run("fakes", func(t *testing.T) {
		a := boot(t)
		mgr = app.Get[*tasker.Manager](a.App())
		real = mgr.Driver()
		queuetest.Fake(a)
		if mgr.Driver() == real {
			t.Fatal("the fake was not installed")
		}
	})
	if mgr == nil || mgr.Driver() != real {
		t.Fatal("the real driver was not put back")
	}
}
