package migration

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// The dialect a migration's schema builder renders for is the run's, not
// DB_DRIVER's: a harness migrating a SQLite scratch database while the
// process environment says postgres must get SQLite DDL, without setting the
// environment variable — which a parallel test cannot do.
func TestASchemaBuiltDuringARunRendersForThatRunsDialect(t *testing.T) {
	t.Setenv("DB_DRIVER", DriverPostgres)

	oldMigrator := migrator
	t.Cleanup(func() { migrator = oldMigrator })
	migrator = &Migrator{Versions: []string{}, Migrations: map[string]*Migration{}}

	var rendered string
	migrator.AddMigration(&Migration{
		Version: "001",
		Up: func(tx *sql.Tx) error {
			rendered = Create("widgets", func(t *Table) { t.Increments("id") }).Build()
			_, err := tx.Exec(rendered)
			return err
		},
		Down: func(*sql.Tx) error { return nil },
	})

	db, err := sql.Open(DriverSQLite, filepath.Join(t.TempDir(), "run.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := Migrate(db, DriverSQLite); err != nil {
		t.Fatalf("Migrate: %v\nrendered: %s", err, rendered)
	}
	if !strings.Contains(rendered, "AUTOINCREMENT") {
		t.Fatalf("a SQLite run rendered for DB_DRIVER=postgres:\n%s", rendered)
	}
	if got := RunningDialect(); got != "" {
		t.Fatalf("RunningDialect() = %q after the run, want empty", got)
	}
	if got := NewSchema().dialect; got != DriverPostgres {
		t.Fatalf("outside a run the schema builder read %q, want DB_DRIVER's %q", got, DriverPostgres)
	}
}

// Migrate is one step: concurrent runs against different databases each
// migrate their own, rather than one run's Up executing against the database
// another run's Init pointed the shared migrator at.
func TestConcurrentMigrateCallsEachMigrateTheirOwnDatabase(t *testing.T) {
	oldMigrator := migrator
	t.Cleanup(func() { migrator = oldMigrator })
	migrator = &Migrator{Versions: []string{}, Migrations: map[string]*Migration{}}
	for i := 1; i <= 3; i++ {
		table := fmt.Sprintf("t%d", i)
		migrator.AddMigration(&Migration{
			Version: fmt.Sprintf("%03d", i),
			Up: func(tx *sql.Tx) error {
				_, err := tx.Exec(Create(table, func(t *Table) { t.Increments("id") }).Build())
				return err
			},
			Down: func(*sql.Tx) error { return nil },
		})
	}

	const n = 12
	dbs := make([]*sql.DB, n)
	for i := range dbs {
		db, err := sql.Open(DriverSQLite, filepath.Join(t.TempDir(), fmt.Sprintf("db%d.db", i)))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		dbs[i] = db
	}

	var wg sync.WaitGroup
	errs := make([]error, n)
	for i, db := range dbs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = Migrate(db, DriverSQLite)
		}()
	}
	wg.Wait()

	for i, db := range dbs {
		if errs[i] != nil {
			t.Errorf("database %d: %v", i, errs[i])
			continue
		}
		var count int
		if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name IN ('t1','t2','t3')`).Scan(&count); err != nil {
			t.Fatalf("database %d: %v", i, err)
		}
		if count != 3 {
			t.Errorf("database %d has %d of its 3 tables: another run migrated it, or migrated its tables elsewhere", i, count)
		}
	}
}
