package sqlstore_test

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	_ "github.com/glebarez/go-sqlite"
	_ "github.com/go-sql-driver/mysql"
	_ "github.com/jackc/pgx/v5/stdlib"

	"lemmego.org/clock"
	"lemmego.org/db"
	"lemmego.org/session/sqlstore"
)

// database is one server the store is tested against, with the sessions
// table the scaffold's migration creates for it and the SQL the per-database
// scs store wrote and read rows with before this store replaced it.
type database struct {
	name    string
	dialect db.Dialect
	pool    *sql.DB
	table   string

	create    string // the migration's CREATE TABLE, %s for the table
	oldCommit string // scs's INSERT, %s for the table
	oldFind   string // scs's SELECT, judged by the server's clock
	oldExpiry func(time.Time) any
}

func databases(t *testing.T) []database {
	t.Helper()
	var all []database

	sqlitePath := filepath.Join(t.TempDir(), "sessions.db")
	all = append(all, database{
		name: "sqlite", dialect: db.SQLite, pool: open(t, "sqlite", sqlitePath),
		create:    `CREATE TABLE %s (token TEXT NOT NULL PRIMARY KEY, data BLOB NOT NULL, expiry REAL NOT NULL)`,
		oldCommit: `REPLACE INTO %s (token, data, expiry) VALUES ($1, $2, julianday($3))`,
		oldFind:   `SELECT data FROM %s WHERE token = $1 AND julianday('now') < expiry`,
		oldExpiry: func(t time.Time) any { return t.UTC().Format("2006-01-02T15:04:05.999") },
	})
	mysqlTable := `CREATE TABLE %s (token CHAR(43) COLLATE utf8mb4_bin NOT NULL PRIMARY KEY, data BLOB NOT NULL, expiry TIMESTAMP(6) NOT NULL)`
	mysqlCommit := `INSERT INTO %s (token, data, expiry) VALUES (?, ?, ?) ON DUPLICATE KEY UPDATE data = VALUES(data), expiry = VALUES(expiry)`
	mysqlFind := `SELECT data FROM %s WHERE token = ? AND UTC_TIMESTAMP(6) < expiry`
	utc := func(t time.Time) any { return t.UTC() }
	for _, server := range []struct{ name, env string }{{"mysql", "ORM_MYSQL_DSN"}, {"mariadb", "ORM_MARIADB_DSN"}} {
		if dsn := os.Getenv(server.env); dsn != "" {
			all = append(all, database{
				name: server.name, dialect: db.MySQL, pool: open(t, "mysql", dsn),
				create: mysqlTable, oldCommit: mysqlCommit, oldFind: mysqlFind, oldExpiry: utc,
			})
		}
	}
	if dsn := os.Getenv("ORM_POSTGRES_DSN"); dsn != "" {
		all = append(all, database{
			name: "postgres", dialect: db.Postgres, pool: open(t, "pgx", dsn),
			create:    `CREATE TABLE %s (token TEXT NOT NULL PRIMARY KEY, data BYTEA NOT NULL, expiry TIMESTAMPTZ NOT NULL)`,
			oldCommit: `INSERT INTO %s (token, data, expiry) VALUES ($1, $2, $3) ON CONFLICT (token) DO UPDATE SET data = EXCLUDED.data, expiry = EXCLUDED.expiry`,
			oldFind:   `SELECT data FROM %s WHERE token = $1 AND current_timestamp < expiry`,
			oldExpiry: func(t time.Time) any { return t },
		})
	}
	return all
}

func open(t *testing.T, driver, dsn string) *sql.DB {
	t.Helper()
	pool, err := sql.Open(driver, dsn)
	if err != nil {
		t.Fatalf("sql.Open(%s): %v", driver, err)
	}
	t.Cleanup(func() { _ = pool.Close() })
	if err := pool.Ping(); err != nil {
		t.Fatalf("connecting to %s: %v", driver, err)
	}
	return pool
}

// withTable creates a sessions table of the migration's shape for one test
// and drops it after.
var tables atomic.Int64

func withTable(t *testing.T, d database) database {
	t.Helper()
	d.table = fmt.Sprintf("sessions_test_%d_%d", os.Getpid(), tables.Add(1))
	if _, err := d.pool.Exec(fmt.Sprintf(d.create, d.table)); err != nil {
		t.Fatalf("creating %s: %v", d.table, err)
	}
	t.Cleanup(func() { _, _ = d.pool.Exec("DROP TABLE " + d.table) })
	return d
}

func newStore(t *testing.T, d database, c *clock.Clock) *sqlstore.Store {
	t.Helper()
	store, err := sqlstore.NewPool(d.pool, d.dialect, sqlstore.Table(d.table), sqlstore.CleanupInterval(0))
	if err != nil {
		t.Fatalf("NewPool: %v", err)
	}
	if c != nil {
		store.SetClock(c)
	}
	return store
}

func eachDatabase(t *testing.T, test func(t *testing.T, d database)) {
	for _, d := range databases(t) {
		t.Run(d.name, func(t *testing.T) { test(t, withTable(t, d)) })
	}
}

const token = "c2Vzc2lvbi10b2tlbi10aGF0LWlzLWZvcnR5LXRocmVlLWNoYXJz"

func TestTheStoreCommitsFindsListsAndDeletes(t *testing.T) {
	eachDatabase(t, func(t *testing.T, d database) {
		ctx := context.Background()
		store := newStore(t, d, nil)
		tok := token[:43]
		if err := store.CommitCtx(ctx, tok, []byte("first"), time.Now().Add(time.Hour)); err != nil {
			t.Fatalf("Commit: %v", err)
		}
		if err := store.CommitCtx(ctx, tok, []byte("second"), time.Now().Add(time.Hour)); err != nil {
			t.Fatalf("Commit over an existing token: %v", err)
		}
		data, found, err := store.FindCtx(ctx, tok)
		if err != nil || !found || string(data) != "second" {
			t.Fatalf("Find = %q, %v, %v; want the second commit", data, found, err)
		}
		all, err := store.AllCtx(ctx)
		if err != nil || len(all) != 1 || string(all[tok]) != "second" {
			t.Fatalf("All = %v, %v; want the one session", all, err)
		}
		if err := store.DeleteCtx(ctx, tok); err != nil {
			t.Fatalf("Delete: %v", err)
		}
		if _, found, err := store.FindCtx(ctx, tok); err != nil || found {
			t.Fatalf("Find after Delete = %v, %v; want nothing", found, err)
		}
	})
}

// A row the per-database scs store wrote is read by this store, and one this
// store writes is read by the old SQL — so an upgrade keeps everybody signed
// in, and so would a rollback. An expired old row stays expired.
func TestTheStoreReadsRowsTheOldStoresWrote(t *testing.T) {
	eachDatabase(t, func(t *testing.T, d database) {
		ctx := context.Background()
		store := newStore(t, d, nil)
		live, expired, fresh := token[:43], "expired"+token[:36], "written-by-the-new-store"+token[:19]
		data := []byte{0x00, 0x01, 0xfe, 0xff, 'g', 'o', 'b'}

		for tok, expiry := range map[string]time.Time{live: time.Now().Add(2 * time.Hour), expired: time.Now().Add(-time.Minute)} {
			if _, err := d.pool.Exec(fmt.Sprintf(d.oldCommit, d.table), tok, data, d.oldExpiry(expiry)); err != nil {
				t.Fatalf("writing a row as the old store did: %v", err)
			}
		}
		got, found, err := store.FindCtx(ctx, live)
		if err != nil || !found || !bytes.Equal(got, data) {
			t.Fatalf("Find(old live row) = %v, %v, %v; want its data", got, found, err)
		}
		if _, found, err := store.FindCtx(ctx, expired); err != nil || found {
			t.Fatalf("Find(old expired row) = %v, %v; want nothing", found, err)
		}

		if err := store.CommitCtx(ctx, fresh, data, time.Now().Add(2*time.Hour)); err != nil {
			t.Fatalf("Commit: %v", err)
		}
		var old []byte
		if err := d.pool.QueryRow(fmt.Sprintf(d.oldFind, d.table), fresh).Scan(&old); err != nil || !bytes.Equal(old, data) {
			t.Fatalf("the old store's SELECT read %v, %v; want the new row's data", old, err)
		}
		stale := "stale-from-the-new-store" + token[:19]
		if err := store.CommitCtx(ctx, stale, data, time.Now().Add(-time.Minute)); err != nil {
			t.Fatalf("Commit: %v", err)
		}
		if err := d.pool.QueryRow(fmt.Sprintf(d.oldFind, d.table), stale).Scan(&old); err == nil {
			t.Fatal("the old store's SELECT found a row this store wrote as expired")
		}
	})
}

// Expiry is the application's clock's: a session committed with two hours to
// live is found an hour later and gone three hours later, by the clock a test
// moved, and the sweep removes it then.
func TestTheStoreJudgesExpiryByTheApplicationClock(t *testing.T) {
	eachDatabase(t, func(t *testing.T, d database) {
		ctx := context.Background()
		c := clock.New()
		store := newStore(t, d, c)
		tok := token[:43]

		c.Travel(24 * time.Hour) // a clock moved before the commit as well
		if err := store.CommitCtx(ctx, tok, []byte("data"), time.Now().Add(2*time.Hour)); err != nil {
			t.Fatalf("Commit: %v", err)
		}
		c.Travel(time.Hour)
		if _, found, err := store.FindCtx(ctx, tok); err != nil || !found {
			t.Fatalf("Find an hour into a two-hour session = %v, %v; want it", found, err)
		}
		if err := store.DeleteExpired(ctx); err != nil {
			t.Fatalf("DeleteExpired: %v", err)
		}
		if all, _ := store.AllCtx(ctx); len(all) != 1 {
			t.Fatalf("the sweep removed a live session: %v", all)
		}

		c.Travel(2 * time.Hour)
		if _, found, err := store.FindCtx(ctx, tok); err != nil || found {
			t.Fatalf("Find three hours into a two-hour session = %v, %v; want nothing", found, err)
		}
		if err := store.DeleteExpired(ctx); err != nil {
			t.Fatalf("DeleteExpired: %v", err)
		}
		c.Reset()
		var n int
		if err := d.pool.QueryRow("SELECT COUNT(*) FROM " + d.table).Scan(&n); err != nil || n != 0 {
			t.Fatalf("%d rows after the sweep (%v); want the expired one deleted", n, err)
		}
	})
}

func TestNewRefusesWhatItCannotServe(t *testing.T) {
	pool := open(t, "sqlite", filepath.Join(t.TempDir(), "x.db"))
	if _, err := sqlstore.NewPool(pool, db.SQLServer); err == nil {
		t.Fatal("NewPool accepted a dialect it writes no SQL for")
	}
	if _, err := sqlstore.NewPool(pool, db.SQLite, sqlstore.Table("sessions; DROP TABLE users")); err == nil {
		t.Fatal("NewPool accepted a table name that is not one")
	}
	if _, err := sqlstore.NewPool(nil, db.SQLite); err == nil {
		t.Fatal("NewPool accepted no pool")
	}
}

func TestStopCleanupStopsTheSweep(t *testing.T) {
	pool := open(t, "sqlite", filepath.Join(t.TempDir(), "x.db"))
	store, err := sqlstore.NewPool(pool, db.SQLite, sqlstore.CleanupInterval(time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	store.StopCleanup()
	store.StopCleanup()
}
