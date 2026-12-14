package apptest

import (
	"database/sql"
	"testing"

	"lemmego.org/config"
	"lemmego.org/migration"
)

// sharing runs the test as though its package used Main, and drops what was
// shared when it ends, checking each database is gone.
func sharing(t *testing.T, driver, server string) {
	t.Helper()
	previous := scratchPool
	scratchPool = &pool{}
	scratchPool.enable()
	t.Cleanup(func() {
		var names []string
		for _, tpl := range scratchPool.templates {
			if tpl.scratch != nil {
				names = append(names, tpl.scratch.name)
			}
		}
		for _, idle := range scratchPool.idle {
			for _, db := range idle {
				names = append(names, db.scratch.name)
			}
		}
		scratchPool.drain()
		scratchPool = previous
		for _, name := range names {
			if sharedDatabaseExists(t, driver, server, name) {
				t.Errorf("shared database %s survived the drain", name)
			}
		}
	})
}

func sharedDatabaseExists(t *testing.T, driver, server, name string) bool {
	t.Helper()
	db, err := sql.Open(driver, server)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	query := `SELECT COUNT(*) FROM information_schema.schemata WHERE schema_name = ?`
	if driver == migration.DriverPostgres {
		query = `SELECT COUNT(*) FROM pg_database WHERE datname = $1`
	}
	var n int
	if err := db.QueryRow(query, name).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n > 0
}

// On MySQL a database is migrated once and handed from test to test, each
// receiving it as the migrations left it: rows another test inserted gone,
// rows a migration inserted back as they were, foreign keys and generated
// columns intact.
func TestMainSharesAMigratedMySQLDatabase(t *testing.T) {
	skipWithoutMySQL(t)
	migrations := 0
	isolateMigrations(t, &migration.Migration{
		Version: "20260301000001",
		Up: func(tx *sql.Tx) error {
			migrations++
			for _, statement := range []string{
				`CREATE TABLE plans (id BIGINT PRIMARY KEY, name VARCHAR(50), price INT, label VARCHAR(80) AS (CONCAT(name, ':', price)))`,
				`CREATE TABLE tenants (id BIGINT AUTO_INCREMENT PRIMARY KEY, plan_id BIGINT NOT NULL, FOREIGN KEY (plan_id) REFERENCES plans (id))`,
				`INSERT INTO plans (id, name, price) VALUES (1, 'free', 0), (2, 'pro', 20)`,
			} {
				if _, err := tx.Exec(statement); err != nil {
					return err
				}
			}
			return nil
		},
		Down: func(tx *sql.Tx) error { return nil },
	})
	cfg := mysqlConfig()
	conn := cfg["sql"].(config.M)["connections"].(config.M)["mysql"].(config.M)
	server := mysqlAdminDSN(t, "mysql", conn)
	sharing(t, migration.DriverMySQL, server)

	var first string
	for i := range 3 {
		t.Run("test", func(t *testing.T) {
			a := New(t, WithConfig(cfg), WithScratchDB())
			name, _ := conn["database"].(string)
			if i == 0 {
				first = name
			} else if name != first {
				t.Fatalf("test %d got database %s, want %s shared", i, name, first)
			}
			db, err := sql.Open("mysql", scratchDSN("mysql", server, name))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()

			var plans, tenants int
			var label string
			if err := db.QueryRow(`SELECT COUNT(*), (SELECT COUNT(*) FROM tenants), (SELECT label FROM plans WHERE id = 2) FROM plans`).Scan(&plans, &tenants, &label); err != nil {
				t.Fatal(err)
			}
			if plans != 2 || tenants != 0 || label != "pro:20" {
				t.Fatalf("test %d sees %d plans, %d tenants, plan 2 labelled %q; want the migrated 2, 0 and pro:20", i, plans, tenants, label)
			}
			// What the next test must not see: a row of its own, and a
			// migrated row changed.
			if _, err := db.Exec(`INSERT INTO tenants (plan_id) VALUES (2)`); err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(`UPDATE plans SET price = 99 WHERE id = 2`); err != nil {
				t.Fatal(err)
			}
			_ = a
		})
	}
	if migrations != 1 {
		t.Fatalf("migrated %d times for three tests, want once", migrations)
	}
	if got, _ := conn["database"].(string); got != "mysql" {
		t.Fatalf("config database after the tests = %q, want it restored", got)
	}
}

// On Postgres each test gets its own copy of a template migrated once.
func TestMainCopiesAMigratedPostgresTemplate(t *testing.T) {
	skipWithoutPostgres(t)
	migrations := 0
	isolateMigrations(t, &migration.Migration{
		Version: "20260301000002",
		Up: func(tx *sql.Tx) error {
			migrations++
			if _, err := tx.Exec(`CREATE TABLE plans (id BIGINT PRIMARY KEY, name TEXT)`); err != nil {
				return err
			}
			_, err := tx.Exec(`INSERT INTO plans VALUES (1, 'free')`)
			return err
		},
		Down: func(tx *sql.Tx) error { return nil },
	})
	cfg := postgresConfig()
	conn := cfg["sql"].(config.M)["connections"].(config.M)["postgres"].(config.M)
	server := testAdminDSN(t)
	sharing(t, migration.DriverPostgres, server)

	seen := map[string]bool{}
	for i := range 3 {
		t.Run("test", func(t *testing.T) {
			New(t, WithConfig(cfg), WithScratchDB())
			name, _ := conn["database"].(string)
			if seen[name] {
				t.Fatalf("test %d reused database %s, want a copy of its own", i, name)
			}
			seen[name] = true
			db, err := sql.Open("postgres", scratchDSN("postgres", server, name))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			var n int
			if err := db.QueryRow(`SELECT COUNT(*) FROM plans`).Scan(&n); err != nil {
				t.Fatal(err)
			}
			if n != 1 {
				t.Fatalf("test %d sees %d plans, want the migrated one", i, n)
			}
			if _, err := db.Exec(`INSERT INTO plans VALUES (2, 'pro')`); err != nil {
				t.Fatal(err)
			}
		})
	}
	if migrations != 1 {
		t.Fatalf("migrated %d times for three tests, want once", migrations)
	}
	for name := range seen {
		if sharedDatabaseExists(t, migration.DriverPostgres, server, name) {
			t.Errorf("copy %s survived its test", name)
		}
	}
}
