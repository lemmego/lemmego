package queue

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"lemmego.org/app"
	"lemmego.org/tasker/scheduler"
)

type countingJob struct {
	runs int
	err  error
}

func (j *countingJob) Handle(context.Context) error {
	j.runs++
	return j.err
}

// bootWithSchedule boots the queue provider with the given scheduled jobs.
func bootWithSchedule(t *testing.T, jobs []scheduler.ScheduledJob) app.AppEngine {
	t.Helper()
	provider := &Provider{
		Configure: func(cfg *Config, _ *app.ConfigContext) {
			cfg.Driver, cfg.DriverName, cfg.DSN, cfg.TablePrefix = "sqlite", "sqlite", ":memory:", "test_run_"
			cfg.Workers, cfg.DefaultQueue = map[string]int{"default": 1}, "default"
		},
		Schedule: func(app.App) []scheduler.ScheduledJob { return jobs },
	}
	engine := app.Configure(app.WithProviders([]app.Provider{provider}))
	if err := engine.Boot(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = engine.Shutdown(context.Background()) })
	return engine
}

func runScheduled(t *testing.T, a app.App, args ...string) (string, error) {
	t.Helper()
	cmd := RunScheduledCommand(a)
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(args)
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	err := cmd.ExecuteContext(context.Background())
	return out.String(), err
}

// tasker:run <id> runs that job, once, in this process, with no worker.
func TestRunScheduledRunsTheNamedJobOnce(t *testing.T) {
	nightly, hourly := &countingJob{}, &countingJob{}
	engine := bootWithSchedule(t, []scheduler.ScheduledJob{
		{ID: "prune-nightly", Schedule: "0 1 * * *", Job: nightly},
		{ID: "recount-hourly", Schedule: "0 * * * *", Job: hourly},
	})

	out, err := runScheduled(t, engine, "prune-nightly")
	if err != nil {
		t.Fatalf("tasker:run: %v", err)
	}
	if nightly.runs != 1 || hourly.runs != 0 {
		t.Fatalf("runs: nightly=%d hourly=%d, want only the named job, once", nightly.runs, hourly.runs)
	}
	if !strings.Contains(out, "prune-nightly finished") {
		t.Fatalf("output = %q, want a completion line", out)
	}
}

// With no id it lists the jobs and runs none.
func TestRunScheduledWithoutAnIDListsTheJobs(t *testing.T) {
	job := &countingJob{}
	engine := bootWithSchedule(t, []scheduler.ScheduledJob{{ID: "prune-nightly", Schedule: "0 1 * * *", Job: job}})

	out, err := runScheduled(t, engine)
	if err != nil {
		t.Fatalf("tasker:run: %v", err)
	}
	if !strings.Contains(out, "prune-nightly") || !strings.Contains(out, "0 1 * * *") || job.runs != 0 {
		t.Fatalf("output = %q after %d runs, want the job listed and not run", out, job.runs)
	}
}

// The job's own error is what the operator sees.
func TestRunScheduledReportsTheJobsError(t *testing.T) {
	failure := errors.New("disk full")
	engine := bootWithSchedule(t, []scheduler.ScheduledJob{{ID: "compact", Schedule: "*/15 * * * *", Job: &countingJob{err: failure}}})

	if _, err := runScheduled(t, engine, "compact"); !errors.Is(err, failure) {
		t.Fatalf("err = %v, want the job's error", err)
	}
}

func TestRunScheduledRefusesAnUnknownID(t *testing.T) {
	engine := bootWithSchedule(t, []scheduler.ScheduledJob{{ID: "compact", Schedule: "*/15 * * * *", Job: &countingJob{}}})
	if _, err := runScheduled(t, engine, "compactt"); err == nil || !strings.Contains(err.Error(), "compactt") {
		t.Fatalf("err = %v, want one naming the unknown id", err)
	}
}

// The provider offers the schedule commands, and the v0.7 names still answer.
func TestTheProviderOffersTheScheduleCommands(t *testing.T) {
	engine := bootWithSchedule(t, nil)
	answers := map[string]bool{}
	for _, command := range (&Provider{}).AddCommands() {
		c := command(engine)
		answers[strings.Fields(c.Use)[0]] = true
		for _, alias := range c.Aliases {
			answers[alias] = true
		}
	}
	for _, name := range []string{"schedule:work", "schedule:list", "schedule:run", "schedule:run-once", "tasker:run", "tasker:schedule", "tasker:work"} {
		if !answers[name] {
			t.Errorf("no command answers to %s", name)
		}
	}
}
