package scheduler

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"lemmego.org/clock"
	"lemmego.org/event"
	"lemmego.org/tasker"
)

// recordingDriver keeps what is enqueued.
type recordingDriver struct {
	tasker.Driver
	mu   sync.Mutex
	rows []*tasker.JobRow
	err  error
}

func (d *recordingDriver) Enqueue(_ context.Context, row *tasker.JobRow) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.err != nil {
		return d.err
	}
	d.rows = append(d.rows, row)
	return nil
}

func (d *recordingDriver) enqueued() []*tasker.JobRow {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]*tasker.JobRow(nil), d.rows...)
}

// memLocker is a Locker in memory, shared by schedulers in a test the way
// a database or Redis is shared by processes.
type memLocker struct {
	mu    sync.Mutex
	held  map[string]memLock
	taken int
}

type memLock struct {
	owner   tasker.NodeID
	expires time.Time
}

func (l *memLocker) AcquireLock(_ context.Context, key string, owner tasker.NodeID, ttl time.Duration) (bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.held == nil {
		l.held = map[string]memLock{}
	}
	if cur, ok := l.held[key]; ok && cur.owner != owner && time.Now().Before(cur.expires) {
		return false, nil
	}
	l.held[key] = memLock{owner: owner, expires: time.Now().Add(ttl)}
	l.taken++
	return true, nil
}

func (l *memLocker) ReleaseLock(_ context.Context, key string, owner tasker.NodeID) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if cur, ok := l.held[key]; ok && cur.owner == owner {
		delete(l.held, key)
	}
	return nil
}

func (l *memLocker) keys() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var keys []string
	for k := range l.held {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

type pruneJob struct {
	Days int `json:"days"`
}

func (*pruneJob) Handle(context.Context) error { return nil }

func frozen(at string) *clock.Clock {
	c := clock.New()
	c.Freeze(utc(at))
	return c
}

func load(t *testing.T, s *Scheduler, declare func(*Schedule)) {
	t.Helper()
	plan := NewSchedule(nil)
	declare(plan)
	if err := s.Load(plan); err != nil {
		t.Fatal(err)
	}
}

// Travelling the application's clock is what makes a task due: the
// scheduler reads that clock, not the system's.
func TestTravellingTheClockMakesATaskDue(t *testing.T) {
	driver := &recordingDriver{}
	c := frozen("2026-12-25T02:58Z")
	s := New(tasker.NewManager(tasker.WithDriver(driver)), WithClock(c))
	load(t, s, func(p *Schedule) { p.Job(&pruneJob{Days: 30}).DailyAt("03:00") })

	if runs := s.RunDue(context.Background()); len(runs) != 0 {
		t.Fatalf("at 02:58 ran %v", runs)
	}
	c.Travel(2 * time.Minute)
	runs := s.RunDue(context.Background())
	if len(runs) != 1 || runs[0].ID != "scheduler.pruneJob" || runs[0].Err != nil || runs[0].InProcess {
		t.Fatalf("at 03:00 runs = %+v, want one dispatch of the job", runs)
	}
	rows := driver.enqueued()
	if len(rows) != 1 || rows[0].Kind != "lemmego.org/tasker/scheduler.pruneJob" || !strings.Contains(string(rows[0].Payload), `"days":30`) {
		t.Fatalf("enqueued %+v, want the job by its full kind with its value", rows)
	}
	if !runs[0].At.Equal(utc("2026-12-25T03:00Z")) {
		t.Errorf("At = %s, want the minute it was due", runs[0].At)
	}
}

// The running scheduler's loop reads the clock too: travelling it while the
// scheduler runs fires the task on the next tick.
func TestTheRunningSchedulerSeesTheClockTravel(t *testing.T) {
	c := frozen("2026-12-25T02:58Z")
	ran := make(chan time.Time, 4)
	s := New(nil, WithClock(c))
	load(t, s, func(p *Schedule) {
		p.Call("nightly", func(ctx context.Context) error { ran <- c.Now(); return nil }).DailyAt("03:00")
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := s.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Stop(context.Background()) }()

	select {
	case at := <-ran:
		t.Fatalf("ran at %s before the clock reached 03:00", at)
	case <-time.After(1500 * time.Millisecond):
	}
	c.TravelTo(utc("2026-12-25T03:00Z").Add(5 * time.Second))
	select {
	case <-ran:
	case <-time.After(3 * time.Second):
		t.Fatal("the task did not run after the clock travelled to 03:00")
	}
	select {
	case at := <-ran:
		t.Fatalf("ran a second time in the same minute, at %s", at)
	case <-time.After(1500 * time.Millisecond):
	}
}

type registrar struct{ l *event.Listeners }

func (r registrar) Events() *event.Listeners { return r.l }

// Hooks run in order around a run; a failure reaches OnFailure, After, the
// listeners and a TaskFailed event, and a panic is recovered as one.
func TestHooksAndFailureEvents(t *testing.T) {
	listeners := event.New()
	var mu sync.Mutex
	var order []string
	note := func(s string) {
		mu.Lock()
		order = append(order, s)
		mu.Unlock()
	}
	var failed []TaskFailed
	var finished int
	event.Listen(registrar{listeners}, func(_ context.Context, e TaskFailed) error {
		mu.Lock()
		failed = append(failed, e)
		mu.Unlock()
		return nil
	})
	event.Listen(registrar{listeners}, func(_ context.Context, e TaskFinished) error {
		mu.Lock()
		finished++
		mu.Unlock()
		return nil
	})
	ctx := event.WithListeners(context.Background(), listeners)
	broken := errors.New("the feed is down")

	c := frozen("2026-12-25T10:00Z")
	s := New(nil, WithClock(c))
	load(t, s, func(p *Schedule) {
		p.Call("sync-feed", func(context.Context) error { note("run"); return broken }).EveryMinute().
			Before(func(context.Context) { note("before") }).
			OnSuccess(func(context.Context, Run) { note("success") }).
			OnFailure(func(_ context.Context, r Run) { note("failure: " + r.Err.Error()) }).
			After(func(_ context.Context, r Run) { note("after") })
		p.Call("panics", func(context.Context) error { panic("nil map") }).EveryMinute()
		p.Call("fine", func(context.Context) error { return nil }).EveryMinute().
			OnSuccess(func(context.Context, Run) { note("fine succeeded") })
	})

	runs := s.Tick(ctx, c.Now())
	if len(runs) != 3 {
		t.Fatalf("%d runs, want 3", len(runs))
	}
	if !errors.Is(runs[0].Err, broken) {
		t.Errorf("sync-feed Err = %v", runs[0].Err)
	}
	var panicked *PanicError
	if !errors.As(runs[1].Err, &panicked) || panicked.Value != "nil map" || len(panicked.Stack) == 0 {
		t.Errorf("panics Err = %v, want a *PanicError with its stack", runs[1].Err)
	}
	if runs[2].Err != nil {
		t.Errorf("fine Err = %v", runs[2].Err)
	}
	mu.Lock()
	defer mu.Unlock()
	feed := slices.DeleteFunc(slices.Clone(order), func(s string) bool { return s == "fine succeeded" })
	if want := []string{"before", "run", "failure: the feed is down", "after"}; !slices.Equal(feed, want) {
		t.Errorf("hook order = %v, want %v", feed, want)
	}
	if !slices.Contains(order, "fine succeeded") {
		t.Error("OnSuccess did not run for the task that succeeded")
	}
	if len(failed) != 2 || finished != 3 {
		t.Errorf("%d TaskFailed and %d TaskFinished events, want 2 and 3", len(failed), finished)
	}
	for _, e := range failed {
		if e.ID != "sync-feed" && e.ID != "panics" {
			t.Errorf("TaskFailed for %q", e.ID)
		}
	}
}

// A failed dispatch is the run's failure, for a queued job.
func TestAFailedDispatchIsTheRunsFailure(t *testing.T) {
	refused := errors.New("the queue is unreachable")
	c := frozen("2026-12-25T10:00Z")
	s := New(tasker.NewManager(tasker.WithDriver(&recordingDriver{err: refused})), WithClock(c))
	var got error
	load(t, s, func(p *Schedule) {
		p.Job[*pruneJob]().EveryMinute().OnFailure(func(_ context.Context, r Run) { got = r.Err })
	})
	runs := s.RunDue(context.Background())
	if len(runs) != 1 || !errors.Is(runs[0].Err, refused) || !errors.Is(got, refused) {
		t.Fatalf("runs = %+v, OnFailure saw %v", runs, got)
	}
}

// WithoutOverlapping skips a firing while the previous run still holds the
// lock, and runs again once it is done.
func TestWithoutOverlappingSkipsWhileThePreviousRunIsGoing(t *testing.T) {
	locks := &memLocker{}
	c := frozen("2026-12-25T10:00Z")
	release := make(chan struct{})
	started := make(chan struct{}, 4)
	var runs atomic.Int32
	listeners := event.New()
	var skipped []TaskSkipped
	var mu sync.Mutex
	event.Listen(registrar{listeners}, func(_ context.Context, e TaskSkipped) error {
		mu.Lock()
		skipped = append(skipped, e)
		mu.Unlock()
		return nil
	})
	ctx := event.WithListeners(context.Background(), listeners)

	s := New(nil, WithClock(c), WithLocker(locks))
	load(t, s, func(p *Schedule) {
		p.Call("import", func(context.Context) error {
			runs.Add(1)
			started <- struct{}{}
			<-release
			return nil
		}).EveryMinute().WithoutOverlapping(10 * time.Minute)
	})

	first := make(chan []Run)
	go func() { first <- s.Tick(ctx, utc("2026-12-25T10:00Z")) }()
	<-started
	second := make(chan []Run, 1)
	go func() { second <- s.Tick(ctx, utc("2026-12-25T10:01Z")) }()
	select {
	case r := <-second:
		if len(r) != 0 {
			close(release)
			t.Fatalf("a second run started while the first held the lock: %+v", r)
		}
	case <-started:
		close(release)
		t.Fatal("a second run started while the first held the lock")
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("the second firing neither ran nor was skipped")
	}
	close(release)
	if r := <-first; len(r) != 1 || r[0].Err != nil {
		t.Fatalf("first run = %+v", r)
	}
	if third := s.Tick(ctx, utc("2026-12-25T10:02Z")); len(third) != 1 {
		t.Fatalf("after the first run finished, the next firing ran %d times, want 1", len(third))
	}
	if n := runs.Load(); n != 2 {
		t.Fatalf("%d runs, want 2", n)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(skipped) != 1 || skipped[0].Reason != SkipOverlapping || skipped[0].ID != "import" {
		t.Fatalf("TaskSkipped = %+v", skipped)
	}
	if keys := locks.keys(); len(keys) != 0 {
		t.Errorf("locks still held after the runs: %v", keys)
	}
}

// A queued job holds its overlap lock from the dispatch until a worker is
// done with it: the dispatch carries the key for the worker to release.
func TestWithoutOverlappingHoldsAQueuedJobsLockUntilAWorkerReleasesIt(t *testing.T) {
	locks := &memLocker{}
	driver := &recordingDriver{}
	c := frozen("2026-12-25T10:00Z")
	s := New(tasker.NewManager(tasker.WithDriver(driver)), WithClock(c), WithLocker(locks))
	load(t, s, func(p *Schedule) { p.Job[*pruneJob]().EveryFiveMinutes().WithoutOverlapping() })

	if runs := s.RunDue(context.Background()); len(runs) != 1 {
		t.Fatalf("first firing: %+v", runs)
	}
	c.Travel(5 * time.Minute)
	if runs := s.RunDue(context.Background()); len(runs) != 0 {
		t.Fatalf("queued again while the first is unfinished: %+v", runs)
	}
	row := driver.enqueued()[0]
	key, owner := row.Metadata[tasker.MetaReleaseLock], row.Metadata[tasker.MetaReleaseLockOwner]
	if key != "schedule:overlap:scheduler.pruneJob" || owner == "" {
		t.Fatalf("metadata = %v, want the lock for the worker to release", row.Metadata)
	}
	_ = locks.ReleaseLock(context.Background(), key, tasker.NodeID(owner)) // what the worker does when it finishes
	c.Travel(5 * time.Minute)
	if runs := s.RunDue(context.Background()); len(runs) != 1 {
		t.Fatalf("after the worker released it: %+v", runs)
	}
}

// Two schedulers running one schedule, ticking the same minutes at once:
// an OnOneRunner task runs once per firing, the other task in both.
func TestOnOneRunnerRunsEachFiringOnce(t *testing.T) {
	locks := &memLocker{}
	var once, everywhere atomic.Int32
	declare := func(p *Schedule) {
		p.Call("rollup", func(context.Context) error { once.Add(1); return nil }).EveryMinute().OnOneRunner()
		p.Call("heartbeat", func(context.Context) error { everywhere.Add(1); return nil }).EveryMinute()
	}
	a := New(nil, WithLocker(locks), WithOwner("a"))
	b := New(nil, WithLocker(locks), WithOwner("b"))
	load(t, a, declare)
	load(t, b, declare)

	start := utc("2026-12-25T10:00Z")
	for i := range 5 {
		slot := start.Add(time.Duration(i) * time.Minute)
		var wg sync.WaitGroup
		wg.Go(func() { a.Tick(context.Background(), slot) })
		wg.Go(func() { b.Tick(context.Background(), slot) })
		wg.Wait()
	}
	if n := once.Load(); n != 5 {
		t.Errorf("the OnOneRunner task ran %d times over 5 firings, want 5", n)
	}
	if n := everywhere.Load(); n != 10 {
		t.Errorf("the other task ran %d times, want 10", n)
	}
	// Each scheduler releases the minute it won at its next win, so what is
	// left is at most the last minute's key per winner.
	if keys := locks.keys(); len(keys) > 2 {
		t.Errorf("%d one-runner keys left: %v", len(keys), keys)
	}
}

// Conditions read the firing's minute on the task's wall clock.
func TestConditions(t *testing.T) {
	var ran []string
	var mu sync.Mutex
	note := func(name string) func(context.Context) error {
		return func(context.Context) error {
			mu.Lock()
			ran = append(ran, name)
			mu.Unlock()
			return nil
		}
	}
	paused := true
	s := New(nil)
	load(t, s, func(p *Schedule) {
		p.Call("office", note("office")).Hourly().Between("09:00", "17:00").Timezone("Asia/Dhaka")
		p.Call("night", note("night")).Hourly().Between("22:00", "06:00").Timezone("Asia/Dhaka")
		p.Call("quiet", note("quiet")).Hourly().UnlessBetween("09:00", "17:00").Timezone("Asia/Dhaka")
		p.Call("when", note("when")).Hourly().When(func(context.Context) bool { return !paused })
		p.Call("skip", note("skip")).Hourly().Skip(func(context.Context) bool { return paused })
	})
	tick := func(when string) []string {
		mu.Lock()
		ran = nil
		mu.Unlock()
		s.Tick(context.Background(), utc(when))
		mu.Lock()
		defer mu.Unlock()
		out := slices.Clone(ran)
		slices.Sort(out)
		return out
	}
	// 04:00Z is 10:00 in Dhaka; 17:00Z is 23:00.
	if got := tick("2026-12-25T04:00Z"); !slices.Equal(got, []string{"office"}) {
		t.Errorf("at 10:00 Dhaka ran %v", got)
	}
	if got := tick("2026-12-25T17:00Z"); !slices.Equal(got, []string{"night", "quiet"}) {
		t.Errorf("at 23:00 Dhaka ran %v", got)
	}
	paused = false
	if got := tick("2026-12-25T11:00Z"); !slices.Equal(got, []string{"office", "skip", "when"}) {
		t.Errorf("at 17:00 Dhaka, unpaused, ran %v", got)
	}
}

func TestTasksDescribesTheSchedule(t *testing.T) {
	c := frozen("2026-12-25T10:30Z")
	s := New(tasker.NewManager(tasker.WithDriver(&recordingDriver{})), WithClock(c))
	load(t, s, func(p *Schedule) {
		p.Job[*pruneJob]().DailyAt("09:00").Timezone("Asia/Dhaka").OnQueue("maintenance").WithoutOverlapping()
		p.Call("refresh", func(context.Context) error { return nil }).EveryFifteenMinutes().Between("08:00", "18:00").OnOneRunner()
		p.Add(ScheduledJob{ID: "legacy", Schedule: "17 * * * *", Job: &pruneJob{}, Location: time.UTC})
	})
	infos := s.Tasks()
	if len(infos) != 3 {
		t.Fatalf("%d tasks", len(infos))
	}
	prune := infos[0]
	if prune.Name != "scheduler.pruneJob" || prune.Description != "daily at 09:00" || prune.Location.String() != "Asia/Dhaka" ||
		!prune.Queued || prune.Queue != "maintenance" || !prune.WithoutOverlapping || !prune.Next.Equal(utc("2026-12-26T03:00Z")) {
		t.Errorf("prune = %+v", prune)
	}
	refresh := infos[1]
	if refresh.Queued || !refresh.OnOneRunner || refresh.Next != utc("2026-12-25T10:45Z") ||
		!slices.Equal(refresh.Conditions, []string{"between 08:00 and 18:00"}) {
		t.Errorf("refresh = %+v", refresh)
	}
	if legacy := s.List()[2]; legacy.ID != "legacy" || legacy.Schedule != "17 * * * *" {
		t.Errorf("List()[2] = %+v", legacy)
	}
}

// A closure sent to a worker is queued as a CallJob naming it.
func TestACallOnAQueueIsQueuedByName(t *testing.T) {
	driver := &recordingDriver{}
	s := New(tasker.NewManager(tasker.WithDriver(driver)))
	load(t, s, func(p *Schedule) {
		p.Call("warm-cache", func(context.Context) error { return nil }).Hourly().OnQueue("low")
	})
	runs := s.Tick(context.Background(), utc("2026-12-25T10:00Z"))
	if len(runs) != 1 || runs[0].InProcess {
		t.Fatalf("runs = %+v", runs)
	}
	rows := driver.enqueued()
	if len(rows) != 1 || rows[0].Kind != "lemmego.org/tasker/scheduler.CallJob" || rows[0].Queue != "low" ||
		!strings.Contains(string(rows[0].Payload), `"task":"warm-cache"`) {
		t.Fatalf("enqueued %+v", rows)
	}
}

// A schedule's mistakes fail Load together, and nothing is added.
func TestLoadRefusesAScheduleWithMistakes(t *testing.T) {
	s := New(nil)
	plan := NewSchedule(nil)
	plan.Call("a", func(context.Context) error { return nil }).DailyAt("24:00")
	plan.Job[*pruneJob]().Daily()
	plan.Call("b", func(context.Context) error { return nil }).Cron("61 * * * *")
	err := s.Load(plan)
	if err == nil || !strings.Contains(err.Error(), `"24:00"`) {
		t.Fatalf("Load = %v", err)
	}
	plan = NewSchedule(nil)
	plan.Job[*pruneJob]().Daily()
	plan.Call("b", func(context.Context) error { return nil }).Cron("61 * * * *")
	err = s.Load(plan)
	if err == nil || !strings.Contains(err.Error(), errNoManager.Error()) || !strings.Contains(err.Error(), `"61 * * * *"`) {
		t.Fatalf("Load = %v, want both the missing queue and the bad expression", err)
	}
	if len(s.List()) != 0 {
		t.Fatalf("a refused schedule added %v", s.List())
	}
}

func BenchmarkTickNothingDue(b *testing.B) {
	c := frozen("2026-12-25T10:30Z")
	s := New(tasker.NewManager(tasker.WithDriver(&recordingDriver{})), WithClock(c))
	plan := NewSchedule(nil)
	for i := range 30 {
		plan.Call("t"+string(rune('a'+i%26))+string(rune('a'+i/26)), func(context.Context) error { return nil }).DailyAt("03:00")
	}
	if err := s.Load(plan); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		s.lastSlot = time.Time{}
		s.tick(context.Background())
	}
}
