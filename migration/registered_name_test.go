package migration

import "testing"

// `migrate` opens the configured driver; an alias database/sql does not know
// is opened through its dialect's registered driver. DB_DRIVER=mariadb used
// to reach sql.Open as "mariadb", which no driver registers, and the
// command exited with "unknown driver".
func TestRegisteredNameOpensAnAliasThroughItsDriver(t *testing.T) {
	for driver, want := range map[string]string{
		"mariadb": "mysql",
		// Every spelling of Postgres is pgx's, even where another driver
		// has registered "postgres".
		"pgsql":      "pgx",
		"postgres":   "pgx",
		"postgresql": "pgx",
		// Registered by this package's tests (go-sqlite), so kept.
		"sqlite": "sqlite",
		// libSQL's client registers its own name, which is not SQLite's.
		"libsql":  "libsql",
		"unknown": "unknown",
	} {
		if got := registeredName(driver); got != want {
			t.Errorf("registeredName(%q) = %q, want %q", driver, got, want)
		}
	}
}
