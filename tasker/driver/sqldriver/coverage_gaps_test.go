package sqldriver

import (
	"context"
	"testing"
	"time"

	"lemmego.org/tasker"
)

func TestSQLiteBatchControlsAndJobStats(t *testing.T) {
	d := setupMigratedSQLite(t)
	ctx := context.Background()
	if err := d.Ping(ctx); err != nil {
		t.Fatalf("Ping: %v", err)
	}

	now := time.Now()
	failed := contractJob("batch-failed", tasker.StateFailed, now)
	completed := contractJob("batch-completed", tasker.StateCompleted, now)
	available := contractJob("batch-available", tasker.StateAvailable, now)
	for _, job := range []*tasker.JobRow{failed, completed, available} {
		job.Kind = "batch.stats"
		if err := d.Enqueue(ctx, job); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := d.db.ExecContext(ctx, `
		UPDATE contract_jobs
		SET state = CASE uuid WHEN 'batch-failed' THEN 'failed' WHEN 'batch-completed' THEN 'completed' END,
		    started_at = CASE uuid WHEN 'batch-completed' THEN ? END,
		    completed_at = CASE uuid WHEN 'batch-completed' THEN ? END
		WHERE uuid IN ('batch-failed', 'batch-completed')`, now.Add(-2*time.Second), now); err != nil {
		t.Fatal(err)
	}

	stats, err := d.JobStats(ctx, "batch.stats")
	if err != nil {
		t.Fatalf("JobStats: %v", err)
	}
	if stats.TotalCount != 3 || stats.FailedCount != 1 || stats.AvgRuntimeMs < 1000 || stats.Throughput != 3 {
		t.Fatalf("unexpected job stats: %#v", stats)
	}

	if err := d.insertFailedJob(ctx, failed.ID); err != nil {
		t.Fatalf("insertFailedJob: %v", err)
	}
	var failedCopies int
	if err := d.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM contract_failed_jobs WHERE uuid = ?`, failed.UUID).Scan(&failedCopies); err != nil {
		t.Fatal(err)
	}
	if failedCopies != 1 {
		t.Fatalf("expected one failed-job copy, got %d", failedCopies)
	}

	if err := d.RetryBatch(ctx, []tasker.JobID{failed.ID, completed.ID}); err != nil {
		t.Fatalf("RetryBatch: %v", err)
	}
	if err := d.CancelBatch(ctx, []tasker.JobID{available.ID}); err != nil {
		t.Fatalf("CancelBatch: %v", err)
	}
	for id, want := range map[tasker.JobID]tasker.State{
		failed.ID:    tasker.StateAvailable,
		completed.ID: tasker.StateAvailable,
		available.ID: tasker.StateCancelled,
	} {
		job, err := d.GetByID(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if job.State != want {
			t.Errorf("job %d state = %q, want %q", id, job.State, want)
		}
	}

	if err := d.RetryBatch(ctx, nil); err != nil {
		t.Fatalf("RetryBatch with no IDs: %v", err)
	}
	if err := d.CancelBatch(ctx, nil); err != nil {
		t.Fatalf("CancelBatch with no IDs: %v", err)
	}
}

func TestSQLiteClaimDialectErrorsAreReturned(t *testing.T) {
	ctx := context.Background()
	for name, dialect := range map[string]Dialect{
		"postgres": &postgresDialect{},
		"mysql":    &mysqlDialect{},
	} {
		t.Run(name, func(t *testing.T) {
			d := setupTestDB(t)
			d.dialect = dialect
			if _, err := d.Claim(ctx, "default", "node-a", 1); err == nil {
				t.Fatal("Claim with a non-SQLite dialect unexpectedly succeeded")
			}
			d.Close()
		})
	}
}
