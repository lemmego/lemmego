package migration

import (
	"strings"
	"testing"
)

// SQLite's Go drivers return a DATE, DATETIME or TIMESTAMP column as a
// time.Time only when the declared type is exactly that name; DATETIME(6)
// came back as text. Precision means nothing to SQLite, so it is dropped
// there and kept on MySQL and Postgres, where it is the fractional seconds.
func TestSQLiteTimeColumnsDeclareNoPrecision(t *testing.T) {
	build := func(dialect string) string {
		return CreateFor(dialect, "stamps", func(t *Table) {
			t.DateTime("created_at", 6)
			t.DateTimeTz("seen_at", 3)
		}).Build()
	}
	sqlite := build(DriverSQLite)
	for _, want := range []string{"created_at DATETIME", "seen_at DATETIME"} {
		if !strings.Contains(sqlite, want) || strings.Contains(sqlite, "DATETIME(") {
			t.Fatalf("SQLite DDL %q does not declare %s without a precision", sqlite, want)
		}
	}
	if mysql := build(DriverMySQL); !strings.Contains(mysql, "DATETIME(6)") {
		t.Fatalf("MySQL DDL %q lost DATETIME(6)", mysql)
	}
	if pg := build(DriverPostgres); !strings.Contains(pg, "TIMESTAMP(6)") {
		t.Fatalf("Postgres DDL %q lost TIMESTAMP(6)", pg)
	}
}
