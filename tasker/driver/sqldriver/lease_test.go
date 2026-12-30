package sqldriver

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"testing"
	"time"

	_ "github.com/go-sql-driver/mysql"
	_ "github.com/jackc/pgx/v5/stdlib"

	"lemmego.org/tasker"
	"lemmego.org/tasker/drivertest"
)

// The conformance suite on SQLite, and on Postgres, MySQL and MariaDB when
// TASKER_POSTGRES_DSN, TASKER_MYSQL_DSN and TASKER_MARIADB_DSN name a
// database to create tables in. Each test gets tables of its own, dropped afterwards.
func TestLeases(t *testing.T) {
	t.Run("sqlite", func(t *testing.T) {
		drivertest.Leases(t, 0, func(t *testing.T) tasker.LeaseDriver { return setupMigratedSQLite(t) })
	})
	for _, server := range []struct {
		name, env, driver string
		lease             time.Duration
	}{
		{"postgres", "TASKER_POSTGRES_DSN", "postgres", 0},
		// MySQL's TIMESTAMP keeps whole seconds, rounding, so a lease has to
		// be seconds long there.
		{"mysql", "TASKER_MYSQL_DSN", "mysql", 3 * time.Second},
		{"mariadb", "TASKER_MARIADB_DSN", "mysql", 3 * time.Second},
	} {
		dsn := os.Getenv(server.env)
		if dsn == "" {
			t.Logf("set %s to run the lease suite against %s too", server.env, server.name)
			continue
		}
		t.Run(server.name, func(t *testing.T) {
			drivertest.Leases(t, server.lease, func(t *testing.T) tasker.LeaseDriver { return serverDriver(t, server.driver, dsn) })
		})
	}
}

// serverDriver is a migrated driver on dsn whose tables are its own.
func serverDriver(t *testing.T, driverName, dsn string) *Driver {
	t.Helper()
	// The process id as well as the time: two test processes on one server
	// can read the same nanosecond, and then they share tables.
	prefix := fmt.Sprintf("lease%d_%d_", os.Getpid(), time.Now().UnixNano())
	d, err := NewDriver(Config{DSN: dsn, DriverName: driverName, TablePrefix: prefix, MaxOpenConns: 10, MaxIdleConns: 10})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, table := range []string{"jobs", "leader", "nodes", "failed_jobs", "locks"} {
			_, _ = d.db.Exec("DROP TABLE IF EXISTS " + d.table(table))
		}
		_ = d.Close()
	})
	if err := d.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	return d
}

// A renewal moves attempted_at, because that is what a reaper reads — this
// version's, and the one before it, which knew attempted_at only as the claim
// time. So during a rolling deploy a reaper still on the old version leaves a
// job alone for as long as its new worker renews it.
func TestARenewalMovesTheTimeEveryReaperReads(t *testing.T) {
	d := setupMigratedSQLite(t)
	ctx := context.Background()
	job := contractJob("renewed-time", tasker.StateAvailable, time.Now().Add(-time.Minute))
	if err := d.Enqueue(ctx, job); err != nil {
		t.Fatal(err)
	}
	claimed, err := d.Claim(ctx, "default", "node", 1)
	if err != nil || len(claimed) != 1 {
		t.Fatalf("claim: %v %v", claimed, err)
	}
	old := time.Now().Add(-time.Hour)
	if _, err := d.db.Exec(`UPDATE contract_jobs SET attempted_at = ? WHERE id = ?`, old, job.ID); err != nil {
		t.Fatal(err)
	}
	if err := d.RenewLease(ctx, tasker.LeaseOf(claimed[0])); err != nil {
		t.Fatal(err)
	}
	var attemptedAt sql.NullTime
	if err := d.db.QueryRow(`SELECT attempted_at FROM contract_jobs WHERE id = ?`, job.ID).Scan(&attemptedAt); err != nil {
		t.Fatal(err)
	}
	if !attemptedAt.Valid || time.Since(attemptedAt.Time) > time.Minute {
		t.Fatalf("attempted_at = %v after a renewal, want about now", attemptedAt)
	}
	// What the previous version's RequeueStale ran, verbatim, with its times
	// in UTC: that version bound time.Now() as it came, so on SQLite it agreed
	// with the stored times only in a UTC process, and this checks the
	// renewal, not that version's zone handling.
	result, err := d.db.Exec(`UPDATE contract_jobs SET state = 'available', node_id = NULL, scheduled_at = ?,
		attempted_at = NULL, started_at = NULL
		WHERE state = 'running' AND COALESCE(attempted_at, started_at) < ?`, time.Now().UTC(), time.Now().UTC().Add(-time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if n, _ := result.RowsAffected(); n != 0 {
		t.Fatalf("the previous version's reaper put back a job renewed just now")
	}
}
