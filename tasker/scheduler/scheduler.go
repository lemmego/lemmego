// Package scheduler runs an application's recurring tasks: queued jobs,
// console commands and closures, each on a frequency.
//
// A Schedule is declared once at boot with fluent methods —
// s.Job[*jobs.Prune]().DailyAt("03:00") — and a Scheduler runs it. Each
// minute the scheduler reads the application's clock, so a test that
// travels the clock makes tasks due, and asks every task whether that minute
// is one of its own: a few bit tests against the parsed expression on the
// task's wall clock, with no search and no reflection.
//
// # Time zones and daylight saving
//
// A fluent task reads its times in UTC unless Timezone names a zone; a
// ScheduledJob added the v0.7 way keeps reading time.Local, as it always
// did. In a zone with daylight saving, a task whose hour field names hours
// (DailyAt, WeeklyOn, "30 2 * * *"):
//
//   - runs once on the night the clock goes back, at the first of the two
//     01:30s;
//   - runs at the end of the gap on the night the clock goes forward over
//     its time — 02:30 runs at 03:00 — so a daily task is never skipped.
//
// A task with "*" in its hour field (every minute, every five minutes,
// hourly) runs on intervals: it runs in every real minute or hour there is,
// both 01:00s included, and none is owed for the hour that never happened.
//
// # Where tasks run
//
// A job is dispatched onto the queue and run by a worker. A command or a
// closure runs in the scheduler's process, each firing on its own goroutine,
// unless OnQueue sends it to a worker as a CommandJob or CallJob. The
// scheduler itself is one process — `lemmego run schedule:work` — and
// OnOneRunner keeps a task to one run per firing when there are several.
package scheduler

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"runtime/debug"
	"sync"
	"time"

	"lemmego.org/clock"
	"lemmego.org/event"
	"lemmego.org/tasker"
)

// ScheduledJob is a job on a cron expression, the v0.7 way to declare a
// task; Schedule.Add takes one, and Scheduler.List reports every task as
// one.
type ScheduledJob struct {
	ID       string
	Schedule string
	Job      tasker.Job
	Queue    tasker.QueueName
	Opts     []tasker.DispatchOpt

	// Location is the zone Schedule is read in. Nil is time.Local, unless
	// the expression names one with CRON_TZ=.
	Location *time.Location
}

// Locker is the lock backend WithoutOverlapping and OnOneRunner take their
// locks through. Every tasker.Driver is one — the SQL drivers keep locks in
// a table, the Redis driver in keys — and the scheduler uses its queue's
// driver unless WithLocker gives it another.
type Locker interface {
	AcquireLock(ctx context.Context, key string, owner tasker.NodeID, ttl time.Duration) (bool, error)
	ReleaseLock(ctx context.Context, key string, owner tasker.NodeID) error
}

// Option configures a Scheduler.
type Option func(*Scheduler)

// WithClock has the scheduler read c — the application's clock, which a
// test freezes or travels — instead of the system clock.
func WithClock(c *clock.Clock) Option { return func(s *Scheduler) { s.clock = c } }

// WithLocker takes the scheduler's locks through l instead of the queue's
// driver.
func WithLocker(l Locker) Option { return func(s *Scheduler) { s.locker = l } }

// WithOwner names this scheduler in the locks it holds; by default it is the
// host name, the process ID and a random suffix, unique per scheduler.
func WithOwner(owner string) Option {
	return func(s *Scheduler) {
		if owner != "" {
			s.owner = tasker.NodeID(owner)
		}
	}
}

// Scheduler runs a schedule. One is built in every process of an
// application with a schedule, so commands can list and run its tasks and
// workers can find its closures; only `schedule:work` starts one.
type Scheduler struct {
	mu        sync.Mutex
	manager   *tasker.Manager
	clock     *clock.Clock
	locker    Locker
	owner     tasker.NodeID
	entries   []*entry
	byName    map[string]*entry
	listeners []Listener

	running  bool
	cancel   context.CancelFunc
	ctx      context.Context
	loopDone chan struct{}
	inflight sync.WaitGroup
	lastSlot time.Time
}

// entry is a loaded task: the Task as built, and its parsed timing.
type entry struct {
	*Task
	expr   string
	timing timing

	// Guarded by the scheduler's mu.
	nextEvery  time.Time // an @every task's next run
	runnerKey  string    // the one-runner lock this scheduler last won
	runnerSlot time.Time
}

// Run is one firing of a scheduled task.
//
// For a queued job it is the dispatch, not the job's execution, which is
// a worker's to report: a tasker.DispatchMiddleware sees the job go onto
// the queue and cannot tell a scheduled run from a job queued by a request,
// and a run that failed to enqueue leaves no row at all. For a command or a
// closure run in the scheduler's process, it is the run itself.
type Run struct {
	// ID is the task's name, so a run can be matched to the entry that
	// caused it rather than to a job kind several entries might share.
	ID       string
	Schedule string
	Queue    tasker.QueueName
	Kind     TaskKind

	// Job is the value that was dispatched or run — a *CommandJob or a
	// *CallJob for a command or a closure. It is shared across runs: read
	// it, do not write to it.
	Job tasker.Job

	// InProcess is a run that executed in the scheduler's process rather
	// than being queued.
	InProcess bool

	// At is the minute the run was due, by the application's clock, and
	// Duration how long the dispatch or the run took.
	At       time.Time
	Duration time.Duration

	// Output is the end of what a command printed, up to 8 KiB.
	Output string

	// Err is why the run failed: the dispatch error, or the command's or
	// the closure's error. A panic is recovered as a *PanicError.
	Err error
}

// Listener is told about every scheduled run, after it has finished.
//
// It runs on the run's goroutine. A panic is contained: a panic there would
// otherwise take down the process that runs every scheduled task in the
// deployment.
type Listener func(ctx context.Context, r Run)

// Observe registers a listener. Additive.
func (s *Scheduler) Observe(l Listener) {
	if l == nil {
		return
	}
	s.mu.Lock()
	s.listeners = append(s.listeners, l)
	s.mu.Unlock()
}

// New returns a scheduler dispatching onto mgr's queue. mgr may be nil for
// a schedule of commands and closures that run in process.
func New(mgr *tasker.Manager, opts ...Option) *Scheduler {
	s := &Scheduler{manager: mgr, byName: map[string]*entry{}}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	if s.owner == "" {
		s.owner = tasker.NodeID(defaultOwner())
	}
	return s
}

func defaultOwner() string {
	host, _ := os.Hostname()
	return fmt.Sprintf("%s-%d-%s", host, os.Getpid(), randomSuffix())
}

func randomSuffix() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func (s *Scheduler) now() time.Time { return s.clock.Now() }

// Register adds one ScheduledJob. An ID already registered is left as it
// is; a malformed expression is an error and registers nothing.
func (s *Scheduler) Register(job ScheduledJob) error {
	t := NewSchedule(nil).Add(job)
	t.register = nil
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.byName[job.ID]; exists {
		return nil
	}
	e, err := s.build(t)
	if err != nil {
		return err
	}
	s.insert(e)
	slog.Info("scheduled job registered", "id", job.ID, "schedule", job.Schedule)
	return nil
}

// Load adds every task of sched: a mistake anywhere in it is returned with
// the rest, joined, and nothing is added. Job types nobody registered are
// registered here, as Schedule.Job describes.
func (s *Scheduler) Load(sched *Schedule) error {
	if err := sched.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var errs []error
	var built []*entry
	for _, t := range sched.tasks {
		if _, exists := s.byName[t.name]; exists {
			errs = append(errs, fmt.Errorf("scheduler: two tasks are named %q; give one a Name", t.name))
			continue
		}
		e, err := s.build(t)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		built = append(built, e)
	}
	if err := errors.Join(errs...); err != nil {
		return err
	}
	for _, e := range built {
		if e.register != nil {
			if err := e.register(); err != nil {
				errs = append(errs, fmt.Errorf("scheduler: task %q: %w", e.name, err))
			}
		}
	}
	if err := errors.Join(errs...); err != nil {
		return err
	}
	for _, e := range built {
		if e.queued {
			registerFrameworkJobs()
		}
		s.insert(e)
	}
	return nil
}

func (s *Scheduler) build(t *Task) (*entry, error) {
	expr := t.expression()
	tm, err := newTiming(expr, t.loc)
	if err != nil {
		return nil, fmt.Errorf("scheduler: task %q: cron expression %q: %w", t.name, expr, err)
	}
	if (t.overlap > 0 || t.oneRunner) && s.locker == nil && s.manager == nil {
		return nil, fmt.Errorf("scheduler: task %q: WithoutOverlapping and OnOneRunner need a lock backend: a queue, or WithLocker", t.name)
	}
	if (t.kind == KindJob || t.queued) && s.manager == nil {
		return nil, fmt.Errorf("scheduler: task %q: %w", t.name, errNoManager)
	}
	return &entry{Task: t, expr: expr, timing: tm}, nil
}

func (s *Scheduler) insert(e *entry) {
	s.entries = append(s.entries, e)
	s.byName[e.name] = e
	if e.timing.spec == nil && s.running {
		e.nextEvery = e.timing.next(s.now())
	}
}

func (s *Scheduler) entry(name string) *entry {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.byName[name]
}

// Remove unschedules the task named id.
func (s *Scheduler) Remove(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.byName[id]; !ok {
		return
	}
	delete(s.byName, id)
	for i, e := range s.entries {
		if e.name == id {
			s.entries = append(s.entries[:i:i], s.entries[i+1:]...)
			break
		}
	}
}

// List reports every task as a ScheduledJob, in the order they were
// declared: its name as the ID and its cron expression as the Schedule.
func (s *Scheduler) List() []ScheduledJob {
	s.mu.Lock()
	defer s.mu.Unlock()
	jobs := make([]ScheduledJob, 0, len(s.entries))
	for _, e := range s.entries {
		jobs = append(jobs, ScheduledJob{ID: e.name, Schedule: e.expr, Job: e.job, Queue: e.queue, Opts: e.opts, Location: e.timing.loc})
	}
	return jobs
}

// TaskInfo describes a loaded task, for schedule:list and assertions.
type TaskInfo struct {
	Name        string
	Kind        TaskKind
	Expression  string
	Description string // "daily at 03:00", or the expression
	Location    *time.Location
	Job         tasker.Job

	// Queued is a task whose firing is a dispatch onto Queue.
	Queued             bool
	Queue              tasker.QueueName
	Conditions         []string // Between, When, Environments… in words
	WithoutOverlapping bool
	OnOneRunner        bool

	// Next is the first minute after now the task is due in, by the
	// scheduler's clock, before its conditions are read; zero if never.
	Next time.Time
}

// Tasks describes every task, in the order they were declared.
func (s *Scheduler) Tasks() []TaskInfo {
	s.mu.Lock()
	entries := append([]*entry(nil), s.entries...)
	s.mu.Unlock()
	now := s.now()
	infos := make([]TaskInfo, 0, len(entries))
	for _, e := range entries {
		info := TaskInfo{
			Name: e.name, Kind: e.kind, Expression: e.expr, Description: describe(e.expr),
			Location: e.timing.loc, Job: e.job, Queued: e.kind == KindJob || e.queued, Queue: e.queue,
			WithoutOverlapping: e.overlap > 0, OnOneRunner: e.oneRunner,
			Next: e.timing.next(now),
		}
		for _, f := range e.filters {
			info.Conditions = append(info.Conditions, f.about)
		}
		infos = append(infos, info)
	}
	return infos
}

// Start runs the schedule in the background until ctx is cancelled or Stop
// is called. The first minute it runs is the one after the current one.
func (s *Scheduler) Start(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.running {
		return nil
	}
	s.ctx, s.cancel = context.WithCancel(ctx)
	s.running = true
	now := s.now()
	s.lastSlot = now.Truncate(time.Minute)
	for _, e := range s.entries {
		if e.timing.spec == nil {
			e.nextEvery = e.timing.next(now)
		}
	}
	s.loopDone = make(chan struct{})
	go s.loop(s.ctx, s.loopDone)
	slog.Info("scheduler started", "tasks", len(s.entries))
	return nil
}

// loop wakes every second and runs what is due. A second, rather than a
// sleep until the next minute, because the clock it reads can be moved:
// a test that travels an hour forward expects the next tick to see it.
func (s *Scheduler) loop(ctx context.Context, done chan struct{}) {
	defer close(done)
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.tick(ctx)
		}
	}
}

// tick starts the runs due since the last tick, each on its own goroutine:
// a slow task never holds up another, nor the next minute.
func (s *Scheduler) tick(ctx context.Context) {
	now := s.now()
	slot := now.Truncate(time.Minute)
	s.mu.Lock()
	newMinute := !slot.Equal(s.lastSlot)
	s.lastSlot = slot
	due := s.dueLocked(now, slot, newMinute)
	s.mu.Unlock()
	for _, e := range due {
		s.inflight.Go(func() { s.run(ctx, e, slot) })
	}
}

// dueLocked is the tasks due at now: the wall-clock ones when now has
// entered a new minute, the @every ones whenever their time has come.
func (s *Scheduler) dueLocked(now, slot time.Time, newMinute bool) []*entry {
	var due []*entry
	for _, e := range s.entries {
		if e.timing.spec != nil {
			if newMinute && e.timing.due(slot) {
				due = append(due, e)
			}
			continue
		}
		if e.nextEvery.IsZero() {
			e.nextEvery = e.timing.next(now.Add(-time.Nanosecond))
		}
		if !now.Before(e.nextEvery) {
			e.nextEvery = e.timing.next(now)
			due = append(due, e)
		}
	}
	return due
}

// Tick runs the tasks due in at's minute, concurrently, and returns their
// runs in declaration order once all have finished — a task a condition or
// a lock skipped has no run. It is how a test drives the schedule: travel
// the clock, then Tick (or RunDue, which reads the scheduler's clock).
func (s *Scheduler) Tick(ctx context.Context, at time.Time) []Run {
	slot := at.Truncate(time.Minute)
	s.mu.Lock()
	due := s.dueLocked(at, slot, true)
	s.mu.Unlock()

	runs := make([]*Run, len(due))
	var wg sync.WaitGroup
	for i, e := range due {
		wg.Go(func() { runs[i] = s.run(ctx, e, slot) })
	}
	wg.Wait()
	out := make([]Run, 0, len(runs))
	for _, r := range runs {
		if r != nil {
			out = append(out, *r)
		}
	}
	return out
}

// RunDue is Tick at the scheduler's clock.
func (s *Scheduler) RunDue(ctx context.Context) []Run { return s.Tick(ctx, s.now()) }

// Stop stops the schedule and waits, until ctx is done, for the runs in
// flight.
func (s *Scheduler) Stop(ctx context.Context) error {
	s.mu.Lock()
	if !s.running {
		s.mu.Unlock()
		return nil
	}
	s.running = false
	s.cancel()
	done := s.loopDone
	s.mu.Unlock()
	<-done

	drained := make(chan struct{})
	go func() {
		s.inflight.Wait()
		close(drained)
	}()
	select {
	case <-drained:
	case <-ctx.Done():
		return ctx.Err()
	}
	slog.Info("scheduler stopped")
	return nil
}

// SkipReason says why a due task did not run.
type SkipReason string

const (
	// SkipOverlapping: the task's previous run still holds its
	// WithoutOverlapping lock.
	SkipOverlapping SkipReason = "overlapping"
	// SkipOtherRunner: another scheduler took this firing (OnOneRunner).
	SkipOtherRunner SkipReason = "other-runner"
)

// oneRunnerHold is how long a firing's OnOneRunner lock is held unless the
// winner releases it at its next firing: long enough that a scheduler whose
// clock lags never takes the same minute.
const oneRunnerHold = time.Hour

// run is one firing of e in the minute slot; nil when a condition or a lock
// kept it from running.
func (s *Scheduler) run(ctx context.Context, e *entry, slot time.Time) *Run {
	local := slot.In(e.timing.loc)
	for _, f := range e.filters {
		if !f.pass(ctx, local) {
			slog.DebugContext(ctx, "scheduled task skipped", "task", e.name, "condition", f.about)
			return nil
		}
	}

	run := &Run{ID: e.name, Schedule: e.expr, Queue: e.queue, Kind: e.kind, Job: e.job, At: slot,
		InProcess: e.kind != KindJob && !e.queued}

	if e.oneRunner {
		won, err := s.takeFiring(ctx, e, slot)
		if err != nil {
			run.Err = fmt.Errorf("scheduler: take the one-runner lock: %w", err)
			s.finish(ctx, e, run, time.Now())
			return run
		}
		if !won {
			s.skipped(ctx, e, slot, SkipOtherRunner)
			return nil
		}
	}

	var overlapKey string
	var overlapOwner tasker.NodeID
	if e.overlap > 0 {
		overlapKey = "schedule:overlap:" + e.name
		overlapOwner = s.owner + tasker.NodeID("/"+randomSuffix())
		held, err := s.lockBackend().AcquireLock(ctx, overlapKey, overlapOwner, e.overlap)
		if err != nil {
			run.Err = fmt.Errorf("scheduler: take the overlap lock: %w", err)
			s.finish(ctx, e, run, time.Now())
			return run
		}
		if !held {
			s.skipped(ctx, e, slot, SkipOverlapping)
			return nil
		}
	}

	for _, fn := range e.before {
		s.hook(ctx, e, "Before", func() { fn(ctx) })
	}

	started := time.Now()
	if run.InProcess {
		run.Err, run.Output = s.execute(ctx, e)
		if overlapKey != "" {
			s.release(ctx, overlapKey, overlapOwner)
		}
	} else {
		opts := make([]tasker.DispatchOpt, 0, len(e.opts)+2)
		opts = append(opts, tasker.OnQueue(e.queue))
		opts = append(opts, e.opts...)
		if overlapKey != "" {
			opts = append(opts, tasker.ReleaseLockWhenDone(overlapKey, overlapOwner))
		}
		if _, err := s.manager.Dispatch(ctx, e.job, opts...); err != nil {
			run.Err = err
			if overlapKey != "" {
				s.release(ctx, overlapKey, overlapOwner)
			}
		}
	}
	s.finish(ctx, e, run, started)
	return run
}

// takeFiring takes the OnOneRunner lock for e's firing at slot: a key per
// minute, so schedulers that tick a few seconds apart contend for the same
// one. The previous minute's key is released now rather than when its run
// ended, so a scheduler whose clock lagged could not take that minute too.
func (s *Scheduler) takeFiring(ctx context.Context, e *entry, slot time.Time) (bool, error) {
	locker := s.lockBackend()
	key := fmt.Sprintf("schedule:runner:%s:%d", e.name, slot.Unix())
	won, err := locker.AcquireLock(ctx, key, s.owner, oneRunnerHold)
	if err != nil || !won {
		return false, err
	}
	s.mu.Lock()
	var previous string
	if e.runnerSlot.Before(slot) {
		previous = e.runnerKey
		e.runnerKey, e.runnerSlot = key, slot
	}
	s.mu.Unlock()
	if previous != "" {
		s.release(ctx, previous, s.owner)
	}
	return true, nil
}

// execute runs a command or a closure in this process, recovering a panic.
func (s *Scheduler) execute(ctx context.Context, e *entry) (err error, output string) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = &PanicError{Value: recovered, Stack: debug.Stack()}
		}
	}()
	switch job := e.job.(type) {
	case *CommandJob:
		var buf bytes.Buffer
		copied := *job
		copied.output = &buf
		err = copied.Handle(ctx)
		out := buf.Bytes()
		if len(out) > maxOutput {
			out = out[len(out)-maxOutput:]
		}
		return err, string(out)
	case *CallJob:
		return e.fn(ctx), ""
	default:
		return e.job.Handle(ctx), ""
	}
}

// finish reports a run: the task's hooks, the listeners, the typed events
// and the log.
func (s *Scheduler) finish(ctx context.Context, e *entry, run *Run, started time.Time) {
	run.Duration = time.Since(started)
	if run.Err == nil {
		for _, fn := range e.onSuccess {
			s.hook(ctx, e, "OnSuccess", func() { fn(ctx, *run) })
		}
	} else {
		for _, fn := range e.onFailure {
			s.hook(ctx, e, "OnFailure", func() { fn(ctx, *run) })
		}
	}
	for _, fn := range e.after {
		s.hook(ctx, e, "After", func() { fn(ctx, *run) })
	}

	s.mu.Lock()
	listeners := s.listeners
	s.mu.Unlock()
	for _, listen := range listeners {
		deliver(ctx, listen, *run)
	}

	s.announce(ctx, TaskFinished{Run: *run})
	if run.Err != nil {
		s.announce(ctx, TaskFailed{Run: *run})
		if run.InProcess {
			slog.ErrorContext(ctx, "scheduled task failed", "task", run.ID, "duration", run.Duration, "error", run.Err)
		} else {
			slog.ErrorContext(ctx, "failed to dispatch scheduled job", "id", run.ID, "error", run.Err)
		}
		return
	}
	if run.InProcess {
		slog.InfoContext(ctx, "scheduled task ran", "task", run.ID, "duration", run.Duration)
	}
}

func (s *Scheduler) skipped(ctx context.Context, e *entry, slot time.Time, reason SkipReason) {
	slog.InfoContext(ctx, "scheduled task skipped", "task", e.name, "reason", string(reason))
	s.announce(ctx, TaskSkipped{ID: e.name, At: slot, Reason: reason})
}

// announce dispatches a typed event to the listeners of the application on
// ctx, if any. A listener's error is logged; it is not the run's.
func (s *Scheduler) announce(ctx context.Context, e any) {
	if _, ok := event.FromContext(ctx); !ok {
		return
	}
	if err := event.DispatchValue(ctx, e); err != nil && !errors.Is(err, event.ErrNoListeners) {
		slog.WarnContext(ctx, "scheduler: a listener failed", "event", fmt.Sprintf("%T", e), "error", err)
	}
}

func (s *Scheduler) hook(ctx context.Context, e *entry, which string, fn func()) {
	defer func() {
		if recovered := recover(); recovered != nil {
			slog.ErrorContext(ctx, "scheduler: a hook panicked", "task", e.name, "hook", which, "panic", recovered)
		}
	}()
	fn()
}

func (s *Scheduler) release(ctx context.Context, key string, owner tasker.NodeID) {
	releaseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := s.lockBackend().ReleaseLock(releaseCtx, key, owner); err != nil {
		slog.WarnContext(ctx, "scheduler: failed to release a lock; it expires on its own", "lock", key, "error", err)
	}
}

// lockBackend is the Locker in use: WithLocker's, or the queue's driver as
// it is now — a test can swap the driver.
func (s *Scheduler) lockBackend() Locker {
	if s.locker != nil {
		return s.locker
	}
	return s.manager.Driver()
}

// RunNow runs the task named name once, now, in this process — a queued
// job's Handle is called directly, so it needs no worker and returns the
// job's own error. Conditions, locks and hooks are not applied, and nothing
// is recorded as a firing: it is the operator's handle on one task. A
// command's output goes to out when it is not nil.
func (s *Scheduler) RunNow(ctx context.Context, name string, out *bytes.Buffer) error {
	e := s.entry(name)
	if e == nil {
		return fmt.Errorf("scheduler: no task named %q", name)
	}
	if cmd, ok := e.job.(*CommandJob); ok && out != nil {
		copied := *cmd
		copied.output = out
		return copied.Handle(ctx)
	}
	if e.kind == KindCall {
		return e.fn(ctx)
	}
	return e.job.Handle(ctx)
}

// Check reports what can only be checked once the application has every
// command registered: that each scheduled command names one. schedule:work
// and schedule:list call it with app.LookupCommand.
func (s *Scheduler) Check(exists func(command string) bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var errs []error
	for _, e := range s.entries {
		if cmd, ok := e.job.(*CommandJob); ok && !exists(cmd.Name) {
			errs = append(errs, fmt.Errorf("scheduler: task %q: no command %q; `lemmego run --help` lists them", e.name, cmd.Name))
		}
	}
	return errors.Join(errs...)
}

// deliver isolates a listener's panic: something watching the schedule must
// not be able to stop it.
func deliver(ctx context.Context, listen Listener, run Run) {
	defer func() {
		if recovered := recover(); recovered != nil {
			slog.ErrorContext(ctx, "scheduler: a run listener panicked",
				"id", run.ID, "panic", recovered)
		}
	}()
	listen(ctx, run)
}

// TaskFinished is announced after every run, failed or not.
type TaskFinished struct{ Run }

// TaskFailed is announced after a run that failed; Err says why.
type TaskFailed struct{ Run }

// TaskSkipped is announced when a due task did not run because of a lock:
// its previous run still going, or another scheduler taking the firing.
type TaskSkipped struct {
	ID     string
	At     time.Time
	Reason SkipReason
}
