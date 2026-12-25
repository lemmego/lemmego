package scheduler

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"

	"lemmego.org/app"
	"lemmego.org/tasker"
)

// Schedule is the list of recurring tasks an application declares, built
// once at boot by the function given to queue.Provider.Tasks:
//
//	func Register(s *scheduler.Schedule) {
//	    s.Job[*jobs.PruneDrafts]().DailyAt("03:00").Timezone("Europe/Paris")
//	    s.Command("posts:prune", "--days=30").Hourly().WithoutOverlapping()
//	    s.Call("refresh-sitemap", seo.RefreshSitemap).EveryFifteenMinutes().OnOneRunner()
//	    s.Job[*jobs.SyncStripe]().Cron("*/5 * * * *")
//	}
//
// Building it only records: nothing is parsed per tick and nothing is
// discovered at run time. A mistake — "25:00", an unknown time zone, two
// tasks with one name — is collected and fails boot with the whole list.
type Schedule struct {
	app   app.App
	tasks []*Task
	errs  []error
}

// NewSchedule returns an empty schedule for a. a may be nil outside an
// application, in a unit test of the schedule itself.
func NewSchedule(a app.App) *Schedule { return &Schedule{app: a} }

// App is the application the schedule is built for, for a task value that
// needs it:
//
//	s.Job(&jobs.Digest{Mailer: mail.From(s.App())}).Daily()
func (s *Schedule) App() app.App { return s.app }

// Tasks returns the tasks declared so far, in order.
func (s *Schedule) Tasks() []*Task { return append([]*Task(nil), s.tasks...) }

// Job schedules a queued job. On each firing the job is dispatched onto
// the queue and a worker runs it, as any other job:
//
//	s.Job[*jobs.PruneDrafts]().Daily()
//	s.Job(&jobs.Report{Kind: "weekly"}).WeeklyOn(time.Monday, "08:00")
//
// Without a value the job is J's zero value (a new *T for a pointer type).
// A job type nobody registered is registered here, so a worker in a process
// that builds this schedule can decode it; given a value, a worker starts
// from a copy of it, so dependencies the value was built with survive.
func (s *Schedule) Job[J tasker.Job](value ...J) *Task {
	var job J
	if len(value) > 0 {
		job = value[0]
	} else if typ := reflect.TypeFor[J](); typ.Kind() == reflect.Pointer {
		job = reflect.New(typ.Elem()).Interface().(J)
	}
	t := s.add(&Task{kind: KindJob, job: job, name: jobName(reflect.TypeFor[J]())})
	t.register = func() error { return registerJob[J](job, len(value) > 0) }
	return t
}

// Command schedules one of the application's console commands, by its name
// and arguments, as `lemmego run name args...` would run it:
//
//	s.Command("posts:prune", "--days=30").Hourly()
//
// It runs in the scheduler's process, a fresh copy of the command each time,
// unless OnQueue sends it to a worker. A name no command answers to fails
// when the scheduler starts.
func (s *Schedule) Command(name string, args ...string) *Task {
	line := strings.TrimSpace(strings.Join(append([]string{name}, args...), " "))
	return s.add(&Task{kind: KindCommand, job: &CommandJob{Name: name, Args: args}, name: line})
}

// Call schedules a function. name identifies it in logs, locks, the
// dashboard and schedule:list, and must be unique:
//
//	s.Call("refresh-sitemap", seo.RefreshSitemap).EveryFifteenMinutes()
//
// It runs in the scheduler's process unless OnQueue sends it to a worker,
// which finds the function by name in the same schedule, built in its own
// process.
func (s *Schedule) Call(name string, fn func(ctx context.Context) error) *Task {
	t := s.add(&Task{kind: KindCall, job: &CallJob{Task: name}, name: name, fn: fn})
	if fn == nil {
		t.fail(errors.New("Call needs a function"))
	}
	if strings.TrimSpace(name) == "" {
		t.fail(errors.New("Call needs a name"))
	}
	return t
}

// Add schedules a ScheduledJob as written, the v0.7 form: its ID is the
// task's name, its Schedule the cron expression, read in time.Local unless
// it names a zone with CRON_TZ= or Location is set.
//
//	s.Add(scheduler.ScheduledJob{ID: "rollup", Schedule: "5 0 * * 1", Job: &jobs.Rollup{}})
//
// The fluent methods apply to it as to any task.
func (s *Schedule) Add(job ScheduledJob) *Task {
	t := s.add(&Task{kind: KindJob, job: job.Job, name: job.ID, raw: job.Schedule, loc: job.Location,
		legacy: true, queue: job.Queue, opts: job.Opts})
	if job.Location == nil {
		t.loc = time.Local
	}
	if job.Schedule == "" {
		t.fail(errors.New("Schedule is empty"))
	}
	t.register = func() error { return registerScheduledKind(job) }
	return t
}

func (s *Schedule) add(t *Task) *Task {
	t.schedule = s
	t.loc = time.UTC
	t.fields = [5]string{"*", "*", "*", "*", "*"}
	s.tasks = append(s.tasks, t)
	return t
}

// Err is every mistake in the schedule, joined, or nil.
func (s *Schedule) Err() error {
	errs := append([]error(nil), s.errs...)
	seen := map[string]bool{}
	for _, t := range s.tasks {
		errs = append(errs, t.errs...)
		if seen[t.name] {
			errs = append(errs, fmt.Errorf("scheduler: two tasks are named %q; give one a Name", t.name))
		}
		seen[t.name] = true
	}
	return errors.Join(errs...)
}

// TaskKind is what a task runs.
type TaskKind string

const (
	KindJob     TaskKind = "job"
	KindCommand TaskKind = "command"
	KindCall    TaskKind = "call"
)

// Task is one entry of a Schedule, a fluent builder. Its frequency methods
// set fields of a five-field cron expression, so they compose:
// DailyAt("08:00").Weekdays() is "0 8 * * 1-5".
type Task struct {
	schedule *Schedule
	kind     TaskKind
	name     string
	job      tasker.Job
	fn       func(ctx context.Context) error
	register func() error

	fields [5]string // minute, hour, day of month, month, day of week
	raw    string    // a Cron expression, used as written
	loc    *time.Location
	legacy bool

	queue     tasker.QueueName
	queued    bool // a command or a closure sent to a worker
	opts      []tasker.DispatchOpt
	filters   []filter
	overlap   time.Duration // > 0: WithoutOverlapping, the lock's expiry
	oneRunner bool

	before    []func(ctx context.Context)
	after     []func(ctx context.Context, r Run)
	onSuccess []func(ctx context.Context, r Run)
	onFailure []func(ctx context.Context, r Run)

	errs []error
}

type filter struct {
	about string
	pass  func(ctx context.Context, local time.Time) bool
}

func (t *Task) fail(err error) {
	t.errs = append(t.errs, fmt.Errorf("scheduler: task %q: %w", t.name, err))
}

// Name names the task in logs, locks, the dashboard and schedule:list. A
// job is named after its type (jobs.PruneDrafts), a command after its line
// and a closure after the name Call was given.
func (t *Task) Name(name string) *Task {
	if strings.TrimSpace(name) == "" {
		t.fail(errors.New("Name is empty"))
		return t
	}
	t.name = name
	if call, ok := t.job.(*CallJob); ok {
		call.Task = name
	}
	return t
}

// Timezone reads the task's times on name's wall clock — "Asia/Dhaka",
// "America/New_York" — instead of UTC. Daylight-saving changes follow that
// zone: see the package documentation for what a task at a skipped or
// repeated time does.
func (t *Task) Timezone(name string) *Task {
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.fail(fmt.Errorf("Timezone(%q): %w", name, err))
		return t
	}
	t.loc = loc
	return t
}

// In is Timezone for a *time.Location already loaded.
func (t *Task) In(loc *time.Location) *Task {
	if loc == nil {
		t.fail(errors.New("In(nil)"))
		return t
	}
	t.loc = loc
	return t
}

// OnQueue dispatches the task's job onto the named queue. For a command or
// a closure it also means "run it on a worker": each firing queues a
// CommandJob or a CallJob, with the queue's retries and dashboard, instead
// of running it in the scheduler's process.
func (t *Task) OnQueue(name string) *Task {
	t.queue = tasker.QueueName(name)
	if t.kind != KindJob {
		t.queued = true
	}
	return t
}

// WithoutOverlapping skips a firing while the task's previous run is still
// going. The lock is taken through the queue's driver (or the scheduler's
// Locker), so it holds across processes; it expires after expires (24 hours
// when omitted), so a run that died holding it blocks the task for that
// long at most.
//
// A queued job holds it from its dispatch until a worker finishes it, so a
// slow job is not queued again behind itself.
func (t *Task) WithoutOverlapping(expires ...time.Duration) *Task {
	t.overlap = 24 * time.Hour
	if len(expires) > 0 && expires[0] > 0 {
		t.overlap = expires[0]
	}
	return t
}

// OnOneRunner runs each firing in one process when several schedulers run
// the same schedule — two replicas for availability — by taking a lock for
// that minute through the queue's driver. The others skip it.
func (t *Task) OnOneRunner() *Task {
	t.oneRunner = true
	return t
}

// OnOneServer is OnOneRunner.
func (t *Task) OnOneServer() *Task { return t.OnOneRunner() }

// When runs the task only when fn reports true at the firing.
func (t *Task) When(fn func(ctx context.Context) bool) *Task {
	if fn == nil {
		return t
	}
	t.filters = append(t.filters, filter{about: "when", pass: func(ctx context.Context, _ time.Time) bool { return fn(ctx) }})
	return t
}

// Skip skips the task when fn reports true at the firing.
func (t *Task) Skip(fn func(ctx context.Context) bool) *Task {
	if fn == nil {
		return t
	}
	t.filters = append(t.filters, filter{about: "skip", pass: func(ctx context.Context, _ time.Time) bool { return !fn(ctx) }})
	return t
}

// Environments runs the task only where APP_ENV is one of envs.
func (t *Task) Environments(envs ...string) *Task {
	t.filters = append(t.filters, filter{about: "in " + strings.Join(envs, ", "), pass: func(ctx context.Context, _ time.Time) bool {
		a, ok := app.FromContext(ctx)
		if !ok && t.schedule != nil {
			a, ok = t.schedule.app, t.schedule.app != nil
		}
		if !ok || a.Config() == nil {
			return false
		}
		for _, env := range envs {
			if a.Config().Env == env {
				return true
			}
		}
		return false
	}})
	return t
}

// Between runs the task only from start to end, "HH:MM" on its time zone's
// wall clock, both included. An end before the start spans midnight:
// Between("22:00", "06:00") is the night.
func (t *Task) Between(start, end string) *Task {
	return t.between(start, end, true)
}

// UnlessBetween skips the task from start to end, "HH:MM", both included.
func (t *Task) UnlessBetween(start, end string) *Task {
	return t.between(start, end, false)
}

func (t *Task) between(start, end string, inside bool) *Task {
	from, err1 := clockMinutes(start)
	to, err2 := clockMinutes(end)
	if err := errors.Join(err1, err2); err != nil {
		t.fail(err)
		return t
	}
	about := "between " + start + " and " + end
	if !inside {
		about = "except " + about
	}
	t.filters = append(t.filters, filter{about: about, pass: func(_ context.Context, local time.Time) bool {
		m := local.Hour()*60 + local.Minute()
		in := from <= m && m <= to
		if from > to {
			in = m >= from || m <= to
		}
		return in == inside
	}})
	return t
}

// Before runs fn before each run, in the scheduler's process.
func (t *Task) Before(fn func(ctx context.Context)) *Task {
	if fn != nil {
		t.before = append(t.before, fn)
	}
	return t
}

// After runs fn after each run, whatever its outcome, after OnSuccess or
// OnFailure. For a queued job the run is the dispatch: success means the
// job is on the queue, and what it does there is the worker's to report.
func (t *Task) After(fn func(ctx context.Context, r Run)) *Task {
	if fn != nil {
		t.after = append(t.after, fn)
	}
	return t
}

// OnSuccess runs fn after each run that returned no error.
func (t *Task) OnSuccess(fn func(ctx context.Context, r Run)) *Task {
	if fn != nil {
		t.onSuccess = append(t.onSuccess, fn)
	}
	return t
}

// OnFailure runs fn after each run that failed; r.Err says why. The failure
// is also logged and announced as a TaskFailed event.
func (t *Task) OnFailure(fn func(ctx context.Context, r Run)) *Task {
	if fn != nil {
		t.onFailure = append(t.onFailure, fn)
	}
	return t
}

// expression is the task's cron expression: Cron's as written, or the one
// its frequency methods built.
func (t *Task) expression() string {
	if t.raw != "" {
		return t.raw
	}
	return strings.Join(t.fields[:], " ")
}

func jobName(typ reflect.Type) string {
	if typ.Kind() == reflect.Pointer {
		typ = typ.Elem()
	}
	pkg := typ.PkgPath()
	if i := strings.LastIndexByte(pkg, '/'); i >= 0 {
		pkg = pkg[i+1:]
	}
	if pkg == "" {
		return typ.Name()
	}
	return pkg + "." + typ.Name()
}

// registerJob makes sure a worker can decode what a Job task queues. A type
// registered already is left alone — that registration is a decision
// somebody wrote down; otherwise it is registered under its full kind, with
// a copy of the given value as what a worker decodes into.
func registerJob[J tasker.Job](job J, given bool) error {
	if any(job) == nil {
		return fmt.Errorf("the job is nil")
	}
	if tasker.Registered[J]() {
		return nil
	}
	value := reflect.ValueOf(job)
	if !given || value.Kind() != reflect.Pointer || value.IsNil() || value.Elem().Kind() != reflect.Struct {
		tasker.Register[J]()
		return nil
	}
	prototype := value.Elem()
	tasker.Register[J](tasker.WithFactory(func() J {
		clone := reflect.New(prototype.Type())
		clone.Elem().Set(prototype)
		return clone.Interface().(J)
	}))
	return nil
}
