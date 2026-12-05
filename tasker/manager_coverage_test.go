package tasker

import (
	"context"
	"testing"
	"time"
)

func TestManagerDelegatesDriverOperations(t *testing.T) {
	ctx := context.Background()
	mgr := NewManager(WithDriver(poolTestDriver{}), WithDefaultTimeout(time.Second))
	if mgr.Driver() == nil || mgr.Config().DefaultTimeout != time.Second {
		t.Fatal("manager did not retain its driver and configuration")
	}

	SetGlobal(mgr)
	if Global() != mgr {
		t.Fatal("global manager was not set")
	}
	SetGlobal(nil)
	if Global() != nil {
		t.Fatal("global manager was not cleared")
	}

	jobID := JobID(1)
	if _, err := mgr.Retry(ctx, jobID); err != nil {
		t.Fatal(err)
	}
	if err := mgr.RetryBatch(ctx, []JobID{jobID}); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.Cancel(ctx, jobID); err != nil {
		t.Fatal(err)
	}
	if err := mgr.CancelBatch(ctx, []JobID{jobID}); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.GetJob(ctx, jobID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := mgr.QueryJobs(ctx, JobFilter{}); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.QueueStats(ctx, "default"); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.GlobalStats(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.JobStats(ctx, "email"); err != nil {
		t.Fatal(err)
	}
}

func TestPoolManagerLifecycleAndScaling(t *testing.T) {
	ctx := context.Background()
	mgr := NewManager(WithDriver(poolTestDriver{}), WithNodeID("pool-test"))
	manager := NewPoolManager(mgr)
	if len(manager.Pools()) != 0 || manager.WorkerCount() != 0 {
		t.Fatal("new pool manager should be empty")
	}

	pool, err := manager.StartPool(ctx, "default", 2)
	if err != nil {
		t.Fatal(err)
	}
	if got := manager.WorkerCount(); got != 2 {
		t.Fatalf("worker count = %d, want 2", got)
	}
	if _, err := manager.StartPool(ctx, "default", 1); err == nil {
		t.Fatal("starting a duplicate pool should fail")
	}
	if err := manager.ScalePool("default", 3); err != nil {
		t.Fatal(err)
	}
	if got := pool.WorkerCount(); got != 3 {
		t.Fatalf("scaled worker count = %d, want 3", got)
	}
	if err := manager.ScalePool("missing", 2); err == nil {
		t.Fatal("scaling a missing pool should fail")
	}
	if err := manager.ScalePool("default", 1); err != nil {
		t.Fatal(err)
	}
	if got := pool.WorkerCount(); got != 1 {
		t.Fatalf("scaled down worker count = %d, want 1", got)
	}
	if got := len(manager.Pools()); got != 1 {
		t.Fatalf("pool snapshot length = %d, want 1", got)
	}
	if err := manager.StopPool(ctx, "missing"); err != nil {
		t.Fatal(err)
	}
	if err := manager.StopPool(ctx, "default"); err != nil {
		t.Fatal(err)
	}
	if got := manager.WorkerCount(); got != 0 {
		t.Fatalf("worker count after stop = %d, want 0", got)
	}

	if _, err := manager.StartPool(ctx, "emails", 1); err != nil {
		t.Fatal(err)
	}
	if err := manager.StopAll(ctx); err != nil {
		t.Fatal(err)
	}
	if got := len(manager.Pools()); got != 0 {
		t.Fatalf("pool snapshot after StopAll = %d, want 0", got)
	}
}

func TestTaskMiddlewareAndRemainingJobOptions(t *testing.T) {
	job := &testJob{ID: "middleware"}
	called := false
	err := LoggingMiddleware()(context.Background(), job, nil, func(context.Context) error {
		called = true
		return context.DeadlineExceeded
	})
	if !called || err != context.DeadlineExceeded {
		t.Fatalf("logging middleware called=%v err=%v", called, err)
	}

	panicErr := RecoveryMiddleware()(context.Background(), job, nil, func(context.Context) error {
		panic("boom")
	})
	if panicErr == nil || panicErr.Error() != "panic recovered: boom" {
		t.Fatalf("recovered error = %v", panicErr)
	}
	if err := RecoveryMiddleware()(context.Background(), job, nil, func(context.Context) error { return nil }); err != nil {
		t.Fatalf("successful middleware result = %v", err)
	}

	row, err := buildJobRow(job, DefaultConfig(), WithBatchID("batch-7"), WithMetadata("origin", "test"))
	if err != nil {
		t.Fatal(err)
	}
	if row.BatchID != "batch-7" || row.Metadata["origin"] != "test" {
		t.Fatalf("job options not applied: %#v", row)
	}
	if got := FibonacciBackoff(); got.Strategy != BackoffFibonacci {
		t.Fatalf("FibonacciBackoff() strategy = %s, want fibonacci", got.Strategy)
	}
	if !ShouldRequeue(time.Second) || ShouldRequeue(0) {
		t.Fatal("ShouldRequeue should be true only for a positive timeout")
	}
}
