package dbdriver

import (
	"database/sql"
	"database/sql/driver"
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestNameOpensEverySpellingOfPostgresThroughPgx(t *testing.T) {
	for _, configured := range []string{"postgres", "postgresql", "pgsql", "pgx", " Postgres ", "PGSQL"} {
		if got := Name(configured); got != Postgres {
			t.Errorf("Name(%q) = %q, want %q", configured, got, Postgres)
		}
	}
	// Everything else is the name its own driver registers, or a custom
	// registration such as an instrumented wrapper, and is opened as given.
	for _, configured := range []string{"mysql", "mariadb", "sqlite", "sqlite3", "libsql", "postgres-observed", ""} {
		if got := Name(configured); got != configured {
			t.Errorf("Name(%q) = %q, want it unchanged", configured, got)
		}
	}
}

// This test binary does not import pgx, which is the state of a project that
// still imports lib/pq: Open says which import to add instead of
// database/sql's "unknown driver".
func TestOpenNamesTheImportWhenPgxIsNotRegistered(t *testing.T) {
	if slices.Contains(sql.Drivers(), Postgres) {
		t.Fatal("pgx is registered in this test binary; the test needs it not to be")
	}
	_, err := Open("postgres", "host=localhost")
	if err == nil {
		t.Fatal("Open succeeded without pgx registered")
	}
	if !strings.Contains(err.Error(), PostgresImport) || !strings.Contains(err.Error(), "github.com/lib/pq") {
		t.Errorf("the error does not name the import to add: %v", err)
	}
	if Registered("mysql") != nil || Registered("postgres-observed") != nil {
		t.Error("Registered judged a name other than pgx's")
	}
}

type stubDriver struct{}

func (stubDriver) Open(string) (driver.Conn, error) { return nil, errors.New("stub") }

func TestOpenUsesAnyOtherNameAsGiven(t *testing.T) {
	sql.Register("dbdriver-test-stub", stubDriver{})
	db, err := Open("dbdriver-test-stub", "anything")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Ping(); err == nil || err.Error() != "stub" {
		t.Errorf("the pool was not opened through the named driver: %v", err)
	}
}
