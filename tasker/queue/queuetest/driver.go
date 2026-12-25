package queuetest

import (
	"context"
	"slices"
	"time"

	"lemmego.org/tasker"
)

// driver is the tasker.Driver FakeQueue swaps in: enqueues are recorded and
// nothing is ever claimed, so a running worker finds no work. The queries a
// dashboard or a command makes answer from what was recorded; the rest of
// the driver — nodes, leadership, locks, housekeeping — succeeds and does
// nothing.
type driver struct{ q *FakeQueue }

var _ tasker.Driver = (*driver)(nil)

func (d *driver) Enqueue(_ context.Context, job *tasker.JobRow) error {
	d.q.record(job)
	return nil
}

func (d *driver) EnqueueBatch(_ context.Context, jobs []*tasker.JobRow) error {
	d.q.record(jobs...)
	return nil
}

func (d *driver) Claim(context.Context, tasker.QueueName, tasker.NodeID, int) ([]*tasker.JobRow, error) {
	return nil, nil
}

func (d *driver) Complete(context.Context, tasker.JobID, []byte) error { return nil }
func (d *driver) Fail(context.Context, tasker.JobID, error) error      { return nil }
func (d *driver) ScheduleRetry(context.Context, tasker.JobID, error, time.Time) error {
	return nil
}

func (d *driver) find(id tasker.JobID) (*tasker.JobRow, error) {
	for _, p := range d.q.Pushed() {
		if p.Row.ID == id {
			row := *p.Row
			return &row, nil
		}
	}
	return nil, tasker.ErrJobNotFound
}

func (d *driver) Retry(_ context.Context, id tasker.JobID) (*tasker.JobRow, error) {
	return d.find(id)
}
func (d *driver) RetryBatch(context.Context, []tasker.JobID) error { return nil }
func (d *driver) Cancel(_ context.Context, id tasker.JobID) (*tasker.JobRow, error) {
	return d.find(id)
}
func (d *driver) CancelBatch(context.Context, []tasker.JobID) error { return nil }
func (d *driver) GetByID(_ context.Context, id tasker.JobID) (*tasker.JobRow, error) {
	return d.find(id)
}

func (d *driver) QueryJobs(_ context.Context, filter tasker.JobFilter) ([]*tasker.JobRow, int64, error) {
	var rows []*tasker.JobRow
	for _, p := range d.q.Pushed() {
		if len(filter.Queues) > 0 && !slices.Contains(filter.Queues, p.Row.Queue) {
			continue
		}
		if len(filter.Kinds) > 0 && !slices.Contains(filter.Kinds, p.Row.Kind) {
			continue
		}
		row := *p.Row
		rows = append(rows, &row)
	}
	return rows, int64(len(rows)), nil
}

func (d *driver) QueueStats(_ context.Context, queue tasker.QueueName) (*tasker.QueueStats, error) {
	return &tasker.QueueStats{Queue: queue}, nil
}
func (d *driver) GlobalStats(context.Context) (*tasker.GlobalStats, error) {
	return &tasker.GlobalStats{}, nil
}
func (d *driver) JobStats(_ context.Context, kind string) (*tasker.JobTypeStats, error) {
	return &tasker.JobTypeStats{Kind: kind}, nil
}

func (d *driver) Ping(context.Context) error { return nil }
func (d *driver) Close() error               { return nil }

func (d *driver) RegisterNode(context.Context, tasker.NodeInfo, time.Duration) error { return nil }
func (d *driver) DeregisterNode(context.Context, tasker.NodeID) error                { return nil }
func (d *driver) Heartbeat(context.Context, tasker.NodeID, time.Duration) error      { return nil }
func (d *driver) ListNodes(context.Context) ([]tasker.NodeInfo, error)               { return nil, nil }
func (d *driver) LeaderElection(context.Context, tasker.NodeID, time.Duration) (bool, error) {
	return false, nil
}
func (d *driver) IsLeader(context.Context, tasker.NodeID) (bool, error) { return false, nil }
func (d *driver) ResignLeadership(context.Context, tasker.NodeID) error { return nil }
func (d *driver) AcquireLock(context.Context, string, tasker.NodeID, time.Duration) (bool, error) {
	return true, nil
}
func (d *driver) ReleaseLock(context.Context, string, tasker.NodeID) error { return nil }
func (d *driver) RequeueStale(context.Context, time.Duration) (int64, error) {
	return 0, nil
}
func (d *driver) Prune(context.Context, time.Time, []tasker.State) (int64, error) { return 0, nil }
