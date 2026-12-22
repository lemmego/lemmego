package cmd

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"

	"lemmego.org/tasker"
	"lemmego.org/tasker/supervisor"
)

// WorkOption changes how WorkCommand runs its supervisor.
type WorkOption func(*supervisor.Config)

// WithSupervisorConfig starts the worker from base rather than
// supervisor.DefaultConfig: its heartbeat, requeue and prune timings and its
// autoscaling. The queues and their worker counts still come from the
// command's --queue and --workers flags.
//
// The queue provider passes the application's TASKER_* timings this way.
// Without it, the worker process — the one that runs jobs and reaps the
// stale ones — ran on the defaults whatever TASKER_REQUEUE_SEC said.
func WithSupervisorConfig(base supervisor.Config) WorkOption {
	return func(cfg *supervisor.Config) {
		queues := cfg.Queues
		*cfg = base
		cfg.Queues = queues
	}
}

func WorkCommand(mgr *tasker.Manager, opts ...WorkOption) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "tasker:work",
		Short: "Start the tasker worker",
		Run: func(cmd *cobra.Command, args []string) {
			if mgr == nil {
				slog.Error("no tasker manager configured")
				os.Exit(1)
			}

			cfg := workConfig(cmd, opts)

			sup := supervisor.New(mgr, cfg)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			if err := sup.Start(ctx); err != nil {
				slog.Error("failed to start supervisor", "error", err)
				os.Exit(1)
			}

			slog.Info("tasker worker started", "lease", cfg.RequeueTimeout, "requeue_interval", cfg.RequeueInterval)

			sigCh := make(chan os.Signal, 1)
			signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
			<-sigCh

			slog.Info("shutting down tasker worker")
			sup.Stop(ctx)
		},
	}

	cmd.Flags().StringSliceP("queue", "q", []string{"default"}, "Queues to listen on")
	cmd.Flags().IntP("workers", "w", 3, "Number of workers per queue")

	return cmd
}

// workConfig is the supervisor configuration the command runs: its options
// applied over the defaults, and the queues from its flags.
func workConfig(cmd *cobra.Command, opts []WorkOption) supervisor.Config {
	queues, _ := cmd.Flags().GetStringSlice("queue")
	workers, _ := cmd.Flags().GetInt("workers")

	cfg := supervisor.DefaultConfig()
	cfg.Queues = make(map[tasker.QueueName]supervisor.QueueConfig)

	for _, q := range queues {
		cfg.Queues[tasker.QueueName(q)] = supervisor.QueueConfig{
			MaxWorkers: workers,
			MinWorkers: 1,
		}
	}

	if len(cfg.Queues) == 0 {
		cfg.Queues["default"] = supervisor.QueueConfig{
			MaxWorkers: workers,
			MinWorkers: 1,
		}
	}
	for _, opt := range opts {
		opt(&cfg)
	}
	return cfg
}
