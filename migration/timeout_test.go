package migration

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"
)

// A migration run is bounded by the migrator's timeout, not a fixed 30
// seconds: a run longer than the timeout fails naming it and leaves nothing
// applied, and zero means no limit.
func TestTheRunTimeoutIsTheMigratorsAndZeroMeansNone(t *testing.T) {
	slow := func(table string) Step {
		return Steps(Func(func(*sql.Tx) error {
			time.Sleep(300 * time.Millisecond)
			return nil
		}), SQL(`CREATE TABLE `+table+` (id INTEGER)`))
	}

	t.Run("exceeded", func(t *testing.T) {
		db, m := newSQLiteMigrator(t)
		Add("20261226000001_slow", slow("slow"), SQL(`DROP TABLE slow`))
		if _, err := Init(db, DriverSQLite); err != nil {
			t.Fatal(err)
		}
		m.SetTimeout(50 * time.Millisecond)
		err := m.Up(0)
		if err == nil {
			t.Fatal("a run longer than its 50ms timeout succeeded")
		}
		if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "50ms") || !strings.Contains(err.Error(), "MIGRATION_TIMEOUT") {
			t.Fatalf("the timeout was not reported as such: %v", err)
		}
		var tables int
		if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE name = 'slow'`).Scan(&tables); err != nil {
			t.Fatal(err)
		}
		if tables != 0 {
			t.Fatal("the timed-out batch left its table behind")
		}
	})

	t.Run("none", func(t *testing.T) {
		db, m := newSQLiteMigrator(t)
		Add("20261226000002_slow", slow("slow_ok"), Steps(slow("never"), SQL(`DROP TABLE slow_ok`)))
		if _, err := Init(db, DriverSQLite); err != nil {
			t.Fatal(err)
		}
		m.SetTimeout(0)
		if got := m.Timeout(); got != 0 {
			t.Fatalf("Timeout() = %s after SetTimeout(0)", got)
		}
		if err := m.Up(0); err != nil {
			t.Fatalf("a run with no timeout failed: %v", err)
		}
		m.SetTimeout(50 * time.Millisecond)
		if err := m.Down(0); err == nil || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Down was not bounded by the timeout: %v", err)
		}
	})

	t.Run("default", func(t *testing.T) {
		m := withEmptyMigrator(t)
		if got := m.Timeout(); got != DefaultTimeout {
			t.Fatalf("a new migrator's timeout is %s, want %s", got, DefaultTimeout)
		}
	})
}
