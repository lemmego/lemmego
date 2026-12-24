package sqldriver

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"lemmego.org/tasker"
)

// RequeueStale and a worker writing the same job must not deadlock on MySQL.
//
// The reaper used to be one UPDATE … WHERE state = 'running' AND …, which
// InnoDB runs by walking the state index and locking every entry it
// examines before the job's primary-key row; a worker putting a job back
// locks the row by its key first and then needs its state-index entry. Here
// the worker's transaction holds the row, the reaper is left waiting on it,
// and the worker then moves the job out of 'running' — the order a
// ReleaseLeased that met a reap in flight takes. With the old reaper InnoDB
// found the cycle at once and killed one of the two with Error 1213.
//
// MariaDB's InnoDB is checked too, when TASKER_MARIADB_DSN names a database.
func TestRequeueStaleDoesNotDeadlockWithAWorkerOnMySQL(t *testing.T) {
	for _, server := range []struct{ name, env string }{
		{"mysql", "TASKER_MYSQL_DSN"},
		{"mariadb", "TASKER_MARIADB_DSN"},
	} {
		t.Run(server.name, func(t *testing.T) {
			dsn := os.Getenv(server.env)
			if dsn == "" {
				t.Skipf("set %s to run against %s", server.env, server.name)
			}
			requeueStaleBesideAWorker(t, serverDriver(t, "mysql", dsn))
		})
	}
}

func requeueStaleBesideAWorker(t *testing.T, d *Driver) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// Two running jobs whose leases ran out an hour ago, so the reaper's
	// scan has more than the one row the worker holds.
	for _, uuid := range []string{"held", "other"} {
		if err := d.Enqueue(ctx, contractJob(uuid, tasker.StateAvailable, time.Now().Add(-time.Minute))); err != nil {
			t.Fatal(err)
		}
	}
	claimed, err := d.Claim(ctx, "default", "worker", 2)
	if err != nil || len(claimed) != 2 {
		t.Fatalf("claim: %v %v", claimed, err)
	}
	if _, err := d.db.ExecContext(ctx, "UPDATE "+d.table("jobs")+" SET attempted_at = ?", time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	held := claimed[0]

	// The worker: its job's row, locked by key.
	worker, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer worker.Rollback()
	var id tasker.JobID
	if err := worker.QueryRowContext(ctx, "SELECT id FROM "+d.table("jobs")+" WHERE id = ? FOR UPDATE", held.ID).Scan(&id); err != nil {
		t.Fatal(err)
	}

	// The reaper, until it is waiting on that row.
	reaped := make(chan error, 1)
	go func() {
		_, err := d.RequeueStale(ctx, time.Minute)
		reaped <- err
	}()
	if !waitForALockWait(ctx, d) {
		select {
		case err := <-reaped:
			t.Fatalf("the reaper finished (%v) without waiting on the worker's row, so this test cannot make its point", err)
		default:
			t.Fatal("the reaper never waited on the worker's row, so this test cannot make its point")
		}
	}

	// The worker moves its job out of 'running', and commits.
	if _, err := worker.ExecContext(ctx, "UPDATE "+d.table("jobs")+
		" SET state = 'scheduled', attempt = attempt - 1, node_id = NULL, attempted_at = NULL, started_at = NULL WHERE id = ?", held.ID); err != nil {
		t.Fatalf("the worker's write failed: %v", err)
	}
	if err := worker.Commit(); err != nil {
		t.Fatalf("the worker's commit failed: %v", err)
	}
	if err := <-reaped; err != nil {
		t.Fatalf("RequeueStale failed: %v", err)
	}

	// The worker's write stands, and the other stale job was reaped.
	if got := get(t, d, held.ID); got.State != tasker.StateScheduled {
		t.Errorf("the worker's job is %s; want scheduled, as the worker left it", got.State)
	}
	if got := get(t, d, claimed[1].ID); got.State != tasker.StateAvailable {
		t.Errorf("the other stale job is %s; want available", got.State)
	}
}

// waitForALockWait reports whether some transaction on the server came to
// wait for a row lock within a few seconds. MySQL 8 lists lock waits in
// performance_schema.data_lock_waits. MariaDB has no such table, and its
// information_schema.INNODB_LOCK_WAITS missed this wait — an autocommit
// UPDATE prepared by the driver — every time, so there the InnoDB monitor's
// own report of a waiting transaction is read instead.
func waitForALockWait(ctx context.Context, d *Driver) bool {
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var waits int
		if err := d.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM performance_schema.data_lock_waits`).Scan(&waits); err == nil && waits > 0 {
			return true
		}
		var kind, name, status string
		if err := d.db.QueryRowContext(ctx, `SHOW ENGINE INNODB STATUS`).Scan(&kind, &name, &status); err == nil &&
			strings.Contains(status, "WAITING") && strings.Contains(status, "FOR THIS LOCK TO BE GRANTED") {
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
	return false
}

func get(t *testing.T, d *Driver, id tasker.JobID) *tasker.JobRow {
	t.Helper()
	row, err := d.GetByID(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return row
}
