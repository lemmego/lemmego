package queue

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"lemmego.org/app"
	"lemmego.org/clock"
	"lemmego.org/tasker/scheduler"
)

// Scheduler returns the recurring-task scheduler, or nil if none was
// configured.
//
// It is registered in the container whenever Provider.Tasks or
// Provider.Schedule is set, so a handler, a command or a test can inspect
// what is scheduled — Tasks() is the honest answer to "what runs on a timer
// here", which is otherwise a grep.
func Scheduler(a app.App) *scheduler.Scheduler {
	sched, _ := a.Services().Lookup[*scheduler.Scheduler]()
	return sched
}

// buildScheduler loads the application's recurring tasks.
//
// It does not start anything. A scheduler that started wherever it was
// constructed would run in every web process and every worker, so an hourly job
// would fire once per instance — and nothing about that failure is visible from
// inside one process. Starting is the dedicated command's job, and running
// exactly one of those is a deployment decision the framework cannot make
// (OnOneRunner covers the tasks that must not run twice when it is made
// differently).
func (p *Provider) buildScheduler(a app.App) (*scheduler.Scheduler, error) {
	if p.Schedule == nil && p.Tasks == nil {
		return nil, nil
	}

	p.mu.RLock()
	mgr := p.manager
	p.mu.RUnlock()
	if mgr == nil {
		return nil, nil
	}

	var appClock *clock.Clock
	if a != nil {
		appClock = a.Clock()
	}
	sched := scheduler.New(mgr, scheduler.WithClock(appClock))
	plan := scheduler.NewSchedule(a)
	if p.Schedule != nil {
		for _, job := range p.Schedule(a) {
			plan.Add(job)
		}
	}
	if p.Tasks != nil {
		p.Tasks(plan)
	}
	// A malformed cron expression, an unknown time zone or two tasks with
	// one name is a startup failure, not a task that silently never runs.
	if err := sched.Load(plan); err != nil {
		return nil, err
	}

	p.mu.Lock()
	p.scheduler = sched
	p.mu.Unlock()
	return sched, nil
}

// checkCommands fails when a scheduled command names no command of the
// application, which can only be known once every provider has added its
// commands.
func checkCommands(a app.App, sched *scheduler.Scheduler) error {
	return sched.Check(func(name string) bool {
		_, ok := app.LookupCommand(a, name)
		return ok
	})
}

// ScheduleCommand runs the scheduler in the foreground: schedule:work, also
// answering to its v0.7 name, tasker:schedule.
//
// One process, by design. Two of these run every task twice, except the
// tasks marked OnOneRunner, which take a lock per firing; run it as a single
// replica, or mark the tasks that must not run twice.
func ScheduleCommand(a app.App) *cobra.Command {
	return &cobra.Command{
		Use:     "schedule:work",
		Aliases: []string{"tasker:schedule"},
		Short:   "Run the scheduler: dispatch and run the recurring tasks on time",
		Long: "Runs the tasks declared in queue.Provider.Tasks (and Schedule) on their " +
			"frequencies: jobs are dispatched onto the queue for the workers, commands " +
			"and closures run in this process. Run exactly one of it, or mark the tasks " +
			"that must not run twice OnOneRunner.",
		RunE: func(cmd *cobra.Command, args []string) error {
			sched := Scheduler(a)
			if sched == nil {
				return errors.New("queue: nothing is scheduled; set queue.Provider.Tasks")
			}
			tasks := sched.Tasks()
			if len(tasks) == 0 {
				return errors.New("queue: the scheduler has no tasks")
			}
			if err := checkCommands(a, sched); err != nil {
				return err
			}

			// From the command's context, which carries the application, so
			// a dispatch middleware, a run listener or an event listener can
			// tell which one scheduled the task.
			parent := cmd.Context()
			if parent == nil {
				parent = app.ContextWithApp(context.Background(), a)
			}
			ctx, cancel := context.WithCancel(parent)
			defer cancel()

			if err := sched.Start(ctx); err != nil {
				return fmt.Errorf("queue: the scheduler failed to start: %w", err)
			}
			for _, task := range tasks {
				slog.Info("queue: scheduled", "task", task.Name, "frequency", task.Description,
					"schedule", task.Expression, "timezone", task.Location.String(), "next", task.Next)
			}

			signals := make(chan os.Signal, 1)
			signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM)
			select {
			case <-signals:
			case <-ctx.Done():
			}

			slog.Info("queue: stopping the scheduler")
			stopCtx, stop := context.WithTimeout(context.Background(), 30*time.Second)
			defer stop()
			if err := sched.Stop(stopCtx); err != nil {
				slog.Error("queue: the scheduler did not stop cleanly", "error", err)
			}
			return nil
		},
	}
}

// ScheduleListCommand prints every task: its name, its frequency, its time
// zone and its next run by the application's clock.
func ScheduleListCommand(a app.App) *cobra.Command {
	return &cobra.Command{
		Use:   "schedule:list",
		Short: "List the scheduled tasks and when each runs next",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			sched := Scheduler(a)
			if sched == nil {
				return errors.New("queue: nothing is scheduled; set queue.Provider.Tasks")
			}
			writeSchedule(cmd, sched.Tasks(), a.Clock().Now())
			return checkCommands(a, sched)
		},
	}
}

func writeSchedule(cmd *cobra.Command, tasks []scheduler.TaskInfo, now time.Time) {
	w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "NAME\tRUNS\tFREQUENCY\tCRON\tTIMEZONE\tNEXT RUN")
	for _, task := range tasks {
		runs := "in process"
		if task.Queued {
			queue := string(task.Queue)
			if queue == "" {
				queue = "default"
			}
			runs = "queue:" + queue
		}
		frequency := task.Description
		if len(task.Conditions) > 0 {
			frequency += ", " + strings.Join(task.Conditions, ", ")
		}
		var flags []string
		if task.WithoutOverlapping {
			flags = append(flags, "without overlapping")
		}
		if task.OnOneRunner {
			flags = append(flags, "on one runner")
		}
		if len(flags) > 0 {
			frequency += " (" + strings.Join(flags, ", ") + ")"
		}
		next := "never"
		if !task.Next.IsZero() {
			local := task.Next.In(task.Location)
			next = local.Format("2006-01-02 15:04 MST") + " (in " + until(task.Next.Sub(now)) + ")"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", task.Name, runs, frequency, task.Expression, task.Location, next)
	}
	_ = w.Flush()
}

// until reads a duration the way a person would: 3h12m, 4d2h.
func until(d time.Duration) string {
	d = d.Round(time.Minute)
	if d < time.Minute {
		return "under a minute"
	}
	days := d / (24 * time.Hour)
	d -= days * 24 * time.Hour
	hours := d / time.Hour
	minutes := (d - hours*time.Hour) / time.Minute
	switch {
	case days > 0:
		return fmt.Sprintf("%dd%dh", days, hours)
	case hours > 0:
		return fmt.Sprintf("%dh%dm", hours, minutes)
	default:
		return fmt.Sprintf("%dm", minutes)
	}
}

// ScheduleRunCommand runs the tasks due in the current minute, once, and
// exits — for a platform whose own cron starts a process every minute
// instead of keeping schedule:work running. It waits for the runs it
// started.
func ScheduleRunCommand(a app.App) *cobra.Command {
	return &cobra.Command{
		Use:   "schedule:run",
		Short: "Run the tasks due this minute once, then exit (for an external cron)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			sched := Scheduler(a)
			if sched == nil {
				return errors.New("queue: nothing is scheduled; set queue.Provider.Tasks")
			}
			if err := checkCommands(a, sched); err != nil {
				return err
			}
			ctx := cmd.Context()
			if ctx == nil {
				ctx = app.ContextWithApp(context.Background(), a)
			}
			runs := sched.RunDue(ctx)
			var failed []error
			for _, run := range runs {
				status := "ok"
				if run.Err != nil {
					status = "failed: " + run.Err.Error()
					failed = append(failed, fmt.Errorf("%s: %w", run.ID, run.Err))
				}
				cmd.Printf("%s %s (%s)\n", run.ID, status, run.Duration.Round(time.Millisecond))
			}
			if len(runs) == 0 {
				cmd.Println("nothing is due this minute")
			}
			return errors.Join(failed...)
		},
	}
}

// RunScheduledCommand runs one scheduled task now, in this process, and
// lists them when given no name: schedule:run-once, also answering to its
// v0.7 name, tasker:run.
//
// The operator's handle on the schedule: one task run by hand, without a
// command per task. It calls a job's Handle directly rather than
// dispatching it, so it needs no worker and reports the job's own error,
// and it does not stand in for the scheduler: nothing it runs is recorded
// as a firing, and no lock or condition applies.
func RunScheduledCommand(a app.App) *cobra.Command {
	return &cobra.Command{
		Use:     "schedule:run-once [name]",
		Aliases: []string{"tasker:run"},
		Short:   "Run one scheduled task now, or list the scheduled tasks",
		Args:    cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			sched := Scheduler(a)
			if sched == nil {
				return fmt.Errorf("queue: nothing is scheduled; set queue.Provider.Tasks")
			}
			if len(args) == 0 {
				for _, job := range sched.List() {
					cmd.Printf("%-36s %s\n", job.ID, job.Schedule)
				}
				return nil
			}
			ctx := cmd.Context()
			if ctx == nil {
				ctx = app.ContextWithApp(context.Background(), a)
			}
			for _, job := range sched.List() {
				if job.ID != args[0] {
					continue
				}
				started := time.Now()
				var out bytes.Buffer
				err := sched.RunNow(ctx, job.ID, &out)
				if out.Len() > 0 {
					cmd.Print(out.String())
				}
				if err != nil {
					return fmt.Errorf("queue: %s failed: %w", job.ID, err)
				}
				cmd.Printf("%s finished in %s\n", job.ID, time.Since(started).Round(time.Millisecond))
				return nil
			}
			return fmt.Errorf("queue: no scheduled task %q; run schedule:list to list them", args[0])
		},
	}
}
