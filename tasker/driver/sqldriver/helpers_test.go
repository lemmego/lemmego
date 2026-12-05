package sqldriver

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"lemmego.org/tasker"
)

func TestDriverDialectAndTimeHelpers(t *testing.T) {
	if got := DefaultConfig(); got.DriverName != "postgres" || got.TablePrefix != "tasker_" || got.MaxOpenConns != 25 || got.MaxIdleConns != 10 {
		t.Fatalf("DefaultConfig() = %#v", got)
	}
	for _, tc := range []struct {
		name string
		want Dialect
	}{
		{"postgres", &postgresDialect{}}, {"pgx", &postgresDialect{}},
		{"mysql", &mysqlDialect{}}, {"mariadb", &mysqlDialect{}},
		{"sqlite", &sqliteDialect{}}, {"sqlite3", &sqliteDialect{}},
		{"modernc.org/sqlite", &sqliteDialect{}}, {"custom", &postgresDialect{}},
	} {
		if got := dialectFor(tc.name); reflect.TypeOf(got) != reflect.TypeOf(tc.want) {
			t.Errorf("dialectFor(%q) = %T, want %T", tc.name, got, tc.want)
		}
	}

	d := &Driver{config: Config{TablePrefix: "tenant_"}, dialect: &postgresDialect{}}
	if d.table("jobs") != "tenant_jobs" || d.nowSQL() != "$1" {
		t.Fatal("table prefix or PostgreSQL time placeholder was not applied")
	}
	args := d.nowArgs(3)
	if len(args) != 3 {
		t.Fatalf("nowArgs(3) returned %d values", len(args))
	}
	for _, arg := range args {
		if _, ok := arg.(time.Time); !ok {
			t.Errorf("nowArgs() value has type %T, want time.Time", arg)
		}
	}
	if _, ok := d.nowArgsList()[0].(time.Time); !ok {
		t.Fatal("nowArgsList() did not return a time value")
	}
	d.dialect = &sqliteDialect{}
	if d.nowSQL() != "?" {
		t.Fatalf("SQLite time placeholder = %q", d.nowSQL())
	}
}

func TestDriverSQLFormattingHelpers(t *testing.T) {
	if got := escapeLike("a%_\\b"); got != "a\\%\\_\\\\b" {
		t.Fatalf("escapeLike() = %q", got)
	}
	if got := placeholdersJobIDs([]tasker.JobID{1, 2, 3}, func(i int) string { return "$" + string(rune('0'+i)) }); got != "$1,$2,$3" {
		t.Fatalf("placeholdersJobIDs() = %q", got)
	}
	if got := placeholders([]uint64{10, 20}, 4, func(i int) string { return "$" + string(rune('0'+i)) }); got != "$4,$5" {
		t.Fatalf("placeholders() = %q", got)
	}
	if placeholdersJobIDs(nil, func(int) string { return "?" }) != "" || placeholders(nil, 1, func(int) string { return "?" }) != "" {
		t.Fatal("empty ID lists should not produce placeholders")
	}
	if nullableString("") != nil || nullableString("worker") != "worker" {
		t.Fatal("nullableString() did not preserve empty/non-empty values")
	}
	if !validIdentifierPrefix("Tenant_42") || validIdentifierPrefix("tenant-jobs") {
		t.Fatal("identifier prefix validation accepted or rejected the wrong value")
	}

	cases := []struct {
		dialect Dialect
		want    string
	}{
		{&postgresDialect{}, "EXTRACT(EPOCH FROM (ended - started)) * 1000"},
		{&mysqlDialect{}, "TIMESTAMPDIFF(MICROSECOND, started, ended) / 1000"},
		{&sqliteDialect{}, "(julianday(ended) - julianday(started)) * 86400000"},
	}
	for _, tc := range cases {
		d := &Driver{dialect: tc.dialect}
		if got := d.durationMillisSQL("started", "ended"); got != tc.want {
			t.Errorf("durationMillisSQL() = %q, want %q", got, tc.want)
		}
	}
	if !strings.Contains((&postgresDialect{}).ClaimQuery("jobs"), "FOR UPDATE SKIP LOCKED") {
		t.Fatal("postgres claim query lost its row lock")
	}
}
