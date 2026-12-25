package sqldriver

import (
	"os"
	"testing"

	"lemmego.org/tasker"
	"lemmego.org/tasker/drivertest"
)

// The scheduler's OnOneRunner and WithoutOverlapping take their locks in
// the locks table: two schedulers sharing it, on SQLite and on each server
// whose DSN is set.
func TestSchedulerLocks(t *testing.T) {
	t.Run("sqlite", func(t *testing.T) {
		drivertest.SchedulerLocks(t, func(t *testing.T) tasker.Driver { return setupMigratedSQLite(t) })
	})
	for _, server := range []struct{ name, env, driver string }{
		{"postgres", "TASKER_POSTGRES_DSN", "postgres"},
		{"mysql", "TASKER_MYSQL_DSN", "mysql"},
		{"mariadb", "TASKER_MARIADB_DSN", "mysql"},
	} {
		dsn := os.Getenv(server.env)
		if dsn == "" {
			t.Logf("set %s to run the scheduler's locks against %s too", server.env, server.name)
			continue
		}
		t.Run(server.name, func(t *testing.T) {
			drivertest.SchedulerLocks(t, func(t *testing.T) tasker.Driver { return serverDriver(t, server.driver, dsn) })
		})
	}
}
