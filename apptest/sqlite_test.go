package apptest

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"lemmego.org/app"
	ormconnector "lemmego.org/connectors/orm"
	"lemmego.org/db"
	"lemmego.org/migration"

	// Imported HERE, in a test file, and deliberately not in sqlite.go.
	//
	// A test binary needs a registered "sqlite" driver to exercise the
	// harness, and a test file is the safe place to say so: it never reaches
	// a consumer. Putting it in sqlite.go would panic the test binary of any
	// application that chose modernc.org/sqlite instead, because both
	// packages register that same name. sqlite.go's doc comment records the
	// reasoning.
	_ "github.com/glebarez/go-sqlite"
)

// sqliteEnv is the environment an application configured for SQLite would
// have. The placeholder path must never be written to, which is half of what
// these tests check.
func sqliteEnv() map[string]string {
	return map[string]string{
		"DB_CONNECTION": "sqlite",
		"DB_DRIVER":     "sqlite",
		"DB_URL":        "",
		"DB_DATABASE":   "./storage/must-not-be-touched.sqlite",
	}
}

// onlyThisMigration replaces the global migrator's list for one test and puts
// it back afterwards.
//
// Necessary because the migrator is process-wide and postgres_test.go
// registers a migration containing BIGSERIAL, which SQLite rejects. Without
// this, m.Up(-1) here would run that Postgres DDL against a SQLite file and
// fail for a reason that has nothing to do with the code under test — and
// which test ran first would decide it.
//
// It also restores, where postgres_test.go's `t.Cleanup(func() { _ =
// oldMigrator })` discards the value and restores nothing. The fields are
// assigned directly rather than through AddMigration, which takes the
// migrator's mutex; that is safe only because these tests are not parallel.
func onlyThisMigration(t *testing.T, m *migration.Migration) {
	t.Helper()
	mig := migration.GetMigrator()
	oldVersions, oldMigrations := mig.Versions, mig.Migrations
	t.Cleanup(func() { mig.Versions, mig.Migrations = oldVersions, oldMigrations })

	mig.Versions = nil
	mig.Migrations = map[string]*migration.Migration{}
	mig.AddMigration(m)
}

func probeMigration() *migration.Migration {
	return &migration.Migration{
		Version: "20260301000000",
		Up: func(tx *sql.Tx) error {
			_, err := tx.Exec(`CREATE TABLE apptest_probe (id INTEGER PRIMARY KEY AUTOINCREMENT, note TEXT)`)
			return err
		},
		Down: func(tx *sql.Tx) error {
			_, err := tx.Exec(`DROP TABLE apptest_probe`)
			return err
		},
	}
}

// bootedDatabase is the database a booted App's own configuration names for
// connection — what its connector opened.
func bootedDatabase(a *App, connection string) string {
	return app.Get[*db.Config](a.App()).Connections[connection].Database
}

// The application must end up pointed at the scratch file, not at the path
// its configuration named. Getting this wrong means a suite writing into a
// developer's working database — the same hazard WithScratchDB guards on
// Postgres, and a worse one here, because a stray SQLite file is created
// silently rather than refused by a server.
func TestWithScratchSQLiteCreatesAndMigratesAScratchDatabase(t *testing.T) {
	onlyThisMigration(t, probeMigration())

	a := New(t, WithEnv(sqliteEnv()), WithScratchSQLite())

	path := bootedDatabase(a, "sqlite")
	if strings.Contains(path, "must-not-be-touched") {
		t.Fatalf("the configuration still names the placeholder: %q", path)
	}
	if filepath.Base(path) != "apptest.db" {
		t.Fatalf("the sqlite connection's Database = %q, want a scratch file", path)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("the scratch database does not exist: %v", err)
	}

	// And the migration ran, in that file.
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	var n int
	if err := db.QueryRow(
		`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'apptest_probe'`,
	).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Error("migrations did not run against the scratch database")
	}
}

// Two applications in one package must not share a file, or tests see each
// other's rows and start depending on order. One environment is passed to
// both, as a harness that builds it once and reuses it does.
func TestWithScratchSQLiteIsolatesEachApp(t *testing.T) {
	env := sqliteEnv()

	first := bootedDatabase(New(t, WithEnv(env), WithScratchSQLiteNoMigrate()), "sqlite")
	second := bootedDatabase(New(t, WithEnv(env), WithScratchSQLiteNoMigrate()), "sqlite")

	if first == "" || first == second {
		t.Fatalf("both apps got %q", first)
	}
}

// The file goes when the test ends, and so do its -wal and -shm siblings.
//
// That is the whole reason the scratch database lives in t.TempDir rather
// than being a file this package removes itself: an os.Remove of the database
// alone leaves the write-ahead log and shared-memory files behind, and the
// next run opening a fresh database beside a stale -wal is the kind of
// corruption that reads as "SQLite is flaky".
func TestTheScratchFileAndItsSiblingsAreGoneAfterTheTest(t *testing.T) {
	var path string

	t.Run("inner", func(t *testing.T) {
		path = bootedDatabase(New(t, WithEnv(sqliteEnv()), WithScratchSQLiteNoMigrate()), "sqlite")

		// Force SQLite to create the -wal sibling, so the assertion below is
		// about something that existed.
		db, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if _, err := db.Exec(`PRAGMA journal_mode=WAL`); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`CREATE TABLE t (id INTEGER); INSERT INTO t VALUES (1)`); err != nil {
			t.Fatal(err)
		}
	})

	if path == "" {
		t.Fatal("the inner test did not report a path")
	}
	for _, p := range []string{path, path + "-wal", path + "-shm", filepath.Dir(path)} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("%s still exists after the test (err=%v)", p, err)
		}
	}
}

// WithScratchSQLite may be handed a connection it cannot use, and each
// refusal has to name the problem. The driver case matters most: it is what
// stops somebody calling the SQLite option on a Postgres application and
// getting a database file instead of an error.
func TestWithScratchSQLiteRejectsUnusableConfigurations(t *testing.T) {
	cases := []struct {
		name string
		cfg  *db.Config
		want string
	}{
		{"default names a missing connection", &db.Config{Default: "nope", Connections: map[string]db.ConnectionConfig{}}, `DB_CONNECTION="nope" names no configured connection`},
		{"a postgres connection", &db.Config{Default: "pgsql", Connections: map[string]db.ConnectionConfig{"pgsql": {Driver: "postgres"}}}, `has driver "postgres"`},
		{"a libsql connection", &db.Config{Default: "libsql", Connections: map[string]db.ConnectionConfig{"libsql": {Driver: "libsql", URL: "http://x"}}}, `has driver "libsql"`},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			recorder := &fatalRecorder{}
			sqliteConnection(recorder, c.cfg)
			if !strings.Contains(recorder.message, c.want) {
				t.Errorf("message = %q, want it to contain %q", recorder.message, c.want)
			}
		})
	}
}

// The connector opens the scratch file, not merely the configuration naming
// it: the override acts on the *db.Config the connector itself resolved.
func TestTheConnectorOpensTheScratchSQLiteDatabase(t *testing.T) {
	onlyThisMigration(t, probeMigration())

	a := New(t, WithEnv(sqliteEnv()), WithScratchSQLite(), WithProviders(&ormconnector.Provider{}))
	conn, ok := db.Resolve(a.App())
	if !ok {
		t.Fatal("the connector registered no connection")
	}
	var n int
	if err := conn.SQLDB().QueryRow(
		`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'apptest_probe'`,
	).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Error("the connector's database is not the migrated scratch file")
	}
	if _, err := os.Stat("./storage/must-not-be-touched.sqlite"); err == nil {
		t.Error("the placeholder database was created")
	}
}
