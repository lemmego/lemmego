package scheduler_test

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"lemmego.org/event"
	"lemmego.org/tasker"
	"lemmego.org/tasker/scheduler"
)

// The shapes the Task Scheduling page shows, compiled and loaded: if one
// stops compiling or is refused at Load, the page is wrong.

type PruneDrafts struct{}

func (*PruneDrafts) Handle(context.Context) error { return nil }

type Report struct {
	Kind string `json:"kind"`
}

func (*Report) Handle(context.Context) error { return nil }

type docsDriver struct{ tasker.Driver }

func (docsDriver) Enqueue(context.Context, *tasker.JobRow) error { return nil }
func (docsDriver) AcquireLock(context.Context, string, tasker.NodeID, time.Duration) (bool, error) {
	return true, nil
}
func (docsDriver) ReleaseLock(context.Context, string, tasker.NodeID) error { return nil }

type registrar struct{ l *event.Listeners }

func (r registrar) Events() *event.Listeners { return r.l }

func TestTheSchedulingPageExamples(t *testing.T) {
	refreshSitemap := func(context.Context) error { return nil }
	sendDigest, page, warm := refreshSitemap, refreshSitemap, refreshSitemap
	digestsEnabled := func(context.Context) bool { return true }
	isMaintenanceWindow := func(context.Context) bool { return false }
	pingHeartbeat := func(context.Context, string) {}
	alertOnCall := func(context.Context, string, error) error { return nil }
	recordDuration := func(string, time.Duration) {}

	s := scheduler.NewSchedule(nil)
	s.Job[*PruneDrafts]().DailyAt("03:00").Timezone("Europe/Paris")
	s.Call("refresh-sitemap", refreshSitemap).EveryFifteenMinutes().OnOneRunner()
	s.Job(&Report{Kind: "weekly"}).WeeklyOn(time.Monday, "08:00")
	s.Call("warm-cache", warm).Hourly().OnQueue("default")
	s.Call("digest", sendDigest).DailyAt("07:00").When(digestsEnabled)
	s.Call("paging", page).EveryMinute().Skip(isMaintenanceWindow)
	s.Job[*PruneDrafts](&PruneDrafts{}).Hourly().UnlessBetween("23:00", "01:00").Name("rebuild")
	s.Job[*PruneDrafts]().EveryFifteenMinutes().Between("09:00", "17:00").Name("sync-crm")
	s.Job[*PruneDrafts]().Hourly().WithoutOverlapping(2 * time.Hour).Name("reindex")
	s.Job[*PruneDrafts]().Monthly().OnOneRunner().Name("monthly-invoices")
	s.Job[*PruneDrafts]().MonthlyOn(1, "06:00").Timezone("America/New_York").Name("payroll")
	s.Job[*PruneDrafts]().DailyAt("09:00").Timezone("Asia/Dhaka").Name("morning-report")
	s.Job[*PruneDrafts]().Cron("*/5 * * * *").Name("sync-invoices")
	s.Call("backups", refreshSitemap).Daily().
		Before(func(ctx context.Context) { slog.InfoContext(ctx, "backup starting") }).
		OnSuccess(func(ctx context.Context, r scheduler.Run) { pingHeartbeat(ctx, "backups") }).
		OnFailure(func(ctx context.Context, r scheduler.Run) { _ = alertOnCall(ctx, r.ID, r.Err) }).
		After(func(ctx context.Context, r scheduler.Run) { recordDuration(r.ID, r.Duration) })
	s.Add(scheduler.ScheduledJob{ID: "weekly-rollup", Schedule: "5 0 * * 1", Job: &Report{}})

	l := event.New()
	event.Listen(registrar{l}, func(ctx context.Context, e scheduler.TaskFailed) error {
		return alertOnCall(ctx, e.ID, e.Err)
	})

	sched := scheduler.New(tasker.NewManager(tasker.WithDriver(docsDriver{})))
	if err := sched.Load(s); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"scheduler_test.PruneDrafts": "daily at 03:00",
		"refresh-sitemap":            "every 15 minutes",
		"scheduler_test.Report":      "weekly on Monday at 08:00",
		"payroll":                    "monthly on day 1 at 06:00",
		"weekly-rollup":              "weekly on Monday at 00:05",
	}
	for _, info := range sched.Tasks() {
		if w, ok := want[info.Name]; ok && info.Description != w {
			t.Errorf("%s is described as %q, want %q", info.Name, info.Description, w)
		}
	}

	// The upgrade note's error: a mistake fails Load.
	bad := scheduler.NewSchedule(nil)
	bad.Call("x", refreshSitemap).DailyAt("25:00")
	if err := scheduler.New(nil).Load(bad); err == nil || errors.Is(err, context.Canceled) {
		t.Fatal("DailyAt(\"25:00\") was accepted")
	}
}
