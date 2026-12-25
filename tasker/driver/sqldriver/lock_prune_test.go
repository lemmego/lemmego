package sqldriver

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"lemmego.org/tasker"
)

// A lock whose holder died is deleted once it has expired, not only when its
// exact key is taken again. OnOneRunner takes a key per firing, so a winner
// that dies leaves a key nobody asks for again: before the prune every such
// firing left a row in the locks table for good.
func TestExpiredLocksDoNotPileUp(t *testing.T) {
	run := func(t *testing.T, d *Driver) {
		d.lockPruneEvery = time.Nanosecond
		ctx := context.Background()
		const firings = 300
		for i := range firings {
			key := fmt.Sprintf("schedule:runner:rollup:%d", i)
			held, err := d.AcquireLock(ctx, key, tasker.NodeID(fmt.Sprintf("dying-%d", i)), time.Millisecond)
			if err != nil || !held {
				t.Fatalf("firing %d: held=%v err=%v", i, held, err)
			}
		}
		// MySQL's TIMESTAMP keeps whole seconds and rounds, so the
		// millisecond locks are past their expiry only after two.
		time.Sleep(2100 * time.Millisecond)
		if held, err := d.AcquireLock(ctx, "schedule:runner:rollup:live", "alive", time.Hour); err != nil || !held {
			t.Fatalf("live lock: held=%v err=%v", held, err)
		}
		var rows int
		if err := d.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+d.table("locks")).Scan(&rows); err != nil {
			t.Fatal(err)
		}
		if rows != 1 {
			t.Fatalf("%d rows in the locks table after %d firings whose winners died; want 1, the live lock", rows, firings)
		}
		// A lock that has not expired is never pruned.
		if held, err := d.AcquireLock(ctx, "schedule:runner:rollup:live", "intruder", time.Hour); err != nil || held {
			t.Fatalf("the live lock was taken by another owner: held=%v err=%v", held, err)
		}
	}
	t.Run("sqlite", func(t *testing.T) { run(t, setupMigratedSQLite(t)) })
	for _, server := range []struct{ name, env, driver string }{
		{"postgres", "TASKER_POSTGRES_DSN", "postgres"},
		{"mysql", "TASKER_MYSQL_DSN", "mysql"},
		{"mariadb", "TASKER_MARIADB_DSN", "mysql"},
	} {
		dsn := os.Getenv(server.env)
		if dsn == "" {
			t.Logf("set %s to run against %s too", server.env, server.name)
			continue
		}
		t.Run(server.name, func(t *testing.T) { run(t, serverDriver(t, server.driver, dsn)) })
	}
}
