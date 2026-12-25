package scheduler

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"reflect"
	"sync"

	"lemmego.org/app"
	"lemmego.org/tasker"
)

// CommandJob runs one of the application's console commands — the work of
// a Command task, as a value. The scheduler calls its Handle in its own
// process, or queues it for a worker when the task is OnQueue.
type CommandJob struct {
	Name string   `json:"name"`
	Args []string `json:"args,omitempty"`

	// output is what the command printed, kept for the run's record.
	output *bytes.Buffer
}

// maxOutput is how much of a command's output a run keeps.
const maxOutput = 8 << 10

// Handle builds a fresh copy of the command from the application on ctx and
// executes it with Args, returning its error.
func (j *CommandJob) Handle(ctx context.Context) error {
	a, ok := app.FromContext(ctx)
	if !ok {
		return fmt.Errorf("scheduler: command %q: the context carries no application", j.Name)
	}
	command, ok := app.LookupCommand(a, j.Name)
	if !ok {
		return fmt.Errorf("scheduler: no command %q; `lemmego run --help` lists them", j.Name)
	}
	out := j.output
	if out == nil {
		out = &bytes.Buffer{}
	}
	command.SetOut(out)
	command.SetErr(out)
	command.SetArgs(append([]string{}, j.Args...))
	command.SilenceUsage = true
	command.SilenceErrors = true
	return command.ExecuteContext(ctx)
}

// CallJob runs a closure a Schedule declared with Call, found by its name —
// the work of a Call task, as a value. A worker finds the closure in the
// schedule its own process built.
type CallJob struct {
	Task string `json:"task"`
}

// Handle finds the closure named Task in the scheduler of the application on
// ctx and calls it.
func (j *CallJob) Handle(ctx context.Context) error {
	a, ok := app.FromContext(ctx)
	if !ok {
		return fmt.Errorf("scheduler: closure %q: the context carries no application", j.Task)
	}
	sched, ok := app.Lookup[*Scheduler](a)
	if !ok || sched == nil {
		return fmt.Errorf("scheduler: closure %q: this application has no scheduler", j.Task)
	}
	e := sched.entry(j.Task)
	if e == nil || e.fn == nil {
		return fmt.Errorf("scheduler: no closure named %q in this process's schedule", j.Task)
	}
	return e.fn(ctx)
}

var registerFrameworkJobs = sync.OnceFunc(func() {
	if !tasker.Registered[*CommandJob]() {
		tasker.Register[*CommandJob]()
	}
	if !tasker.Registered[*CallJob]() {
		tasker.Register[*CallJob]()
	}
})

// registerScheduledKind makes sure a worker can decode what the scheduler
// queues for a ScheduledJob.
//
// The scheduler only enqueues; a worker rebuilds each job from its kind
// through the job registry. A scheduled job nobody registered was queued on
// every firing and failed permanently on every one, and nothing at startup
// said so. This runs in every process, the workers included, because the
// queue provider builds the schedule in each.
//
// The factory returns a shallow copy of the scheduled value, which is what
// the scheduler dispatches, so unexported dependencies such as an app.App
// the job was built with survive the trip that JSON alone would drop. A type
// the application registered itself is left alone.
//
// A job that is not a non-nil pointer to a struct fails startup instead.
// The worker decodes into what the factory returns, and a value cannot be
// decoded into, so such a job could never run.
func registerScheduledKind(job ScheduledJob) error {
	value := reflect.ValueOf(job.Job)
	if job.Job == nil || value.Kind() != reflect.Pointer || value.IsNil() || value.Elem().Kind() != reflect.Struct {
		return fmt.Errorf("Job must be a non-nil pointer to a struct, got %T", job.Job)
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

// PanicError is a run that panicked, recovered so the scheduler keeps
// running every other task.
type PanicError struct {
	Value any
	Stack []byte
}

func (e *PanicError) Error() string { return fmt.Sprintf("scheduler: the task panicked: %v", e.Value) }

var errNoManager = errors.New("the scheduler has no queue to dispatch to")
