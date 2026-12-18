package apptest

import (
	"database/sql"
	"os"
	"strings"
	"testing"

	"lemmego.org/config"
	"lemmego.org/db"
	"lemmego.org/migration"
)

func mysqlEnv() map[string]string {
	return map[string]string{
		"DB_CONNECTION": "mysql",
		"DB_DRIVER":     "mysql",
		"DB_URL":        "",
		"DB_PARAMS":     "",
		"DB_HOST":       envOr("MYSQL_HOST", "127.0.0.1"),
		"DB_PORT":       "3306",
		"DB_DATABASE":   envOr("MYSQL_DATABASE", "mysql"),
		"DB_USERNAME":   envOr("MYSQL_USER", "root"),
		"DB_PASSWORD":   os.Getenv("MYSQL_PASSWORD"),
	}
}

// mysqlServer is the DSN of the server mysqlEnv names, as WithScratchDB
// builds it.
func mysqlServer(t testingT) string {
	cfg := db.ConfigFromEnv(config.MapEnv(mysqlEnv()))
	return serverDSN(t, cfg.Default, "mysql", cfg.Connections[cfg.Default])
}

func skipWithoutMySQL(t *testing.T) {
	t.Helper()
	db, err := sql.Open("mysql", mysqlServer(t))
	if err == nil {
		defer db.Close()
		err = db.Ping()
	}
	if err != nil {
		t.Skipf("apptest: no mysql reachable (%v); set MYSQL_HOST and MYSQL_USER to run these", err)
	}
}

// isolateMigrations runs the test with only the given migrations registered.
// The registry is process-wide, so another test's Postgres DDL would otherwise
// be run against MySQL, and this one's against Postgres.
func isolateMigrations(t *testing.T, migrations ...*migration.Migration) {
	t.Helper()
	m := migration.GetMigrator()
	versions, registered := m.Versions, m.Migrations
	m.Versions, m.Migrations = nil, map[string]*migration.Migration{}
	for _, mg := range migrations {
		m.AddMigration(mg)
	}
	t.Cleanup(func() { m.Versions, m.Migrations = versions, registered })
}

// A MySQL application gets a scratch database of its own: created on the
// configured server, migrated, pointed at, and dropped when the test ends.
func TestWithScratchDBOnMySQLCreatesMigratesAndDrops(t *testing.T) {
	skipWithoutMySQL(t)
	isolateMigrations(t, &migration.Migration{
		Version: "20260301000000",
		Up: func(tx *sql.Tx) error {
			_, err := tx.Exec(`CREATE TABLE apptest_mysql_probe (id BIGINT PRIMARY KEY, note TEXT)`)
			return err
		},
		Down: func(tx *sql.Tx) error {
			_, err := tx.Exec(`DROP TABLE apptest_mysql_probe`)
			return err
		},
	})

	env := mysqlEnv()
	server := mysqlServer(t)

	var name string
	t.Run("scratch", func(t *testing.T) {
		a := New(t, WithEnv(env), WithScratchDB())
		name = bootedDatabase(a, "mysql")
		if !strings.HasPrefix(name, "apptest_") || a.scratch == nil || a.scratch.name != name || a.scratch.driver != "mysql" {
			t.Fatalf("config database %q, scratch %+v: want one mysql scratch database", name, a.scratch)
		}

		db, err := sql.Open("mysql", scratchDSN("mysql", server, name))
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		var n int
		if err := db.QueryRow(`SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = ? AND table_name = 'apptest_mysql_probe'`, name).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 1 {
			t.Fatalf("apptest_mysql_probe in %s: %d tables, want the migrated one", name, n)
		}
	})

	db, err := sql.Open("mysql", server)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM information_schema.schemata WHERE schema_name = ?`, name).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("scratch database %s still exists after the test", name)
	}
}

// Both DSN forms the framework accepts are read, and parseTime is kept, or
// added when the DSN does not say.
func TestMySQLDSNForms(t *testing.T) {
	cases := map[string]string{
		"ada:secret@tcp(db.internal:3307)/app?parseTime=false":    "ada:secret@tcp(db.internal:3307)/apptest_x",
		"mysql://ada:secret@db.internal:3307/app?charset=utf8mb4": "ada:secret@tcp(db.internal:3307)/apptest_x?charset=utf8mb4&parseTime=true",
	}
	for in, want := range cases {
		got, err := mysqlDSN(in, "apptest_x")
		if err != nil || got != want {
			t.Errorf("mysqlDSN(%q) = %q, %v; want %q", in, got, err, want)
		}
	}

	url, err := mysqlURL("mysql://ada:secret@db.internal:3307/app?charset=utf8mb4", "apptest_x")
	if err != nil || url != "mysql://ada:secret@db.internal:3307/apptest_x?charset=utf8mb4" {
		t.Errorf("mysqlURL = %q, %v; want the url pointed at apptest_x", url, err)
	}
}

// A MySQL connection that names its server with a url has the url pointed at
// the scratch database too.
func TestPointAtRewritesAMySQLURL(t *testing.T) {
	cfg := &db.Config{Default: "mysql", Connections: map[string]db.ConnectionConfig{"mysql": {
		Driver: "mysql", Database: "app", URL: "mysql://ada@db.internal/app",
	}}}
	pointAt(t, cfg, "mysql", "apptest_x")
	conn := cfg.Connections["mysql"]
	if conn.Database != "apptest_x" || conn.URL != "mysql://ada@db.internal/apptest_x" {
		t.Fatalf("pointed connection = %+v", conn)
	}
}
