package apptest

import (
	"database/sql"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"lemmego.org/config"
	"lemmego.org/db"
	"lemmego.org/migration"
)

// postgresEnv is the environment an application under test would have.
//
// It reads libpq's own variables rather than one of apptest's, because this
// package no longer has one — the application's configuration is the single
// source of where the database is, and these tests stand in for an
// application. PGHOST and friends are what psql, pg_dump and every other
// client already read, so a developer with a server running usually needs to
// set nothing.
func postgresEnv() map[string]string {
	return map[string]string{
		"DB_CONNECTION": "postgres",
		"DB_DRIVER":     "postgres",
		"DB_URL":        "",
		"DB_PARAMS":     "",
		"DB_HOST":       envOr("PGHOST", "localhost"),
		"DB_PORT":       envOr("PGPORT", "5432"),
		"DB_DATABASE":   envOr("PGDATABASE", "postgres"),
		"DB_USERNAME":   envOr("PGUSER", os.Getenv("USER")),
		"DB_PASSWORD":   os.Getenv("PGPASSWORD"),
		"DB_SSLMODE":    envOr("PGSSLMODE", "disable"),
	}
}

// postgresDBConfig is the *db.Config an application resolves from
// postgresEnv.
func postgresDBConfig() *db.Config {
	cfg := db.ConfigFromEnv(config.MapEnv(postgresEnv()))
	return &cfg
}

func envOr(name, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return fallback
}

// skipWithoutPostgres skips this package's own tests when no server is
// reachable.
//
// A skip here is a different decision from the one WithScratchDB used to
// make. That skip ran in other people's suites, where a test needing a
// database and silently not running reads as a pass. This one runs in
// apptest's own, where the CI that matters has a postgres service and a
// contributor without one is not owed a failure.
func skipWithoutPostgres(t *testing.T) {
	t.Helper()
	db, err := sql.Open("pgx", testAdminDSN(t))
	if err != nil {
		t.Skipf("apptest: no postgres reachable (%v); set PGHOST, PGUSER and PGDATABASE to run these", err)
	}
	defer db.Close()
	if err := db.Ping(); err != nil {
		t.Skipf("apptest: no postgres reachable (%v); set PGHOST, PGUSER and PGDATABASE to run these", err)
	}
}

// WithScratchDB has to leave the application pointed at the scratch database,
// not at whatever the project's .env happens to say. Getting this wrong means
// a test suite quietly writing into a developer's working database.
func TestWithScratchDBCreatesAndMigratesAScratchDatabase(t *testing.T) {
	skipWithoutPostgres(t)
	oldMigrator := migration.GetMigrator()
	t.Cleanup(func() { _ = oldMigrator })

	migration.GetMigrator().AddMigration(&migration.Migration{
		Version: "20260201000000",
		Up: func(tx *sql.Tx) error {
			_, err := tx.Exec(`CREATE TABLE apptest_probe (id BIGSERIAL PRIMARY KEY, note TEXT)`)
			return err
		},
		Down: func(tx *sql.Tx) error {
			_, err := tx.Exec(`DROP TABLE apptest_probe`)
			return err
		},
	})

	a := New(t, WithEnv(postgresEnv()), WithScratchDB())

	// The configuration the application booted with now names the scratch
	// database, and it is not the placeholder.
	name := bootedDatabase(a, "postgres")
	if !strings.HasPrefix(name, "apptest_") {
		t.Fatalf("the postgres connection's Database = %q, want a scratch name", name)
	}
	if a.scratch == nil || a.scratch.name != name {
		t.Fatalf("scratch database = %+v, config says %q", a.scratch, name)
	}

	// The migration ran, in that database.
	db, err := sql.Open("pgx", dsnForDatabase(a.scratch.adminDSN, name))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	var n int
	err = db.QueryRow(`SELECT count(*) FROM information_schema.tables
	                   WHERE table_schema = current_schema() AND table_name = 'apptest_probe'`).Scan(&n)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Error("migrations did not run against the scratch database")
	}
}

// Two applications in one package must not share a database, or tests see
// each other's rows and start depending on order.
func TestWithScratchDBIsolatesEachApp(t *testing.T) {
	skipWithoutPostgres(t)
	// One environment passed to both, as a harness that builds it once and
	// reuses it does.
	env := postgresEnv()
	first := New(t, WithEnv(env), WithScratchDBNoMigrate())
	second := New(t, WithEnv(env), WithScratchDBNoMigrate())

	if first.scratch.name == second.scratch.name {
		t.Fatalf("both apps got %q", first.scratch.name)
	}

	// And the second made its database beside the configured one, not
	// beside the first's scratch database. When the rewrite went into a
	// configuration both shared, the second test in a package derived its
	// server from the first's scratch database — dropped when that test
	// ended — and every test after the first failed with `database
	// "apptest_…" does not exist`.
	original := "dbname=" + env["DB_DATABASE"]
	if !strings.Contains(second.scratch.adminDSN, original) {
		t.Errorf("the second app's server DSN %q does not name %s", second.scratch.adminDSN, original)
	}
}

// The connection WithScratchDB is handed may be one it cannot use, and the
// failure has to name the problem rather than open something.
func TestServerConnectionRejectsUnusableConfigurations(t *testing.T) {
	for _, tc := range []struct {
		name string
		cfg  *db.Config
		want string
	}{
		{"default names a missing connection", &db.Config{Default: "pg", Connections: map[string]db.ConnectionConfig{}}, `DB_CONNECTION="pg" names no configured connection`},
		{"sqlite", &db.Config{Default: "s", Connections: map[string]db.ConnectionConfig{"s": {Driver: "sqlite", Database: "x"}}}, "implemented for postgres and mysql"},
		{"libsql", &db.Config{Default: "l", Connections: map[string]db.ConnectionConfig{"l": {Driver: "libsql", URL: "http://x"}}}, "implemented for postgres and mysql"},
		{"sqlserver", &db.Config{Default: "m", Connections: map[string]db.ConnectionConfig{"m": {Driver: "sqlserver"}}}, "implemented for postgres and mysql"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			probe := &fatalRecorder{}
			serverConnection(probe, tc.cfg)
			if probe.message == "" {
				t.Fatal("accepted a configuration it cannot use")
			}
			if !strings.Contains(probe.message, tc.want) {
				t.Errorf("message = %q, want it to mention %q", probe.message, tc.want)
			}
		})
	}
}

func TestDSNForDatabaseReplacesOnlyTheName(t *testing.T) {
	got := parseDSN(dsnForDatabase("host=localhost port=5432 user=ada dbname=postgres sslmode=disable", "scratch"))
	if got["dbname"] != "scratch" {
		t.Errorf("dbname = %q", got["dbname"])
	}
	for key, want := range map[string]string{
		"host": "localhost", "port": "5432", "user": "ada", "sslmode": "disable",
	} {
		if got[key] != want {
			t.Errorf("%s = %q, want %q", key, got[key], want)
		}
	}
}

// fatalRecorder stands in for *testing.T so a failure path can be asserted
// without failing the test that asserts it.
type fatalRecorder struct{ message string }

func (f *fatalRecorder) Helper() {}
func (f *fatalRecorder) Fatalf(format string, args ...any) {
	if f.message == "" {
		f.message = sprintf(format, args...)
	}
}

// The drop is registered the instant the database exists, before anything
// that can fail. Everything after CREATE DATABASE calls t.Fatalf on failure,
// and Fatalf calls runtime.Goexit, so a cleanup registered later would never
// run — a developer iterating on a broken migration would accumulate one
// scratch database per attempt. (Observed: ten, before this was fixed.)
//
// The failure path itself cannot be driven through New, because New takes a
// *testing.T and its Fatalf would fail whichever test called it. So this
// asserts the two halves that can be checked: the teardown really drops, and
// it is safe to call more than once, which is what makes registering it early
// harmless.
func TestTearDownDropsTheDatabaseAndIsIdempotent(t *testing.T) {
	skipWithoutPostgres(t)
	a := New(t, WithEnv(postgresEnv()), WithScratchDBNoMigrate())

	name := a.scratch.name
	adminDSN := a.scratch.adminDSN
	if !databaseExists(t, adminDSN, name) {
		t.Fatalf("%s was not created", name)
	}

	a.tearDownScratch()
	if databaseExists(t, adminDSN, name) {
		t.Errorf("%s survived teardown", name)
	}

	// Called again by t.Cleanup at the end of the test; it must not fail or
	// panic on an already-dropped database.
	a.tearDownScratch()
}

func databaseExists(t *testing.T, adminDSN, name string) bool {
	t.Helper()
	db, err := sql.Open("pgx", adminDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM pg_database WHERE datname = $1`, name).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n > 0
}

// testAdminDSN is the server these tests create scratch databases on.
//
// It calls the builder the library itself uses rather than formatting a DSN
// beside it. A second copy would have to be kept in step, and the first
// version of it was already wrong in a way worth remembering: it wrote
// `password=` with no value for a server that needs no password, and the
// driver (lib/pq then; pgx reads it the same way) read the rest of the
// string as part of that empty value — so sslmode never arrived and the
// connection failed with "SSL is not enabled on the server", which is the
// exact error this whole change exists to stop producing.
func testAdminDSN(t *testing.T) string {
	t.Helper()
	cfg := postgresDBConfig()
	return serverDSN(t, cfg.Default, "postgres", cfg.Connections[cfg.Default])
}

// The connection's parameters reach the scratch database.
//
// This is the regression the whole design is for. An old version took host,
// user, password and port from an environment DSN and left the parameters
// alone, so a configuration saying sslmode=disable could be opened against a
// server reached with sslmode=require — and every test in the package died
// with "pq: SSL is not enabled on the server". Building from the connection
// the application opens makes that unrepresentable.
func TestTheConnectionsParamsSurviveIntoTheScratchDSN(t *testing.T) {
	cfg := postgresDBConfig()
	conn := cfg.Connections[cfg.Default]
	conn.Params = map[string]string{"sslmode": "disable", "connect_timeout": "7"}

	dsn := serverDSN(t, cfg.Default, "postgres", conn)
	for _, want := range []string{"sslmode=disable", "connect_timeout=7"} {
		if !strings.Contains(dsn, want) {
			t.Errorf("dsn %q is missing %q", dsn, want)
		}
	}
}

// An empty password is omitted rather than written as an empty value.
//
// `password=` followed by a space is read by libpq, lib/pq and pgx alike as a
// value that swallows what comes after it, so the options behind it never
// arrive. This cost an hour the first time, from a test helper that formatted
// its own DSN.
func TestAnEmptyPasswordIsLeftOutOfTheDSN(t *testing.T) {
	cfg := postgresDBConfig()
	conn := cfg.Connections[cfg.Default]
	conn.Password = ""

	dsn := serverDSN(t, cfg.Default, "postgres", conn)
	if strings.Contains(dsn, "password=") {
		t.Errorf("dsn %q writes an empty password", dsn)
	}
	if !strings.Contains(dsn, "sslmode=") {
		t.Errorf("dsn %q lost its options", dsn)
	}
}

// A Postgres connection that names its server with a URL is pointed at the
// scratch database in the same form, or the connector — which prefers the
// URL — would open the configured database and the test would write to it.
func TestPointAtRewritesAPostgresURL(t *testing.T) {
	cfg := &db.Config{Default: "pg", Connections: map[string]db.ConnectionConfig{"pg": {
		Driver: "postgres", Database: "app", URL: "postgres://ada@db.internal:5432/app?sslmode=disable",
	}}}
	pointAt(t, cfg, "postgres", "apptest_x")
	conn := cfg.Connections["pg"]
	if conn.Database != "apptest_x" || conn.URL != "postgres://ada@db.internal:5432/apptest_x?sslmode=disable" {
		t.Fatalf("pointed connection = %+v", conn)
	}
}

// A PostgreSQL connection is always to a database, so one DB_DATABASE names
// that the server does not have cannot make a scratch database — and the
// failure says so, rather than calling a server that answered unreachable.
func TestAScratchDatabaseBesideAMissingPostgresDatabaseSaysItIsMissing(t *testing.T) {
	skipWithoutPostgres(t)
	absent := scratchName() + "_absent"
	env := postgresEnv()
	env["DB_DATABASE"] = absent
	cfg := db.ConfigFromEnv(config.MapEnv(env))

	scratch, err := createScratchFor(migration.DriverPostgres, serverDSN(t, cfg.Default, "postgres", cfg.Connections[cfg.Default]))
	if err == nil {
		unregisterScratch(scratch)
		_ = dropScratch(scratch)
		t.Fatalf("a scratch database was made beside %s, which does not exist", absent)
	}
	var pgErr *pgconn.PgError
	if !strings.Contains(err.Error(), `database "`+absent+`" the connection names does not exist`) ||
		strings.Contains(err.Error(), "unreachable") || !errors.As(err, &pgErr) || pgErr.Code != "3D000" {
		t.Fatalf("got %v; want it to say %s does not exist, with the server's 3D000 underneath", err, absent)
	}
}
