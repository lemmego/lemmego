// Package drivertest is the conformance suite for a tasker.LeaseDriver: the
// leases that keep a running job its worker's, the fencing that stops a run
// which lost its job from finishing the next one, and ShouldLock.
//
// A driver's own tests call Leases with a function that opens a fresh,
// empty driver:
//
//	func TestLeases(t *testing.T) {
//	    drivertest.Leases(t, func(t *testing.T) tasker.LeaseDriver { return newTestDriver(t) })
//	}
//
// The suite runs real workers and a real supervisor against the driver, on
// timings of a few hundred milliseconds, so it takes seconds rather than
// milliseconds.
package drivertest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"lemmego.org/tasker"
	"lemmego.org/tasker/supervisor"
)

// Open returns a fresh driver holding no jobs, closed when t ends.
type Open func(t *testing.T) tasker.LeaseDriver

// DefaultLease is the lease the suite runs on unless told otherwise: three
// times the longest gap a loaded CI runner is likely to put between two
// heartbeats.
const DefaultLease = 600 * time.Millisecond

// Leases runs every conformance test against drivers from open, on a lease
// of lease (DefaultLease when zero) and timings in proportion to it. A store
// that keeps whole seconds — MySQL's TIMESTAMP — needs a lease of a few
// seconds.
func Leases(t *testing.T, lease time.Duration, open Open) {
	if lease <= 0 {
		lease = DefaultLease
	}
	s := suite{lease: lease}
	t.Run("ARenewedLeaseIsNotReaped", func(t *testing.T) { s.aRenewedLeaseIsNotReaped(t, open(t)) })
	t.Run("AStaleRunCannotTouchTheNextAttempt", func(t *testing.T) { s.aStaleRunCannotTouchTheNextAttempt(t, open(t)) })
	t.Run("AnExpiredLastAttemptFails", func(t *testing.T) { s.anExpiredLastAttemptFails(t, open(t)) })
	t.Run("AReleaseDoesNotCountTheAttempt", func(t *testing.T) { s.aReleaseDoesNotCountTheAttempt(t, open(t)) })
	t.Run("ALongJobRunsOnceWhileItsWorkerIsAlive", func(t *testing.T) { s.aLongJobRunsOnceWhileItsWorkerIsAlive(t, open(t)) })
	t.Run("ARunThatLostItsLeaseStopsAndRecordsNothing", func(t *testing.T) { s.aRunThatLostItsLeaseStopsAndRecordsNothing(t, open(t)) })
	t.Run("JobsWithOneLockKeyNeverOverlap", func(t *testing.T) { s.jobsWithOneLockKeyNeverOverlap(t, open(t), time.Hour) })
	t.Run("ALockShorterThanTheJobIsKeptUntilItEnds", func(t *testing.T) { s.jobsWithOneLockKeyNeverOverlap(t, open(t), lease/2) })
	t.Run("ARunWhoseLockWasTakenStopsButKeepsItsJob", func(t *testing.T) { s.aRunWhoseLockWasTakenStops(t, open(t)) })
	t.Run("StoppingAPoolRecordsTheJobItWasRunning", func(t *testing.T) { s.stoppingAPoolRecordsTheJob(t, open(t)) })
	t.Run("AV07RowRunsOnAV08Worker", func(t *testing.T) { s.aV07RowRunsOnAV08Worker(t, open(t)) })
}

type suite struct{ lease time.Duration }

// reapEvery is how often the supervisor reaps; longJob outlives three leases.
func (s suite) reapEvery() time.Duration { return s.lease / 30 }
func (s suite) longJob() time.Duration   { return s.lease*3 + s.lease/3 }

func ctxFor(t *testing.T) context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func enqueue(t *testing.T, d tasker.Driver, uuid string, maxAttempts int) *tasker.JobRow {
	t.Helper()
	now := time.Now()
	row := &tasker.JobRow{
		UUID: uuid, Queue: "default", Kind: "drivertest.row", Payload: []byte(`{}`),
		State: tasker.StateAvailable, MaxAttempts: maxAttempts,
		ScheduledAt: now.Add(-time.Second), CreatedAt: now.Add(-time.Second),
	}
	if err := d.Enqueue(ctxFor(t), row); err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	return row
}

// claim claims the one due job. It allows a second for the job to come due:
// a store that keeps whole seconds rounds a time of now up as often as down.
func claim(t *testing.T, d tasker.Driver, node tasker.NodeID) tasker.Lease {
	t.Helper()
	deadline := time.Now().Add(1500 * time.Millisecond)
	for {
		jobs, err := d.Claim(ctxFor(t), "default", node, 1)
		if err == nil && len(jobs) == 1 {
			return tasker.LeaseOf(jobs[0])
		}
		if err != nil || time.Now().After(deadline) {
			t.Fatalf("claim by %s: jobs=%d err=%v", node, len(jobs), err)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func get(t *testing.T, d tasker.Driver, id tasker.JobID) *tasker.JobRow {
	t.Helper()
	row, err := d.GetByID(ctxFor(t), id)
	if err != nil {
		t.Fatalf("get %d: %v", id, err)
	}
	return row
}

// A job whose worker keeps renewing its lease is not put back, however long
// ago it was claimed; one whose worker stopped is, once the lease runs out.
// This is the whole fix: the reaper put back every job running longer than
// the timeout, alive or not, so every job longer than a minute ran again.
func (s suite) aRenewedLeaseIsNotReaped(t *testing.T, d tasker.LeaseDriver) {
	ctx := ctxFor(t)
	row := enqueue(t, d, "renewed", 3)
	lease := claim(t, d, "alive")

	timeout := s.lease
	for i := 0; i < 4; i++ { // well past the timeout since the claim
		time.Sleep(timeout / 4)
		if err := d.RenewLease(ctx, lease); err != nil {
			t.Fatalf("renew %d: %v", i, err)
		}
	}
	if n, err := d.RequeueStale(ctx, timeout); err != nil || n != 0 {
		t.Fatalf("a job renewed %s ago was reaped: n=%d err=%v", timeout/4, n, err)
	}
	if got := get(t, d, row.ID); got.State != tasker.StateRunning || got.NodeID != "alive" || got.Attempt != 1 {
		t.Fatalf("a renewed job changed hands: state=%s node=%q attempt=%d", got.State, got.NodeID, got.Attempt)
	}

	// Its worker stops renewing.
	time.Sleep(timeout + timeout/2)
	if n, err := d.RequeueStale(ctx, timeout); err != nil || n != 1 {
		t.Fatalf("a job whose lease expired was not reaped: n=%d err=%v", n, err)
	}
	got := get(t, d, row.ID)
	if got.State != tasker.StateAvailable || got.NodeID != "" || got.Attempt != 1 {
		t.Fatalf("reaped job: state=%s node=%q attempt=%d, want available, no node, attempt 1", got.State, got.NodeID, got.Attempt)
	}
	if again := claim(t, d, "next"); again.Attempt != 2 {
		t.Fatalf("the reaped job was claimed as attempt %d, want 2", again.Attempt)
	}
}

// Once a job's lease expired and it was claimed again, the first run — which
// may still be alive behind a partition, or a pause — can neither renew it
// nor record an outcome over the run that has it now. The same node claiming
// it again is a different lease, because every claim is a new attempt.
func (s suite) aStaleRunCannotTouchTheNextAttempt(t *testing.T, d tasker.LeaseDriver) {
	ctx := ctxFor(t)
	row := enqueue(t, d, "fenced", 5)
	stale := claim(t, d, "node-a")
	if n, err := d.RequeueStale(ctx, -time.Second); err != nil || n != 1 {
		t.Fatalf("reap: n=%d err=%v", n, err)
	}
	current := claim(t, d, "node-a") // the same node, a later attempt
	if current.Attempt == stale.Attempt {
		t.Fatalf("two claims share attempt %d", current.Attempt)
	}

	for name, call := range map[string]func() error{
		"RenewLease":          func() error { return d.RenewLease(ctx, stale) },
		"CompleteLeased":      func() error { return d.CompleteLeased(ctx, stale, nil) },
		"FailLeased":          func() error { return d.FailLeased(ctx, stale, errors.New("stale")) },
		"ScheduleRetryLeased": func() error { return d.ScheduleRetryLeased(ctx, stale, errors.New("stale"), time.Now()) },
		"ReleaseLeased":       func() error { return d.ReleaseLeased(ctx, stale, time.Now()) },
	} {
		if err := call(); !errors.Is(err, tasker.ErrJobNotClaimed) {
			t.Errorf("%s with the stale lease = %v, want ErrJobNotClaimed", name, err)
		}
	}
	got := get(t, d, row.ID)
	if got.State != tasker.StateRunning || got.Attempt != current.Attempt || len(got.Errors) != 0 {
		t.Fatalf("the stale run changed the current attempt: state=%s attempt=%d errors=%v", got.State, got.Attempt, got.Errors)
	}

	if err := d.RenewLease(ctx, current); err != nil {
		t.Fatalf("renew current: %v", err)
	}
	if err := d.CompleteLeased(ctx, current, []byte("done")); err != nil {
		t.Fatalf("complete current: %v", err)
	}
	if got := get(t, d, row.ID); got.State != tasker.StateCompleted {
		t.Fatalf("state = %s, want completed", got.State)
	}
	if err := d.CompleteLeased(ctx, current, nil); !errors.Is(err, tasker.ErrJobNotClaimed) {
		t.Fatalf("completing a finished job = %v, want ErrJobNotClaimed", err)
	}
}

// A job whose worker died during its last attempt is failed, with the reason,
// rather than put back where no worker would ever claim it again.
//
// The lock it was queued holding (ReleaseLockWhenDone, a WithoutOverlapping
// task's) is released with it: no worker is left to release it, and the
// task would otherwise wait out the lock's expiry.
func (s suite) anExpiredLastAttemptFails(t *testing.T, d tasker.LeaseDriver) {
	ctx := ctxFor(t)
	const lock, owner = "schedule:overlap:reaped", "scheduler-a/abc"
	if held, err := d.AcquireLock(ctx, lock, owner, time.Hour); err != nil || !held {
		t.Fatalf("take the lock: held=%v err=%v", held, err)
	}
	now := time.Now()
	row := &tasker.JobRow{
		UUID: "last-attempt", Queue: "default", Kind: "drivertest.row", Payload: []byte(`{}`),
		State: tasker.StateAvailable, MaxAttempts: 1,
		ScheduledAt: now.Add(-time.Second), CreatedAt: now.Add(-time.Second),
		Metadata: map[string]string{tasker.MetaReleaseLock: lock, tasker.MetaReleaseLockOwner: owner},
	}
	if err := d.Enqueue(ctx, row); err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	claim(t, d, "dead")
	time.Sleep(s.lease + s.lease/2)
	if n, err := d.RequeueStale(ctx, s.lease); err != nil || n != 1 {
		t.Fatalf("reap: n=%d err=%v", n, err)
	}
	got := get(t, d, row.ID)
	if got.State != tasker.StateFailed {
		t.Fatalf("state = %s, want failed", got.State)
	}
	if len(got.Errors) != 1 || !strings.Contains(got.Errors[0].Error, tasker.ErrLeaseExpired.Error()) || got.Errors[0].Attempt != 1 {
		t.Fatalf("errors = %#v, want one lease-expired error for attempt 1", got.Errors)
	}
	if held, err := d.AcquireLock(ctx, lock, "scheduler-b/def", time.Hour); err != nil || !held {
		t.Fatalf("the lock the failed job was queued with is still held: held=%v err=%v", held, err)
	}
}

// A job put back because its lock was held did not run, so its claim's
// attempt is given back: a job allowed one attempt waits rather than fails.
func (s suite) aReleaseDoesNotCountTheAttempt(t *testing.T, d tasker.LeaseDriver) {
	ctx := ctxFor(t)
	row := enqueue(t, d, "released", 1)
	lease := claim(t, d, "waiter")
	if err := d.ReleaseLeased(ctx, lease, time.Now().Add(-time.Millisecond)); err != nil {
		t.Fatalf("release: %v", err)
	}
	got := get(t, d, row.ID)
	if got.State != tasker.StateScheduled || got.Attempt != 0 || got.NodeID != "" || len(got.Errors) != 0 {
		t.Fatalf("released job: state=%s attempt=%d node=%q errors=%v", got.State, got.Attempt, got.NodeID, got.Errors)
	}
	if again := claim(t, d, "waiter"); again.Attempt != 1 {
		t.Fatalf("reclaimed as attempt %d, want 1", again.Attempt)
	}
}

// probe is what a test job reports through: payloads carry its name, since
// the worker builds its own copy of the job.
type probe struct {
	runs      atomic.Int32
	running   atomic.Int32
	maxAtOnce atomic.Int32
	started   chan struct{}
	causes    chan error
}

var probes sync.Map

func newProbe(t *testing.T) string {
	name := fmt.Sprintf("%s-%d", t.Name(), time.Now().UnixNano())
	probes.Store(name, &probe{started: make(chan struct{}, 16), causes: make(chan error, 16)})
	t.Cleanup(func() { probes.Delete(name) })
	return name
}

func probeOf(name string) *probe {
	p, _ := probes.Load(name)
	return p.(*probe)
}

func (p *probe) enter() {
	p.runs.Add(1)
	now := p.running.Add(1)
	for {
		seen := p.maxAtOnce.Load()
		if now <= seen || p.maxAtOnce.CompareAndSwap(seen, now) {
			break
		}
	}
	p.started <- struct{}{}
}

func (p *probe) leave() { p.running.Add(-1) }

// sleeper runs for For, or until its context ends unless it is Stubborn.
type sleeper struct {
	Probe    string        `json:"probe"`
	For      time.Duration `json:"for"`
	Stubborn bool          `json:"stubborn"`
}

func (j *sleeper) Handle(ctx context.Context) error {
	p := probeOf(j.Probe)
	p.enter()
	defer p.leave()
	if j.Stubborn {
		time.Sleep(j.For)
		return nil
	}
	select {
	case <-time.After(j.For):
		return nil
	case <-ctx.Done():
		p.causes <- context.Cause(ctx)
		return ctx.Err()
	}
}

// lockedSleeper is a sleeper that holds Key while it runs.
type lockedSleeper struct {
	sleeper
	Key string        `json:"key"`
	TTL time.Duration `json:"ttl"`
}

func (j *lockedSleeper) LockKey() string            { return j.Key }
func (j *lockedSleeper) LockTimeout() time.Duration { return j.TTL }
func (j *lockedSleeper) MaxAttempts() int           { return 1 }

// upgradedJob is registered by type, as a project's jobs_gen.go registers
// its jobs; v0.7 knew it as "*drivertest.upgradedJob".
type upgradedJob struct {
	sleeper
}

func init() {
	tasker.Register[*upgradedJob]()
	tasker.RegisterJob(fmt.Sprintf("%T", (*sleeper)(nil)), func() tasker.Job { return &sleeper{} })
	tasker.RegisterJob(fmt.Sprintf("%T", (*lockedSleeper)(nil)), func() tasker.Job { return &lockedSleeper{} })
}

// work runs workers on d behind a supervisor reaping every reapEvery with
// the suite's lease, the way tasker:work does, and stops them when t ends.
func (s suite) work(t *testing.T, d tasker.LeaseDriver, workers int, opts ...tasker.ManagerOption) *tasker.Manager {
	t.Helper()
	mgr := tasker.NewManager(append([]tasker.ManagerOption{
		tasker.WithDriver(d), tasker.WithNodeID(tasker.NodeID(fmt.Sprintf("worker-%d", time.Now().UnixNano()))),
	}, opts...)...)
	cfg := supervisor.DefaultConfig()
	cfg.Queues = map[tasker.QueueName]supervisor.QueueConfig{"default": {MaxWorkers: workers, MinWorkers: 1}}
	cfg.RequeueInterval = s.reapEvery()
	cfg.RequeueTimeout = s.lease
	cfg.HeartbeatInterval = time.Second
	sup := supervisor.New(mgr, cfg)
	if err := sup.Start(context.Background()); err != nil {
		t.Fatalf("start supervisor: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = sup.Stop(ctx)
	})
	if got := mgr.LeaseTimeout(); got != s.lease {
		t.Fatalf("the supervisor left the workers' lease at %s, want its RequeueTimeout %s", got, s.lease)
	}
	return mgr
}

// finished waits for job id to complete, fail or be cancelled.
func finished(t *testing.T, d tasker.Driver, id tasker.JobID) *tasker.JobRow {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		if row, err := d.GetByID(context.Background(), id); err == nil && row.State.Terminal() {
			return row
		}
		time.Sleep(20 * time.Millisecond)
	}
	row, err := d.GetByID(context.Background(), id)
	t.Fatalf("job %d never finished: state=%s err=%v", id, row.State, err)
	return nil
}

// A job running for several lease timeouts, on a live worker, runs exactly
// once while a supervisor reaps all along. Before leases were renewed this
// ran it once per attempt, all at the same time.
func (s suite) aLongJobRunsOnceWhileItsWorkerIsAlive(t *testing.T, d tasker.LeaseDriver) {
	name := newProbe(t)
	mgr := s.work(t, d, 3)
	row, err := mgr.Dispatch(context.Background(), &sleeper{Probe: name, For: s.longJob()})
	if err != nil {
		t.Fatal(err)
	}
	done := finished(t, d, row.ID)
	if runs := probeOf(name).runs.Load(); runs != 1 {
		t.Fatalf("a %s job on a live worker ran %d times with a %s lease; want once", s.longJob(), runs, s.lease)
	}
	if done.State != tasker.StateCompleted || done.Attempt != 1 {
		t.Fatalf("finished %s at attempt %d with errors %v, want completed at attempt 1", done.State, done.Attempt, done.Errors)
	}
}

// A run whose job was reaped and claimed by somebody else finds out at its
// next heartbeat: its context is cancelled with ErrLeaseLost, and nothing it
// returns overwrites the job its successor now holds.
func (s suite) aRunThatLostItsLeaseStopsAndRecordsNothing(t *testing.T, d tasker.LeaseDriver) {
	name := newProbe(t)
	mgr := tasker.NewManager(tasker.WithDriver(d), tasker.WithNodeID("victim"), tasker.WithLeaseTimeout(s.lease))
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	pool := tasker.NewPool(mgr, "default", 1)
	if err := pool.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		stopCtx, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		_ = pool.Stop(stopCtx)
	})

	row, err := mgr.Dispatch(context.Background(), &sleeper{Probe: name, For: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	p := probeOf(name)
	select {
	case <-p.started:
	case <-time.After(10 * time.Second):
		t.Fatal("the job never started")
	}

	// Reap it regardless of its lease, as a reaper would after a pause the
	// worker did not notice, and give it to another node.
	if n, err := d.RequeueStale(context.Background(), -time.Hour); err != nil || n != 1 {
		t.Fatalf("reap: n=%d err=%v", n, err)
	}
	thief := claim(t, d, "thief")

	select {
	case cause := <-p.causes:
		if !errors.Is(cause, tasker.ErrLeaseLost) {
			t.Fatalf("the run was stopped with %v, want ErrLeaseLost", cause)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the run that lost its job was never stopped")
	}
	time.Sleep(s.lease / 2) // what it would have recorded, it has recorded by now
	got := get(t, d, row.ID)
	if got.State != tasker.StateRunning || got.NodeID != "thief" || got.Attempt != thief.Attempt || len(got.Errors) != 0 {
		t.Fatalf("the stopped run recorded over its successor: state=%s node=%q attempt=%d errors=%v",
			got.State, got.NodeID, got.Attempt, got.Errors)
	}
}

// Jobs with the same lock key run one at a time, and the ones that waited do
// not spend an attempt waiting: they allow one attempt each and all complete.
// With ttl shorter than a job the lock has to be renewed as the job runs, or
// the next job takes it while the first is still going.
func (s suite) jobsWithOneLockKeyNeverOverlap(t *testing.T, d tasker.LeaseDriver, ttl time.Duration) {
	name := newProbe(t)
	mgr := s.work(t, d, 3, tasker.WithLockRetryDelay(50*time.Millisecond))
	const jobs = 3
	ids := make([]tasker.JobID, 0, jobs)
	key := "lock-" + name
	for i := 0; i < jobs; i++ {
		row, err := mgr.Dispatch(context.Background(), &lockedSleeper{
			sleeper: sleeper{Probe: name, For: s.lease + s.lease/3}, Key: key, TTL: ttl,
		})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, row.ID)
	}
	rows := make([]*tasker.JobRow, 0, jobs)
	for _, id := range ids {
		rows = append(rows, finished(t, d, id))
	}
	p := probeOf(name)
	if most := p.maxAtOnce.Load(); most != 1 {
		t.Fatalf("%d jobs holding lock key %q ran at once; want 1", most, key)
	}
	for _, done := range rows {
		if done.State != tasker.StateCompleted || done.Attempt != 1 || len(done.Errors) != 0 {
			t.Errorf("job %d finished %s at attempt %d with errors %v; want completed at attempt 1 — waiting for the lock must not count",
				done.ID, done.State, done.Attempt, done.Errors)
		}
	}
	if runs := p.runs.Load(); runs != jobs {
		t.Fatalf("%d runs for %d jobs", runs, jobs)
	}
	// Every lock was released, so the key is free.
	free, err := d.AcquireLock(context.Background(), "job:"+key, "after", time.Second)
	if err != nil || !free {
		t.Fatalf("the lock was left held after every job finished: free=%v err=%v", free, err)
	}
}

// A run whose lock somebody else took — it expired under a stalled worker,
// say — is stopped with ErrLockLost. It still holds the job, so it keeps the
// lease renewed until it returns and records its own outcome; nothing reaps
// it and starts it again on top of itself.
func (s suite) aRunWhoseLockWasTakenStops(t *testing.T, d tasker.LeaseDriver) {
	name := newProbe(t)
	mgr := s.work(t, d, 1)
	key := "lock-" + name
	row, err := mgr.Dispatch(context.Background(), &lockedSleeper{
		sleeper: sleeper{Probe: name, For: time.Minute}, Key: key, TTL: s.lease,
	})
	if err != nil {
		t.Fatal(err)
	}
	p := probeOf(name)
	select {
	case <-p.started:
	case <-time.After(10 * time.Second):
		t.Fatal("the job never started")
	}
	running := get(t, d, row.ID)
	owner := tasker.LeaseOf(running).Owner()
	ctx := ctxFor(t)
	if err := d.ReleaseLock(ctx, "job:"+key, owner); err != nil {
		t.Fatal(err)
	}
	if held, err := d.AcquireLock(ctx, "job:"+key, "intruder", time.Minute); err != nil || !held {
		t.Fatalf("take the lock: held=%v err=%v", held, err)
	}

	select {
	case cause := <-p.causes:
		if !errors.Is(cause, tasker.ErrLockLost) {
			t.Fatalf("the run was stopped with %v, want ErrLockLost", cause)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the run whose lock was taken was never stopped")
	}
	done := finished(t, d, row.ID)
	if done.State != tasker.StateFailed || done.Attempt != 1 || p.runs.Load() != 1 {
		t.Fatalf("finished %s at attempt %d after %d runs; want its own failure, recorded once", done.State, done.Attempt, p.runs.Load())
	}
	if held, err := d.AcquireLock(ctx, "job:"+key, "intruder", time.Minute); err != nil || !held {
		t.Fatalf("the stopped run released a lock that was not its own: held=%v err=%v", held, err)
	}
}

// Stopping a pool waits for the job it is running to return and its outcome
// to be recorded, even though the worker's context is already cancelled — as
// it is when tasker:work shuts down. It used to report itself stopped at
// once, and the outcome, written on the cancelled context, was lost: the job
// stayed running until its lease expired and then ran again.
func (s suite) stoppingAPoolRecordsTheJob(t *testing.T, d tasker.LeaseDriver) {
	name := newProbe(t)
	mgr := tasker.NewManager(tasker.WithDriver(d), tasker.WithNodeID("stopping"), tasker.WithLeaseTimeout(s.lease))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	pool := tasker.NewPool(mgr, "default", 1)
	if err := pool.Start(ctx); err != nil {
		t.Fatal(err)
	}
	row, err := mgr.Dispatch(context.Background(), &sleeper{Probe: name, For: s.lease / 2, Stubborn: true})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-probeOf(name).started:
	case <-time.After(10 * time.Second):
		t.Fatal("the job never started")
	}
	cancel()
	stopCtx, stop := context.WithTimeout(context.Background(), 10*time.Second)
	defer stop()
	if err := pool.Stop(stopCtx); err != nil {
		t.Fatalf("stop: %v", err)
	}
	if got := get(t, d, row.ID); got.State != tasker.StateCompleted {
		t.Fatalf("after Stop returned the job was %s, want completed", got.State)
	}
}

// A row a v0.7 process queued, whose kind is fmt.Sprintf("%T", job), runs on
// a v0.8 worker beside a row this version dispatched with the type's full
// kind: the queue drains across the upgrade.
func (s suite) aV07RowRunsOnAV08Worker(t *testing.T, d tasker.LeaseDriver) {
	ctx := ctxFor(t)
	old, fresh := newProbe(t), newProbe(t)
	payload, err := json.Marshal(&upgradedJob{sleeper{Probe: old, For: time.Millisecond}})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	v07 := &tasker.JobRow{
		UUID: fmt.Sprintf("v07-%d", now.UnixNano()), Queue: "default", Kind: "*drivertest.upgradedJob", Payload: payload,
		State: tasker.StateAvailable, MaxAttempts: 1,
		ScheduledAt: now.Add(-time.Second), CreatedAt: now.Add(-time.Second),
	}
	if err := d.Enqueue(ctx, v07); err != nil {
		t.Fatalf("enqueue the v0.7 row: %v", err)
	}
	mgr := s.work(t, d, 2)
	v08, err := mgr.Dispatch(ctx, &upgradedJob{sleeper{Probe: fresh, For: time.Millisecond}})
	if err != nil {
		t.Fatal(err)
	}
	if want := "lemmego.org/tasker/drivertest.upgradedJob"; v08.Kind != want {
		t.Fatalf("dispatched with kind %q, want %q", v08.Kind, want)
	}
	for _, name := range []string{old, fresh} {
		select {
		case <-probeOf(name).started:
		case <-time.After(15 * time.Second):
			t.Fatalf("the job of probe %s never ran", name)
		}
	}
	for _, id := range []tasker.JobID{v07.ID, v08.ID} {
		deadline := time.Now().Add(10 * time.Second)
		for {
			row := get(t, d, id)
			if row.State == tasker.StateCompleted {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("job %d (%s) is %s, want completed; errors: %v", id, row.Kind, row.State, row.Errors)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
}
