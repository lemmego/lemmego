package apptest

import (
	"database/sql"
	"path/filepath"
	"slices"
	"strings"

	"lemmego.org/db"
	"lemmego.org/db/dbconfig"
	"lemmego.org/migration"
)

// WithScratchSQLite gives the test its own SQLite database file, migrated and
// then removed.
//
// It creates a database in a per-test temporary directory, points the
// application's configuration at it, runs every migration registered with
// migration.GetMigrator, and lets the directory go when the test ends. Tests
// therefore do not see each other's rows and can run in any order — the same
// contract WithScratchDB offers on Postgres.
//
// # Why this exists
//
// The harness was Postgres-only, which meant a project configured for SQLite
// had no way to boot a real application against a real schema in a test. That
// is also what blocked evaluating any member of the distributed-SQLite family
// — LiteFS, rqlite, libSQL — because each of them presents SQLite to the
// application and none of them could be tested.
//
// # Why it needs no teardown of its own
//
// t.TempDir removes the directory when the test ends, and that takes the
// database with it along with its -wal and -shm siblings, which a bare
// os.Remove of the database file would leave behind. So unlike the Postgres
// path there is no drop to register, no interrupt handler to install, and
// nothing to leak onto a shared server: the worst an interrupted run leaves
// is a directory under TMPDIR that the operating system reclaims.
//
// # Why no driver is blank-imported here
//
// postgres.go blank-imports lib/pq, on the reasoning that a caller should not
// have to import a driver to make a harness's internals work. That reasoning
// does not survive contact with SQLite, and the failure it would cause is
// worse than the inconvenience it would save: github.com/glebarez/go-sqlite
// and modernc.org/sqlite BOTH register the driver name "sqlite", and
// sql.Register panics when a name is registered twice. This monorepo uses
// both. So a blank import here would take down the whole test binary of any
// application that happened to choose the other one — a panic in init, before
// a single test runs, pointing at a harness the author never edited.
//
// Instead the driver is the application's to register, exactly as
// ormconnector and migration already require, and its absence is reported
// with a sentence that says what to do.
func WithScratchSQLite() Option {
	return func(o *options) {
		o.sqlite = true
		o.migrate = true
	}
}

// WithScratchSQLiteNoMigrate is WithScratchSQLite without running
// migrations, for a test that wants to exercise the migrator itself.
func WithScratchSQLiteNoMigrate() Option {
	return func(o *options) {
		o.sqlite = true
		o.migrate = false
	}
}

// setUpSQLite points the connection cfg selects at a migrated scratch file,
// returning the rewrite.
func (a *App) setUpSQLite(o *options, cfg *db.Config) func(*db.Config) {
	a.t.Helper()

	if !sqliteConnection(a.t, cfg) {
		return nil
	}

	// Refuse before touching anything, with the fix in the message. Opening
	// an unregistered driver fails later with database/sql's own "unknown
	// driver" text, which names neither this option nor the import that would
	// satisfy it.
	if !slices.Contains(sql.Drivers(), migration.DriverSQLite) {
		a.t.Fatalf("apptest: WithScratchSQLite needs a %q driver registered; "+
			"blank-import the one your application uses — "+
			`_ "github.com/glebarez/go-sqlite" or _ "modernc.org/sqlite" — `+
			"in the test package. This harness deliberately imports neither, "+
			"because both register that same name and sql.Register panics on "+
			"the second one.", migration.DriverSQLite)
		return nil
	}

	// A directory rather than a bare file, so the -wal and -shm siblings go
	// with it. The name is fixed because the directory is already unique per
	// test.
	path := filepath.Join(a.t.TempDir(), "apptest.db")

	// Only the path changes, and a URL is dropped because it would win over
	// the path. Every other setting is the application's own.
	rewrite := func(cfg *db.Config) {
		conn := cfg.Connections[cfg.Default]
		conn.Database, conn.URL = path, ""
		cfg.Connections[cfg.Default] = conn
	}
	rewrite(cfg)

	if o.migrate {
		a.runSQLiteMigrations(path)
	}
	return rewrite
}

// sqliteConnection reports whether the connection cfg selects is one
// WithScratchSQLite can replace with a file, failing t when it is not.
func sqliteConnection(t testingT, cfg *db.Config) bool {
	t.Helper()
	connName, conn, ok := selectedConnection(t, cfg, "WithScratchSQLite")
	if !ok {
		return false
	}
	if dbconfig.Canonical(conn.Driver) != migration.DriverSQLite || strings.EqualFold(conn.Driver, DriverLibSQL) {
		t.Fatalf("apptest: connection %q has driver %q; WithScratchSQLite is for %q — use WithScratchDB for postgres",
			connName, conn.Driver, migration.DriverSQLite)
		return false
	}
	return true
}

func (a *App) runSQLiteMigrations(path string) {
	a.t.Helper()

	// The same trap postgres.go documents, in the other direction:
	// migration.Create resolves its dialect from DB_DRIVER when a migration's
	// Up runs, and defaults to sqlite when it is unset. That default happens
	// to be right here, but relying on it would mean a suite that passes for
	// the wrong reason and breaks the moment anything sets DB_DRIVER — which
	// the Postgres path in this very package does, with t.Setenv.
	a.t.Setenv("DB_DRIVER", migration.DriverSQLite)

	db, err := sql.Open(migration.DriverSQLite, path)
	if err != nil {
		a.t.Fatalf("apptest: opening the scratch database: %v", err)
	}
	defer db.Close()

	m, err := migration.Init(db, migration.DriverSQLite)
	if err != nil {
		a.t.Fatalf("apptest: initialising the migrator: %v", err)
	}
	// -1 runs everything pending, which is what a fresh database needs.
	if err := m.Up(-1); err != nil {
		a.t.Fatalf("apptest: running migrations: %v", err)
	}
}
