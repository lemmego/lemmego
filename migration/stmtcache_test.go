package migration

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	"lemmego.org/db/stmtcache"
)

// A migration run in the process must not leave the ORM holding statements
// prepared against the schema it replaced: Up, Down and Fresh each drop
// every cached statement when they finish.
func TestEveryRunDropsCachedStatements(t *testing.T) {
	db, err := sql.Open(DriverSQLite, filepath.Join(t.TempDir(), "migration.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("CREATE TABLE probe (id INTEGER PRIMARY KEY, v INTEGER)"); err != nil {
		t.Fatal(err)
	}

	oldMigrator := migrator
	defer func() { migrator = oldMigrator }()
	migrator = &Migrator{Versions: []string{}, Migrations: map[string]*Migration{}}
	migrator.AddMigration(&Migration{Version: "001",
		Up:   func(tx *sql.Tx) error { _, err := tx.Exec("CREATE TABLE IF NOT EXISTS extra (id INTEGER)"); return err },
		Down: func(tx *sql.Tx) error { _, err := tx.Exec("DROP TABLE IF EXISTS extra"); return err }})
	m, err := Init(db, DriverSQLite)
	if err != nil {
		t.Fatal(err)
	}

	cache := stmtcache.New(db, 8)
	defer cache.Close()
	warm := func() {
		t.Helper()
		for range 2 {
			rows, err := cache.QueryContext(context.Background(), "SELECT * FROM probe WHERE id = ?", 1)
			if err != nil {
				t.Fatal(err)
			}
			rows.Close()
		}
		if cache.Len() != 1 {
			t.Fatal("the probe statement was not cached; the test exercises nothing")
		}
	}

	for _, run := range []struct {
		name string
		fn   func() error
	}{
		{"Up", func() error { return m.Up(-1) }},
		{"Down", func() error { return m.Down(1) }},
		{"Fresh", m.Fresh},
	} {
		warm()
		if err := run.fn(); err != nil {
			t.Fatalf("%s: %v", run.name, err)
		}
		if n := cache.Len(); n != 0 {
			t.Fatalf("after %s the cache still holds %d statements", run.name, n)
		}
	}
}
