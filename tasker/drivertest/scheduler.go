package drivertest

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"lemmego.org/clock"
	"lemmego.org/tasker"
	"lemmego.org/tasker/scheduler"
)

// OpenDriver returns a fresh driver, closed when t ends.
type OpenDriver func(t *testing.T) tasker.Driver

// SchedulerLocks runs the scheduler's lock-backed controls against a driver
// from open, as the lock backend two schedulers share — two processes, as
// far as the locks can tell:
//
//   - OnOneRunner: both tick the same minutes at the same moment, and the
//     task runs once per minute;
//   - WithoutOverlapping, in process: a run still going makes the other
//     scheduler skip the next firing;
//   - WithoutOverlapping, queued: a real worker holds the lock from the
//     dispatch until the job finishes, and the scheduler queues it again
//     only then;
//   - WithoutOverlapping, cancelled: cancelling the queued job — through
//     the manager, as the dashboard and queue.Cancel do, through the
//     driver, or in a batch — releases the lock, so the next firing runs
//     rather than waiting out the lock's expiry.
func SchedulerLocks(t *testing.T, open OpenDriver) {
	t.Run("OnOneRunner", func(t *testing.T) { oneRunner(t, open(t)) })
	t.Run("WithoutOverlapping in process", func(t *testing.T) { overlapInProcess(t, open(t)) })
	t.Run("WithoutOverlapping queued", func(t *testing.T) { overlapQueued(t, open(t)) })
	for _, how := range []string{"manager", "driver", "batch"} {
		t.Run("WithoutOverlapping cancelled by "+how, func(t *testing.T) { overlapCancelled(t, open(t), how) })
	}
}

func twoSchedulers(t *testing.T, d tasker.Driver, at time.Time, declare func(*scheduler.Schedule)) (*scheduler.Scheduler, *scheduler.Scheduler, *clock.Clock) {
	t.Helper()
	c := clock.New()
	c.Freeze(at)
	var out [2]*scheduler.Scheduler
	for i, owner := range []string{"scheduler-a", "scheduler-b"} {
		s := scheduler.New(tasker.NewManager(tasker.WithDriver(d)), scheduler.WithClock(c), scheduler.WithOwner(owner))
		plan := scheduler.NewSchedule(nil)
		declare(plan)
		if err := s.Load(plan); err != nil {
			t.Fatal(err)
		}
		out[i] = s
	}
	return out[0], out[1], c
}

func oneRunner(t *testing.T, d tasker.Driver) {
	var once, both atomic.Int32
	a, b, _ := twoSchedulers(t, d, time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC), func(p *scheduler.Schedule) {
		p.Call("rollup", func(context.Context) error { once.Add(1); return nil }).EveryMinute().OnOneRunner()
		p.Call("heartbeat", func(context.Context) error { both.Add(1); return nil }).EveryMinute()
	})
	start := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	const firings = 6
	for i := range firings {
		slot := start.Add(time.Duration(i) * time.Minute)
		var wg sync.WaitGroup
		gate := make(chan struct{})
		for _, s := range []*scheduler.Scheduler{a, b} {
			wg.Go(func() {
				<-gate
				for _, run := range s.Tick(context.Background(), slot) {
					if run.Err != nil {
						t.Errorf("%s at %s: %v", run.ID, slot.Format("15:04"), run.Err)
					}
				}
			})
		}
		close(gate)
		wg.Wait()
	}
	if n := once.Load(); n != firings {
		t.Errorf("the OnOneRunner task ran %d times over %d firings in two schedulers, want %d", n, firings, firings)
	}
	if n := both.Load(); n != 2*firings {
		t.Errorf("the other task ran %d times, want %d", n, 2*firings)
	}
}

func overlapInProcess(t *testing.T, d tasker.Driver) {
	started := make(chan struct{}, 4)
	release := make(chan struct{})
	var runs atomic.Int32
	at := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	a, b, _ := twoSchedulers(t, d, at, func(p *scheduler.Schedule) {
		p.Call("import", func(context.Context) error {
			runs.Add(1)
			started <- struct{}{}
			<-release
			return nil
		}).EveryMinute().WithoutOverlapping(time.Hour)
	})
	first := make(chan []scheduler.Run, 1)
	go func() { first <- a.Tick(context.Background(), at) }()
	select {
	case <-started:
	case <-time.After(10 * time.Second):
		t.Fatal("the first run did not start")
	}
	second := make(chan []scheduler.Run, 1)
	go func() { second <- b.Tick(context.Background(), at.Add(time.Minute)) }()
	select {
	case r := <-second:
		if len(r) != 0 {
			close(release)
			t.Fatalf("the other scheduler ran it while the first run held the lock: %+v", r)
		}
	case <-started:
		close(release)
		t.Fatal("the other scheduler started a run while the first held the lock")
	case <-time.After(10 * time.Second):
		close(release)
		t.Fatal("the other scheduler's firing neither ran nor was skipped")
	}
	close(release)
	if r := <-first; len(r) != 1 || r[0].Err != nil {
		t.Fatalf("first run: %+v", r)
	}
	if r := b.Tick(context.Background(), at.Add(2*time.Minute)); len(r) != 1 || r[0].Err != nil {
		t.Fatalf("once the first run finished, the next firing: %+v", r)
	}
	if n := runs.Load(); n != 2 {
		t.Fatalf("%d runs, want 2", n)
	}
}

// overlapJob blocks until its test lets it go.
type overlapJob struct {
	Run int `json:"run"`
}

var overlapGate struct {
	sync.Mutex
	started chan int
	release chan struct{}
}

func (j *overlapJob) Handle(ctx context.Context) error {
	overlapGate.Lock()
	started, release := overlapGate.started, overlapGate.release
	overlapGate.Unlock()
	started <- j.Run
	select {
	case <-release:
	case <-ctx.Done():
	}
	return nil
}

func init() { tasker.Register[*overlapJob]() }

func overlapQueued(t *testing.T, d tasker.Driver) {
	overlapGate.Lock()
	overlapGate.started, overlapGate.release = make(chan int, 4), make(chan struct{})
	started, release := overlapGate.started, overlapGate.release
	overlapGate.Unlock()

	at := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	a, b, _ := twoSchedulers(t, d, at, func(p *scheduler.Schedule) {
		p.Job(&overlapJob{Run: 1}).EveryMinute().WithoutOverlapping(time.Hour)
	})
	if r := a.Tick(context.Background(), at); len(r) != 1 || r[0].Err != nil {
		t.Fatalf("first firing: %+v", r)
	}

	mgr := tasker.NewManager(tasker.WithDriver(d))
	pool := tasker.NewPool(mgr, "default", 1)
	ctx, cancel := context.WithCancel(context.Background())
	if err := pool.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cancel()
		stopCtx, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		_ = pool.Stop(stopCtx)
	})
	select {
	case <-started:
	case <-time.After(15 * time.Second):
		t.Fatal("no worker ran the queued job")
	}
	if r := b.Tick(context.Background(), at.Add(time.Minute)); len(r) != 0 {
		close(release)
		t.Fatalf("queued again while a worker was running the first: %+v", r)
	}
	close(release)

	// The worker releases the lock once it has recorded the job finished;
	// until then the scheduler keeps skipping.
	deadline := time.Now().Add(15 * time.Second)
	for minute := 2; ; minute++ {
		if r := b.Tick(context.Background(), at.Add(time.Duration(minute)*time.Minute)); len(r) == 1 {
			if r[0].Err != nil {
				t.Fatal(r[0].Err)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the lock was never released after the worker finished the job")
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// overlapCancelled queues a WithoutOverlapping job that no worker runs,
// cancels it, and expects the next firing to queue it again.
func overlapCancelled(t *testing.T, d tasker.Driver, how string) {
	at := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	a, b, _ := twoSchedulers(t, d, at, func(p *scheduler.Schedule) {
		p.Job(&overlapJob{Run: 1}).EveryMinute().WithoutOverlapping(24 * time.Hour)
	})
	ctx := context.Background()
	if r := a.Tick(ctx, at); len(r) != 1 || r[0].Err != nil {
		t.Fatalf("first firing: %+v", r)
	}
	if r := b.Tick(ctx, at.Add(time.Minute)); len(r) != 0 {
		t.Fatalf("queued again while the first was still queued: %+v", r)
	}
	rows, _, err := d.QueryJobs(ctx, tasker.JobFilter{Limit: 10})
	if err != nil || len(rows) != 1 {
		t.Fatalf("queued jobs: %d, err %v; want the one", len(rows), err)
	}
	id := rows[0].ID
	switch how {
	case "manager":
		_, err = tasker.NewManager(tasker.WithDriver(d)).Cancel(ctx, id)
	case "driver":
		_, err = d.Cancel(ctx, id)
	case "batch":
		err = d.CancelBatch(ctx, []tasker.JobID{id})
	}
	if err != nil {
		t.Fatalf("cancel: %v", err)
	}
	if r := b.Tick(ctx, at.Add(2*time.Minute)); len(r) != 1 || r[0].Err != nil {
		t.Fatalf("the firing after the queued job was cancelled ran %+v; want it queued again — the cancelled job kept the lock", r)
	}
}
