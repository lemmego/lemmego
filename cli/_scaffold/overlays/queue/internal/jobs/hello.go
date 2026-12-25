package jobs

import (
	"context"
	"log/slog"
)

// Hello is an example job. Dispatch one from a handler:
//
//	if _, err := queue.Dispatch(c, &jobs.Hello{Name: "Ada"}); err != nil {
//		return err
//	}
//
// and a worker — `lemmego run tasker:work`, or the web process's own — runs
// it. A job is a type in this package whose pointer has
// Handle(context.Context) error; its exported fields are its payload. Add one
// and run `lemmego generate`: jobs_gen.go registers every job here, so each
// process that can dispatch a job can also run it. The job's context carries
// the application, so it reaches the database and configuration from ctx.
type Hello struct {
	Name string `json:"name"`
}

// Handle runs the job.
func (j *Hello) Handle(ctx context.Context) error {
	slog.InfoContext(ctx, "hello from the queue", "name", j.Name)
	return nil
}
