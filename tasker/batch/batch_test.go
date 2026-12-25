package batch

import (
	"context"
	"errors"
	"testing"

	"lemmego.org/tasker"
)

type batchDriver struct {
	tasker.Driver
	rows       []*tasker.JobRow
	queryErr   error
	enqueueErr error
	retried    []tasker.JobID
	cancelled  []tasker.JobID
}

func (d *batchDriver) EnqueueBatch(_ context.Context, rows []*tasker.JobRow) error {
	d.rows = rows
	return d.enqueueErr
}

func (d *batchDriver) RetryBatch(_ context.Context, ids []tasker.JobID) error {
	d.retried = ids
	return nil
}

func (d *batchDriver) CancelBatch(_ context.Context, ids []tasker.JobID) error {
	d.cancelled = ids
	return nil
}

func (d *batchDriver) QueryJobs(_ context.Context, filter tasker.JobFilter) ([]*tasker.JobRow, int64, error) {
	if filter.Limit != 1000 {
		panic("batch query must keep the documented row bound")
	}
	return d.rows, int64(len(d.rows)), d.queryErr
}

type batchJob struct{}

func (batchJob) Handle(context.Context) error { return nil }

func init() { tasker.Register[*batchJob]() }

func TestBatchDispatchRetryCancelAndQueryByBatchID(t *testing.T) {
	ctx := context.Background()
	driver := &batchDriver{}
	manager := tasker.NewManager(tasker.WithDriver(driver), tasker.WithNodeID("batch-test"))
	batcher := New(manager)

	dispatched, err := batcher.Dispatch(ctx, []tasker.Job{batchJob{}, batchJob{}})
	if err != nil || len(dispatched) != 2 {
		t.Fatalf("dispatch returned %#v, %v", dispatched, err)
	}
	if len(driver.rows) != 2 {
		t.Fatalf("driver received %d jobs", len(driver.rows))
	}
	driver.rows[0].BatchID = "first"
	driver.rows[1].BatchID = "second"
	matched, err := batcher.QueryByBatchID(ctx, "second")
	if err != nil || len(matched) != 1 || matched[0].BatchID != "second" {
		t.Fatalf("query returned %#v, %v", matched, err)
	}
	if err := batcher.Retry(ctx, []tasker.JobID{1, 2}); err != nil {
		t.Fatal(err)
	}
	if err := batcher.Cancel(ctx, []tasker.JobID{3}); err != nil {
		t.Fatal(err)
	}
	if len(driver.retried) != 2 || len(driver.cancelled) != 1 {
		t.Fatalf("retry/cancel ids = %#v / %#v", driver.retried, driver.cancelled)
	}
}

func TestBatchPropagatesDriverFailures(t *testing.T) {
	want := errors.New("driver unavailable")
	driver := &batchDriver{enqueueErr: want}
	batcher := New(tasker.NewManager(tasker.WithDriver(driver)))
	if _, err := batcher.Dispatch(context.Background(), []tasker.Job{batchJob{}}); !errors.Is(err, want) {
		t.Fatalf("dispatch error = %v", err)
	}
	driver.enqueueErr = nil
	driver.queryErr = want
	if rows, err := batcher.QueryByBatchID(context.Background(), "any"); !errors.Is(err, want) || rows != nil {
		t.Fatalf("query result = %#v, %v", rows, err)
	}
}
