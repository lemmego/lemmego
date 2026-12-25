package tasker

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"
)

type releaseDriver struct {
	Driver
	released []string
}

func (d *releaseDriver) Complete(context.Context, JobID, []byte) error                { return nil }
func (d *releaseDriver) Fail(context.Context, JobID, error) error                     { return nil }
func (d *releaseDriver) ScheduleRetry(context.Context, JobID, error, time.Time) error { return nil }
func (d *releaseDriver) ReleaseLock(_ context.Context, key string, owner NodeID) error {
	d.released = append(d.released, key+"@"+string(owner))
	return nil
}

// A job queued holding a lock (ReleaseLockWhenDone) has it released by the
// worker that finishes it — completed, or failed for good — and not after
// an attempt that will be retried.
func TestAJobReleasesTheLockItWasQueuedWithWhenItIsDone(t *testing.T) {
	var opts dispatchOptions
	ReleaseLockWhenDone("schedule:overlap:prune", "sched-1/abc")(&opts)
	for _, c := range []struct {
		state State
		want  int
	}{
		{StateCompleted, 1},
		{StateFailed, 1},
		{StateRetryable, 0},
	} {
		driver := &releaseDriver{}
		w := &worker{manager: NewManager(WithDriver(driver))}
		row := &JobRow{ID: 1, Kind: "k", Metadata: opts.metadata}
		w.record(context.Background(), row, Lease{}, nil, execResult{state: c.state, err: errors.New("x")}, slog.Default())
		if len(driver.released) != c.want {
			t.Errorf("%s: released %v, want %d release", c.state, driver.released, c.want)
		}
		if c.want == 1 && driver.released[0] != "schedule:overlap:prune@sched-1/abc" {
			t.Errorf("%s: released %v", c.state, driver.released)
		}
	}
	// A job queued without one releases nothing.
	driver := &releaseDriver{}
	w := &worker{manager: NewManager(WithDriver(driver))}
	w.record(context.Background(), &JobRow{ID: 2}, Lease{}, nil, execResult{state: StateCompleted}, slog.Default())
	if len(driver.released) != 0 {
		t.Errorf("released %v for a job queued without a lock", driver.released)
	}
}
