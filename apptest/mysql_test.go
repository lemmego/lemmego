package apptest

import (
	"database/sql"
	"os"
	"strings"
	"testing"

	"lemmego.org/config"
	"lemmego.org/migration"
)

func mysqlConfig() config.M {
	return config.M{
		"app": config.M{"name": "apptest", "env": "test", "port": 0},
		"sql": config.M{
			"default": "mysql",
			"connections": config.M{
				"mysql": config.M{
					"driver":   "mysql",
					"host":     envOr("MYSQL_HOST", "127.0.0.1"),
					"port":     3306,
					"database": envOr("MYSQL_DATABASE", "mysql"),
					"user":     envOr("MYSQL_USER", "root"),
					"password": os.Getenv("MYSQL_PASSWORD"),
				},
			},
		},
	}
}

func skipWithoutMySQL(t *testing.T) {
	t.Helper()
	cfg := mysqlConfig()
	conn := cfg["sql"].(config.M)["connections"].(config.M)["mysql"].(config.M)
	db, err := sql.Open("mysql", mysqlAdminDSN(t, "mysql", conn))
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

	cfg := mysqlConfig()
	conn := cfg["sql"].(config.M)["connections"].(config.M)["mysql"].(config.M)
	server := mysqlAdminDSN(t, "mysql", conn)

	var name string
	t.Run("scratch", func(t *testing.T) {
		a := New(t, WithConfig(cfg), WithScratchDB())
		name, _ = conn["database"].(string)
		if !strings.HasPrefix(name, "apptest_") || a.scratch == nil || a.scratch.name != name || a.scratch.driver != "mysql" {
			t.Fatalf("config database %q, scratch %+v: want one mysql scratch database", name, a.scratch)
		}
		if got := config.Get("sql.connections.mysql.database"); got != name {
			t.Fatalf("global config database = %v, want %s", got, name)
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

	if got, _ := conn["database"].(string); got != "mysql" {
		t.Fatalf("config database after the test = %q, want it restored to mysql", got)
	}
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
// the scratch database too, and both are restored afterwards.
func TestPointConfigAtRewritesAMySQLURL(t *testing.T) {
	cfg := config.M{"sql": config.M{"default": "mysql", "connections": config.M{"mysql": config.M{
		"driver": "mysql", "database": "app", "url": "mysql://ada@db.internal/app",
	}}}}
	restore := pointConfigAt(t, cfg, "", "apptest_x")
	conn := cfg["sql"].(config.M)["connections"].(config.M)["mysql"].(config.M)
	if conn["database"] != "apptest_x" || conn["url"] != "mysql://ada@db.internal/apptest_x" {
		t.Fatalf("pointed config = %v", conn)
	}
	restore()
	if conn["database"] != "app" || conn["url"] != "mysql://ada@db.internal/app" {
		t.Fatalf("restored config = %v", conn)
	}
}
