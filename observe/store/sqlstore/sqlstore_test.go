package sqlstore_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	_ "github.com/glebarez/go-sqlite"
	"lemmego.org/observe"
	"lemmego.org/observe/store/sqlstore"
	"lemmego.org/observe/storetest"
)

// newSQLiteStore builds a store over a fresh file-backed SQLite database.
//
// A file rather than :memory:, because each pooled connection to an in-memory
// SQLite gets its own empty database — a suite would then pass having written
// to one connection and read from another.
func newSQLiteStore(t *testing.T) observe.Store {
	t.Helper()

	pool, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "observe.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pool.Close() })

	if _, err := pool.Exec(`PRAGMA busy_timeout = 5000`); err != nil {
		t.Fatal(err)
	}

	store, err := sqlstore.New(pool, sqlstore.SQLite)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Migrate(context.Background()); err != nil {
		t.Fatalf("migrating: %v", err)
	}
	return store
}

func TestTheSQLStoreSatisfiesTheContract(t *testing.T) {
	storetest.Run(t, newSQLiteStore)
}

// TestAnUnsupportedDialectIsRefusedAtConstruction rather than at the first
// write — which would happen from inside somebody's request, long after the
// mistake was made.
func TestAnUnsupportedDialectIsRefusedAtConstruction(t *testing.T) {
	pool, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "x.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pool.Close() })

	if _, err := sqlstore.New(pool, "oracle"); err == nil {
		t.Error("an unsupported dialect was accepted; the SQL it generates " +
			"would be refused at the first entry rather than at boot")
	}
	if _, err := sqlstore.New(nil, sqlstore.SQLite); err == nil {
		t.Error("a nil pool was accepted")
	}
}

// TestRecordingThroughAWatchedDatabaseTerminates is the recursion guard,
// exercised the way it actually fails.
//
// This store writes entries through a pool the driver wrapper is watching, so
// without the guard storing an entry produces an entry, which produces a
// write, which produces an entry. Nothing downstream stops it: log.Fanout
// keeps delivering after a failure, so a looping recorder is not contained the
// way a panicking one is.
//
// Asserting that the entry was recorded would NOT catch it — a loop records
// the entry too, and then keeps going. So this asserts the total converges.
//
// The guard is applied twice, by Recorder.flush and again by Store.Record,
// and either alone is sufficient. So removing just one leaves this test
// green: it fails only when both go, at which point one entry becomes
// twenty-one and climbing. That is worth knowing before deleting either as
// redundant — the second is there because a store reached directly, without
// a recorder in front of it, has no other protection.
func TestRecordingThroughAWatchedDatabaseTerminates(t *testing.T) {
	path := filepath.Join(t.TempDir(), "watched.sqlite")

	// Take the real driver from a throwaway pool and register a wrapped copy,
	// which is exactly how an application installs this.
	plain, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	wrappedName := "sqlite-observed-" + t.Name()
	sql.Register(wrappedName, observe.Wrap(plain.Driver()))
	if err := plain.Close(); err != nil {
		t.Fatal(err)
	}

	pool, err := sql.Open(wrappedName, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pool.Close() })
	if _, err := pool.Exec(`PRAGMA busy_timeout = 5000`); err != nil {
		t.Fatal(err)
	}

	store, err := sqlstore.New(pool, sqlstore.SQLite)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Migrate(context.Background()); err != nil {
		t.Fatalf("migrating: %v", err)
	}

	recorder := observe.New(store, observe.WithFlushInterval(10*time.Millisecond))
	observe.SetDefault(recorder)
	t.Cleanup(func() { observe.SetDefault(nil) })

	// One entry in. If the guard is missing, storing it is a watched INSERT,
	// which records another, and the count climbs without bound.
	recorder.Record(context.Background(), observe.Entry{
		Kind:    observe.KindQuery,
		Summary: "SELECT 1",
		Watcher: "test",
	})

	// Give a loop time to run away before measuring.
	time.Sleep(250 * time.Millisecond)
	if err := recorder.Close(context.Background()); err != nil {
		t.Fatalf("Close: %v", err)
	}

	entries, err := store.Entries(context.Background(), observe.Query{
		Cursor: observe.Cursor{Limit: observe.MaxPageSize},
	})
	if err != nil {
		t.Fatalf("Entries: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("got %d entries from recording one; the store's own writes "+
			"are being recorded, so recording does not terminate", len(entries))
	}
	if got := recorder.Stats().Recorded; got != 1 {
		t.Errorf("the recorder accepted %d entries, want 1", got)
	}
}

// TestTimestampsSurviveAZoneChange.
//
// A naive column carries no offset, so writing local time and reading it back
// shifts every timestamp by the machine's zone — which would put a request's
// queries before the request that issued them.
func TestTimestampsSurviveAZoneChange(t *testing.T) {
	store := newSQLiteStore(t)
	ctx := context.Background()

	// A zone well away from UTC, so a dropped offset is unmistakable.
	kolkata, err := time.LoadLocation("Asia/Kolkata")
	if err != nil {
		t.Skipf("no zone database on this machine: %v", err)
	}
	at := time.Date(2026, 10, 28, 14, 30, 0, 0, kolkata)

	if err := store.Record(ctx, []observe.Entry{
		{ID: "zoned", Kind: observe.KindQuery, At: at, Summary: "SELECT 1"},
	}); err != nil {
		t.Fatalf("Record: %v", err)
	}

	got, err := store.Entry(ctx, "zoned")
	if err != nil {
		t.Fatalf("Entry: %v", err)
	}
	if !got.At.Equal(at) {
		t.Errorf("At came back as %s, want the same instant as %s (a difference "+
			"of %s)", got.At, at, got.At.Sub(at))
	}
}

// TestSchemaStatementsCoverEveryDialect, because a dialect accepted by New
// and unsupported by the schema fails at migration time in production only.
func TestSchemaStatementsCoverEveryDialect(t *testing.T) {
	for _, dialect := range []sqlstore.Dialect{sqlstore.Postgres, sqlstore.MySQL, sqlstore.SQLite} {
		statements := sqlstore.SchemaStatements(dialect, "")
		if len(statements) < 4 {
			t.Errorf("%s produced %d statements, want the table and its three indexes",
				dialect, len(statements))
		}
		// Index names are database-global on SQLite and schema-global on
		// Postgres, so an index name without the table in it collides with
		// the next table that wants the same column.
		for _, statement := range statements[1:] {
			if !containsAll(statement, "idx_", sqlstore.DefaultTable) {
				t.Errorf("%s: an index name does not carry the table name, so "+
					"it will collide: %s", dialect, statement)
			}
		}
	}
}

func containsAll(haystack string, needles ...string) bool {
	for _, needle := range needles {
		if !contains(haystack, needle) {
			return false
		}
	}
	return true
}

func contains(haystack, needle string) bool {
	for i := 0; i+len(needle) <= len(haystack); i++ {
		if haystack[i:i+len(needle)] == needle {
			return true
		}
	}
	return false
}

// TestSQLiteCannotReadATimestampDeclaredWithAPrecision pins the driver
// behaviour that decides how this schema spells its timestamp column.
//
// SQLite has no column types, only declared ones, and a driver maps a
// declared type to a Go type by name. glebarez/go-sqlite knows DATETIME and
// does not know DATETIME(6), so the second comes back a string — and every
// read in this package orders by recorded_at and scans it into a time.Time.
// A precision there is therefore not a cosmetic difference: it makes the
// table writable and unreadable, which is the worst shape a store can take,
// because nothing complains until somebody looks.
//
// Asserted rather than commented, because DATETIME(6) is the obvious thing to
// write — MySQL wants it, and the published migration had it for exactly that
// reason.
func TestSQLiteCannotReadATimestampDeclaredWithAPrecision(t *testing.T) {
	pool, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "declared.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pool.Close() })

	for _, declared := range []struct {
		typ      string
		readable bool
	}{
		{"DATETIME", true},
		{"TIMESTAMP", true},
		{"DATETIME(6)", false},
		{"DATETIME(3)", false},
	} {
		table := "t" + strings.Map(func(r rune) rune {
			if r == '(' || r == ')' {
				return '_'
			}
			return r
		}, declared.typ)

		if _, err := pool.Exec("CREATE TABLE " + table + " (at " + declared.typ + " NOT NULL)"); err != nil {
			t.Fatalf("%s: %v", declared.typ, err)
		}
		if _, err := pool.Exec("INSERT INTO "+table+" (at) VALUES (?)", time.Now().UTC()); err != nil {
			t.Fatalf("%s: %v", declared.typ, err)
		}

		var at time.Time
		err := pool.QueryRow("SELECT at FROM " + table).Scan(&at)
		switch {
		case declared.readable && err != nil:
			t.Errorf("%s cannot be scanned into a time.Time: %v", declared.typ, err)
		case !declared.readable && err == nil:
			t.Errorf("%s now scans into a time.Time; the schema could use it, "+
				"and SchemaStatements may be simplified", declared.typ)
		}
	}

	// And the schema this package generates stays on the readable side.
	for _, statement := range sqlstore.SchemaStatements(sqlstore.SQLite, "observe_entries")[:1] {
		if strings.Contains(statement, "DATETIME(") {
			t.Errorf("the SQLite schema declares a precision: %s", statement)
		}
	}
}

// TestAnEntryTooLargeForItsColumnsIsCutToFit: a column holds 64KB on MySQL,
// and one entry larger than that failed the write of its whole batch. It is
// stored cut to fit, and the entries beside it are stored with it.
func TestAnEntryTooLargeForItsColumnsIsCutToFit(t *testing.T) {
	store := newSQLiteStore(t)
	ctx := context.Background()
	huge := strings.Repeat("é", 100<<10)
	payload, _ := json.Marshal(map[string]string{"sql": huge})
	err := store.Record(ctx, []observe.Entry{
		{Kind: observe.KindQuery, RequestID: "cut", Summary: huge, Data: payload, Err: huge},
		{Kind: observe.KindQuery, RequestID: "cut", Summary: "SELECT 1", Data: json.RawMessage(`{"sql":"SELECT 1"}`)},
	})
	if err != nil {
		t.Fatalf("Record: %v", err)
	}
	entries, err := store.Entries(ctx, observe.Query{RequestID: "cut"})
	if err != nil || len(entries) != 2 {
		t.Fatalf("got %d entries (%v), want both", len(entries), err)
	}
	for _, entry := range entries {
		for column, value := range map[string]string{"summary": entry.Summary, "data": string(entry.Data), "error": entry.Err} {
			if len(value) > 64<<10 {
				t.Errorf("%s stored %d bytes; a MySQL TEXT column holds 64KB", column, len(value))
			}
			if !utf8.ValidString(value) {
				t.Errorf("%s was cut mid-character", column)
			}
		}
		if !json.Valid(entry.Data) {
			t.Errorf("data %.60q is not JSON", entry.Data)
		}
	}
}
