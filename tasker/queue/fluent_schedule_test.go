package queue

import (
	"bytes"
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"lemmego.org/app"
	"lemmego.org/tasker/scheduler"
)

// bootWithTasks boots the queue provider with a fluent schedule and the
// given commands.
func bootWithTasks(t *testing.T, tasks func(*scheduler.Schedule), commands ...app.Command) app.AppEngine {
	t.Helper()
	provider := &Provider{
		Configure: func(cfg *Config, _ *app.ConfigContext) {
			cfg.Driver, cfg.DriverName, cfg.DSN, cfg.TablePrefix = "sqlite", "sqlite", ":memory:", "test_tasks_"
			cfg.Workers, cfg.DefaultQueue = map[string]int{"default": 1}, "default"
		},
		Tasks: tasks,
	}
	engine := app.Configure(app.WithProviders([]app.Provider{provider}), app.WithCommands(commands))
	if err := engine.Boot(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = engine.Shutdown(context.Background()) })
	return engine
}

func execute(t *testing.T, cmd *cobra.Command, ctx context.Context, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(args)
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	err := cmd.ExecuteContext(ctx)
	return out.String(), err
}

// pruneCommand is an application command with a flag, to schedule. Two
// tasks may run it at once, so it records under a lock.
func pruneCommand(runs *[]string) app.Command {
	var mu sync.Mutex
	return func(a app.App) *cobra.Command {
		var days int
		cmd := &cobra.Command{
			Use: "posts:prune",
			RunE: func(cmd *cobra.Command, args []string) error {
				mu.Lock()
				*runs = append(*runs, strings.Join(append([]string{cmd.Flag("days").Value.String()}, args...), " "))
				mu.Unlock()
				cmd.Printf("pruned posts older than %d days\n", days)
				return nil
			},
		}
		cmd.Flags().IntVar(&days, "days", 90, "")
		return cmd
	}
}

// A scheduled command runs in the scheduler's process, a fresh copy each
// time: its flags start from their defaults, and its output is the run's.
func TestAScheduledCommandRunsInProcessWithItsArguments(t *testing.T) {
	var runs []string
	engine := bootWithTasks(t, func(s *scheduler.Schedule) {
		s.Command("posts:prune", "--days=30").Hourly()
		s.Command("posts:prune").DailyAt("03:00").Name("prune-default")
	}, pruneCommand(&runs))
	sched := Scheduler(engine)
	ctx := app.ContextWithApp(context.Background(), engine)

	got := sched.Tick(ctx, time.Date(2026, 12, 25, 3, 0, 0, 0, time.UTC))
	if len(got) != 2 {
		t.Fatalf("%d runs at 03:00, want both", len(got))
	}
	if len(runs) != 2 || !(runs[0] == "30" && runs[1] == "90" || runs[0] == "90" && runs[1] == "30") {
		t.Fatalf("the command ran with %q, want --days=30 once and the default once", runs)
	}
	for _, run := range got {
		if !run.InProcess || run.Err != nil || !strings.Contains(run.Output, "pruned posts older than") {
			t.Errorf("run = %+v", run)
		}
	}
	if got[0].ID != "posts:prune --days=30" || got[1].ID != "prune-default" {
		t.Errorf("names = %q, %q", got[0].ID, got[1].ID)
	}
}

// A command no command answers to fails schedule:work and schedule:list
// before anything runs.
func TestAnUnknownScheduledCommandFailsTheScheduleCommands(t *testing.T) {
	engine := bootWithTasks(t, func(s *scheduler.Schedule) { s.Command("posts:prunee").Hourly() })
	// Bounded, so a schedule:work that wrongly starts stops on its own.
	ctx, cancel := context.WithTimeout(app.ContextWithApp(context.Background(), engine), 5*time.Second)
	defer cancel()
	for _, cmd := range []*cobra.Command{ScheduleCommand(engine), ScheduleListCommand(engine), ScheduleRunCommand(engine)} {
		if _, err := execute(t, cmd, ctx); err == nil || !strings.Contains(err.Error(), `no command "posts:prunee"`) {
			t.Errorf("%s: err = %v", cmd.Use, err)
		}
	}
}

// schedule:list shows each task's name, where it runs, its frequency, its
// expression, its zone and its next run by the application's clock.
func TestScheduleListShowsTheTasks(t *testing.T) {
	var runs []string
	engine := bootWithTasks(t, func(s *scheduler.Schedule) {
		s.Job[*noopJob]().DailyAt("09:00").Timezone("Asia/Dhaka").WithoutOverlapping()
		s.Command("posts:prune", "--days=30").Hourly().OnOneRunner()
		s.Call("refresh-sitemap", func(context.Context) error { return nil }).EveryFifteenMinutes().Between("08:00", "18:00")
	}, pruneCommand(&runs))
	engine.Clock().Freeze(time.Date(2026, 12, 25, 10, 20, 0, 0, time.UTC))

	out, err := execute(t, ScheduleListCommand(engine), app.ContextWithApp(context.Background(), engine))
	if err != nil {
		t.Fatal(err)
	}
	t.Log("\n" + out)
	for _, want := range []string{
		"NAME", "NEXT RUN",
		"queue.noopJob", "queue:default", "daily at 09:00 (without overlapping)", "0 9 * * *", "Asia/Dhaka", "2026-12-26 09:00 +06 (in 16h40m)",
		"posts:prune --days=30", "in process", "hourly (on one runner)", "0 * * * *", "2026-12-25 11:00 UTC (in 40m)",
		"refresh-sitemap", "every 15 minutes, between 08:00 and 18:00", "*/15 * * * *", "2026-12-25 10:30 UTC (in 10m)",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("schedule:list does not show %q", want)
		}
	}
}

// schedule:run runs what is due this minute and exits.
func TestScheduleRunRunsWhatIsDueThisMinute(t *testing.T) {
	var ran []string
	engine := bootWithTasks(t, func(s *scheduler.Schedule) {
		s.Call("on-the-hour", func(context.Context) error { ran = append(ran, "on-the-hour"); return nil }).Hourly()
		s.Call("at-nine", func(context.Context) error { ran = append(ran, "at-nine"); return nil }).DailyAt("09:00")
	})
	engine.Clock().Freeze(time.Date(2026, 12, 25, 10, 0, 30, 0, time.UTC))
	out, err := execute(t, ScheduleRunCommand(engine), app.ContextWithApp(context.Background(), engine))
	if err != nil {
		t.Fatal(err)
	}
	if len(ran) != 1 || ran[0] != "on-the-hour" || !strings.Contains(out, "on-the-hour ok") {
		t.Fatalf("ran %v, printed %q", ran, out)
	}
}

// A closure queued for a worker is found by name in the schedule of the
// worker's own process.
func TestAQueuedClosureRunsOnAWorker(t *testing.T) {
	var ran int
	engine := bootWithTasks(t, func(s *scheduler.Schedule) {
		s.Call("warm-cache", func(context.Context) error { ran++; return nil }).Hourly().OnQueue("default")
	})
	job := &scheduler.CallJob{Task: "warm-cache"}
	if err := job.Handle(app.ContextWithApp(context.Background(), engine)); err != nil || ran != 1 {
		t.Fatalf("Handle = %v after %d runs", err, ran)
	}
	missing := &scheduler.CallJob{Task: "nope"}
	if err := missing.Handle(app.ContextWithApp(context.Background(), engine)); err == nil || !strings.Contains(err.Error(), `"nope"`) {
		t.Fatalf("an unknown closure: %v", err)
	}
}

// Provider.Schedule, the v0.7 field, keeps working beside Tasks.
func TestTheV07ScheduleAndTasksTogether(t *testing.T) {
	provider := &Provider{
		Configure: func(cfg *Config, _ *app.ConfigContext) {
			cfg.Driver, cfg.DriverName, cfg.DSN, cfg.TablePrefix = "sqlite", "sqlite", ":memory:", "test_both_"
			cfg.Workers, cfg.DefaultQueue = map[string]int{"default": 1}, "default"
		},
		Schedule: func(app.App) []scheduler.ScheduledJob {
			return []scheduler.ScheduledJob{{ID: "rollup", Schedule: "5 0 * * 1", Job: &noopJob{}}}
		},
		Tasks: func(s *scheduler.Schedule) { s.Call("sitemap", func(context.Context) error { return nil }).Daily() },
	}
	engine := app.Configure(app.WithProviders([]app.Provider{provider}))
	if err := engine.Boot(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = engine.Shutdown(context.Background()) })
	jobs := Scheduler(engine).List()
	if len(jobs) != 2 || jobs[0].ID != "rollup" || jobs[0].Schedule != "5 0 * * 1" || jobs[0].Location != time.Local || jobs[1].ID != "sitemap" {
		t.Fatalf("List() = %+v", jobs)
	}
}

// A mistake in the schedule fails boot, with every mistake listed.
func TestAMistakeInTheScheduleFailsBoot(t *testing.T) {
	provider := &Provider{
		Configure: func(cfg *Config, _ *app.ConfigContext) {
			cfg.Driver, cfg.DriverName, cfg.DSN, cfg.TablePrefix = "sqlite", "sqlite", ":memory:", "test_bad_"
		},
		Tasks: func(s *scheduler.Schedule) {
			s.Call("a", func(context.Context) error { return nil }).DailyAt("24:00")
			s.Call("b", func(context.Context) error { return nil }).Timezone("Asia/Dhakka")
		},
	}
	engine := app.Configure(app.WithProviders([]app.Provider{provider}))
	err := engine.Boot()
	t.Cleanup(func() { _ = engine.Shutdown(context.Background()) })
	if err == nil || !strings.Contains(err.Error(), `"24:00"`) || !strings.Contains(err.Error(), "Asia/Dhakka") {
		t.Fatalf("Boot = %v, want both mistakes", err)
	}
}
