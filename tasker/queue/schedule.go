package queue

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"reflect"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"lemmego.org/app"
	"lemmego.org/tasker"
	"lemmego.org/tasker/scheduler"
)

// Scheduler returns the recurring-job scheduler, or nil if none was configured.
//
// It is registered in the container whenever Provider.Schedule is set, so a
// handler or a command can inspect what is scheduled — List() is the honest
// answer to "what runs on a timer here", which is otherwise a grep.
func Scheduler(a app.App) *scheduler.Scheduler {
	sched, _ := a.Services().Lookup[*scheduler.Scheduler]()
	return sched
}

// buildScheduler registers the application's recurring jobs.
//
// It does not start anything. A scheduler that started wherever it was
// constructed would run in every web process and every worker, so an hourly job
// would fire once per instance — and nothing about that failure is visible from
// inside one process. Starting is the dedicated command's job, and running
// exactly one of those is a deployment decision the framework cannot make.
func (p *Provider) buildScheduler(a app.App) (*scheduler.Scheduler, error) {
	if p.Schedule == nil {
		return nil, nil
	}

	p.mu.RLock()
	mgr := p.manager
	p.mu.RUnlock()
	if mgr == nil {
		return nil, nil
	}

	sched := scheduler.New(mgr)
	for _, job := range p.Schedule(a) {
		if err := registerScheduledKind(job); err != nil {
			return nil, err
		}
		if err := sched.Register(job); err != nil {
			// A malformed cron expression is a startup failure, not a job that
			// silently never runs. The alternative is discovering on Tuesday
			// that Monday's rollup has never fired.
			return nil, err
		}
	}

	p.mu.Lock()
	p.scheduler = sched
	p.mu.Unlock()
	return sched, nil
}

// registerScheduledKind makes sure a worker can decode what the scheduler
// queues.
//
// The scheduler only enqueues; a worker rebuilds each job from its kind
// through the job registry. A scheduled job nobody registered was queued on
// every firing and failed permanently on every one — "no job registered for
// kind" in the worker's log, every minute for a minute's schedule — and
// nothing at startup said so. This runs in every process, the workers
// included, because buildScheduler does.
//
// The factory returns a shallow copy of the scheduled value, which is what
// the scheduler dispatches, so unexported dependencies such as an app.App
// the job was built with survive the trip that JSON alone would drop. The
// payload is then decoded over the copy as usual. A type the application
// registered itself — queue.Register, or a RegisterJob factory that makes it
// — is left alone: its registration is a decision somebody wrote down.
//
// A job that is not a non-nil pointer to a struct fails startup instead.
// The worker decodes into what the factory returns, and a value cannot be
// decoded into, so such a job could never run.
func registerScheduledKind(job scheduler.ScheduledJob) error {
	value := reflect.ValueOf(job.Job)
	if job.Job == nil || value.Kind() != reflect.Pointer || value.IsNil() || value.Elem().Kind() != reflect.Struct {
		return fmt.Errorf("scheduled job %q: Job must be a non-nil pointer to a struct, got %T", job.ID, job.Job)
	}
	if _, registered := tasker.KindOf(job.Job); registered {
		return nil
	}
	// Registered under its v0.7 kind, as it was before v0.8, so a v0.7
	// worker still runs what this scheduler queues during a rolling deploy.
	kind := fmt.Sprintf("%T", job.Job)
	prototype := value.Elem()
	tasker.RegisterJob(kind, func() tasker.Job {
		clone := reflect.New(prototype.Type())
		clone.Elem().Set(prototype)
		return clone.Interface().(tasker.Job)
	})
	return nil
}

// ScheduleCommand runs the scheduler in the foreground.
//
// One process, deliberately. tasker's scheduler has no leader election, so two
// of these dispatch every job twice. Run it as a single replica; for jobs where
// a double dispatch would be harmful anyway — a weekly rollup, an email — take a
// cache lock inside the job as well, because "exactly one process" is a promise
// a deployment makes and occasionally breaks.
func ScheduleCommand(a app.App) *cobra.Command {
	return &cobra.Command{
		Use:   "tasker:schedule",
		Short: "Run the recurring-job scheduler",
		Long: "Dispatches the jobs registered in queue.Provider.Schedule onto the queue " +
			"on their cron expressions. Workers execute them; this process only " +
			"dispatches, so run exactly one of it.",
		Run: func(cmd *cobra.Command, args []string) {
			sched := Scheduler(a)
			if sched == nil {
				slog.Error("queue: nothing is scheduled; set queue.Provider.Schedule")
				os.Exit(1)
			}

			jobs := sched.List()
			if len(jobs) == 0 {
				slog.Error("queue: the scheduler has no jobs registered")
				os.Exit(1)
			}

			// From the command's context, which carries the application, so
			// a dispatch middleware or a run listener can tell which one
			// scheduled the job.
			parent := cmd.Context()
			if parent == nil {
				parent = app.ContextWithApp(context.Background(), a)
			}
			ctx, cancel := context.WithCancel(parent)
			defer cancel()

			if err := sched.Start(ctx); err != nil {
				slog.Error("queue: the scheduler failed to start", "error", err)
				os.Exit(1)
			}
			for _, job := range jobs {
				slog.Info("queue: scheduled", "id", job.ID, "schedule", job.Schedule, "queue", job.Queue)
			}

			signals := make(chan os.Signal, 1)
			signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM)
			<-signals

			slog.Info("queue: stopping the scheduler")
			if err := sched.Stop(context.Background()); err != nil {
				slog.Error("queue: the scheduler did not stop cleanly", "error", err)
			}
		},
	}
}

// RunScheduledCommand runs one scheduled job now, in this process, and lists
// them when given no id.
//
// The operator's handle on the schedule: one scheduled job run by hand,
// without a command per job. It calls the
// job's Handle directly rather than dispatching it, so it needs no worker and
// reports the job's own error, and it does not stand in for the scheduler:
// nothing it runs is recorded as a firing.
func RunScheduledCommand(a app.App) *cobra.Command {
	return &cobra.Command{
		Use:   "tasker:run [id]",
		Short: "Run one scheduled job now, or list the scheduled jobs",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			sched := Scheduler(a)
			if sched == nil {
				return fmt.Errorf("queue: nothing is scheduled; set queue.Provider.Schedule")
			}
			jobs := sched.List()
			if len(args) == 0 {
				for _, job := range jobs {
					cmd.Printf("%-36s %s\n", job.ID, job.Schedule)
				}
				return nil
			}
			for _, job := range jobs {
				if job.ID == args[0] {
					started := time.Now()
					if err := job.Job.Handle(cmd.Context()); err != nil {
						return fmt.Errorf("queue: %s failed: %w", job.ID, err)
					}
					cmd.Printf("%s finished in %s\n", job.ID, time.Since(started).Round(time.Millisecond))
					return nil
				}
			}
			return fmt.Errorf("queue: no scheduled job %q; run tasker:run with no id to list them", args[0])
		},
	}
}
