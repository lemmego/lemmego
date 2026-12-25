package migration

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestAddRegistersUnderTheNamesVersion(t *testing.T) {
	m := withEmptyMigrator(t)
	mg := Add("20261225000000_create_posts", SQL(`SELECT 1`), SQL(`SELECT 1`))
	if mg.Version != "20261225000000" || mg.Name != "20261225000000_create_posts" {
		t.Fatalf("Add registered version %q name %q", mg.Version, mg.Name)
	}
	if len(m.Versions) != 1 || m.Migrations["20261225000000"] != mg {
		t.Fatalf("the migrator holds %v", m.Versions)
	}
	// The same migration registered again — a host composing its
	// application twice in one process — is still one migration.
	Add("20261225000000_create_posts", SQL(`SELECT 1`), nil)
	if len(m.Versions) != 1 {
		t.Fatalf("registering a migration again duplicated it: %v", m.Versions)
	}
}

func TestAddRefusesASecondMigrationForOneVersion(t *testing.T) {
	m := withEmptyMigrator(t)
	Add("20261225000000_create_posts", SQL(`SELECT 1`), nil)
	err := recoverError(func() { Add("20261225000000_create_tags", SQL(`SELECT 1`), nil) })
	if !errors.Is(err, errDuplicateVersion) || !strings.Contains(err.Error(), "create_posts") || !strings.Contains(err.Error(), "create_tags") {
		t.Fatalf("a second migration for one version was not refused naming both: %v", err)
	}
	m.AddMigration(&Migration{Version: "20261226000000", Up: func(*sql.Tx) error { return nil }})
	if err := recoverError(func() { Add("20261226000000_create_tags", SQL(`SELECT 1`), nil) }); !errors.Is(err, errDuplicateVersion) {
		t.Fatalf("Add took the version of a migration AddMigration registered: %v", err)
	}
}

func TestAddRefusesWhatCannotBeAMigration(t *testing.T) {
	withEmptyMigrator(t)
	for _, name := range []string{"create_posts", "20261225000000", "20261225000000_", "20261225000000_create posts", "v1_create_posts", ""} {
		if err := recoverError(func() { Add(name, SQL(`SELECT 1`), nil) }); err == nil || !strings.Contains(err.Error(), "version and a description") {
			t.Errorf("Add(%q) = %v; want a refusal of the name", name, err)
		}
	}
	if err := recoverError(func() { Add("20261225000000_x", nil, nil) }); err == nil {
		t.Error("Add took a nil up step")
	}
	if err := recoverError(func() { SQL() }); err == nil {
		t.Error("SQL took no statements")
	}
	if err := recoverError(func() { AddIn("../billing", "20261225000000_x", SQL(`SELECT 1`), nil) }); err == nil {
		t.Error("AddIn took a path outside the migrations root")
	}
}

// The card's promise: registration is a package-level var and costs nothing
// at boot — no table callback runs and no DDL is rendered until a migration
// run applies the step, for that run's database.
func TestAddRendersNothingUntilTheStepRuns(t *testing.T) {
	db, _ := newSQLiteMigrator(t)
	calls := 0
	Add("20261225000000_create_lazy",
		Create("lazy", func(t *Table) {
			calls++
			t.ID()
		}),
		Drop("lazy"))
	if calls != 0 {
		t.Fatalf("registering ran the table callback %d times", calls)
	}
	if err := Migrate(db, DriverSQLite); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("migrating ran the table callback %d times; want 1", calls)
	}
}

// A database migrated by v0.7.0 — schema_migrations holding versions that
// AddMigration registered — keeps working once the files are rewritten with
// Add: the version is the name's prefix, so the migration is recognised as
// applied, is not run again, and rolls back with Add's down step.
func TestADatabaseMigratedWithAddMigrationIsRecognisedByAdd(t *testing.T) {
	eachServer(t, func(t *testing.T, s server) {
		// v0.7.0's shape, as the scaffold and `migrate create` wrote it.
		migrator.AddMigration(&Migration{
			Version: "20250903034025",
			Up: func(tx *sql.Tx) error {
				for _, statement := range Create("upgrade_users", func(t *Table) {
					t.BigIncrements("id").Primary()
					t.String("email", 255).Unique()
					t.DateTime("created_at", 6).Nullable()
				}).Statements() {
					if _, err := tx.Exec(statement); err != nil {
						return err
					}
				}
				return nil
			},
			Down: func(tx *sql.Tx) error {
				_, err := tx.Exec(Drop("upgrade_users").Build())
				return err
			},
		})
		s.up(t)
		if err := s.exec(`INSERT INTO upgrade_users (email) VALUES (?)`, "kept@example.com"); err != nil {
			t.Fatal(err)
		}

		// The same migration as v0.8 writes it, in a fresh process.
		withEmptyMigrator(t)
		ran := 0
		Add("20250903034025_create_users_table",
			Func(func(tx *sql.Tx) error { ran++; return nil }),
			Drop("upgrade_users"))
		Add("20250903034026_create_upgrade_posts",
			Create("upgrade_posts", func(t *Table) {
				t.ID()
				t.ForeignID("upgrade_user_id").Constrained("upgrade_users").CascadeOnDelete()
				t.Timestamps()
			}),
			Drop("upgrade_posts"))
		m, err := Init(s.db, s.dialect)
		if err != nil {
			t.Fatal(err)
		}
		if !m.Migrations["20250903034025"].done || m.Migrations["20250903034026"].done {
			t.Fatal("Init did not recognise the applied migration by its version")
		}
		if err := m.Up(-1); err != nil {
			t.Fatalf("applying the new migration beside the old: %v", err)
		}
		if ran != 0 {
			t.Fatal("the migration v0.7.0 applied ran again")
		}
		if err := s.exec(`INSERT INTO upgrade_posts (upgrade_user_id) VALUES (?)`, 1); err != nil {
			t.Fatalf("the new table cannot reference the old one: %v", err)
		}
		// Two steps back: the new migration, then the old one through Add's down.
		if err := m.Down(2); err != nil {
			t.Fatalf("rolling back through Add's down steps: %v", err)
		}
		if s.tableExists(t, "upgrade_users") || s.tableExists(t, "upgrade_posts") {
			t.Fatal("rolling back left a table behind")
		}
		var remaining int
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM schema_migrations`).Scan(&remaining); err != nil {
			t.Fatal(err)
		}
		if remaining != 0 {
			t.Fatalf("schema_migrations still holds %d rows", remaining)
		}
	})
}

func TestStepsRunInOrderAndStopAtTheFirstError(t *testing.T) {
	db, m := newSQLiteMigrator(t)
	var order []string
	note := func(s string) Step { return Func(func(*sql.Tx) error { order = append(order, s); return nil }) }
	Add("20261225000001_several",
		Steps(note("a"), SQL(`CREATE TABLE several (id INTEGER)`, `CREATE INDEX several_id ON several (id)`), note("b")),
		Steps(SQL(`DROP TABLE several`), note("c")))
	Add("20261225000002_broken",
		Steps(note("d"), SQL(`CREATE TABLE`), note("never")),
		nil)
	if _, err := Init(db, DriverSQLite); err != nil {
		t.Fatal(err)
	}
	err := m.Up(-1)
	if err == nil || !strings.Contains(err.Error(), "CREATE TABLE") {
		t.Fatalf("a failing statement was not reported with its SQL: %v", err)
	}
	if got := strings.Join(order, ","); got != "a,b,d" {
		t.Fatalf("steps ran %s; want a,b,d", got)
	}
	// The batch is one transaction, so nothing of it stayed.
	var tables int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE name = 'several'`).Scan(&tables); err != nil {
		t.Fatal(err)
	}
	if tables != 0 {
		t.Fatal("the failed batch left a table behind")
	}
}

func TestAMigrationWithoutADownCannotBeReverted(t *testing.T) {
	db, m := newSQLiteMigrator(t)
	Add("20261225000000_one_way", SQL(`CREATE TABLE one_way (id INTEGER)`), nil)
	if err := Migrate(db, DriverSQLite); err != nil {
		t.Fatal(err)
	}
	if err := m.Down(1); err == nil || !strings.Contains(err.Error(), "20261225000000_one_way cannot be reverted") {
		t.Fatalf("Down = %v; want the migration named as irreversible", err)
	}
}

type dialectName string

func TestSQLForRunsTheStatementsForTheDatabaseBeingMigrated(t *testing.T) {
	eachServer(t, func(t *testing.T, s server) {
		var seen dialectName
		Add("20261225000000_per_dialect",
			SQLFor(func(d dialectName) []string {
				seen = d
				if d == "postgres" {
					return []string{`CREATE TABLE per_dialect (id BIGSERIAL PRIMARY KEY)`}
				}
				return []string{`CREATE TABLE per_dialect (id INTEGER)`}
			}),
			SQL(`DROP TABLE per_dialect`))
		Add("20261225000001_unsupported",
			SQLFor(func(d dialectName) []string { return nil }),
			nil)
		m, err := Init(s.db, s.dialect)
		if err != nil {
			t.Fatal(err)
		}
		if err := m.Up(1); err != nil {
			t.Fatal(err)
		}
		want := dialectName(s.dialect)
		if s.name == "mariadb" {
			want = "mysql"
		}
		if seen != want || !s.tableExists(t, "per_dialect") {
			t.Fatalf("SQLFor was given %q and the table exists: %v", seen, s.tableExists(t, "per_dialect"))
		}
		if err := m.Up(1); err == nil || !strings.Contains(err.Error(), fmt.Sprintf("no SQL for dialect %q", want)) {
			t.Fatalf("a dialect with no statements was not refused: %v", err)
		}
	})
}

// A schema step reports what Build would panic over, as the migration's
// error rather than a crash part-way through a run.
func TestASchemaStepReturnsWhatBuildWouldPanicOver(t *testing.T) {
	db, m := newSQLiteMigrator(t)
	Add("20261225000000_no_table",
		Create("orphans", func(t *Table) {
			t.ID()
			t.BigInt("parent_id")
			t.Foreign("parent_id") // no table
		}), nil)
	if _, err := Init(db, DriverSQLite); err != nil {
		t.Fatal(err)
	}
	if err := m.Up(1); err == nil || !strings.Contains(err.Error(), "names no table") {
		t.Fatalf("Up = %v; want the missing table reported", err)
	}

	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	err = AlterFor(DriverSQLite, "orphans", func(t *Table) { t.Check("orphans_sane", "id > 0") }).Apply(tx)
	if err == nil || !strings.Contains(err.Error(), "SQLite cannot alter") {
		t.Fatalf("Apply = %v; want SQLite's refusal as an error", err)
	}
}

func recoverError(fn func()) (err error) {
	defer func() {
		if r := recover(); r != nil {
			if e, ok := r.(error); ok {
				err = e
				return
			}
			err = fmt.Errorf("%v", r)
		}
	}()
	fn()
	return nil
}

// Registering is what a migrations package does at init, once per
// migration: it must stay a map insert.
func BenchmarkAdd(b *testing.B) {
	names := make([]string, 100)
	for i := range names {
		names[i] = fmt.Sprintf("2026%010d_create_table_%d", i, i)
	}
	up := Create("posts", func(t *Table) { t.ID(); t.Timestamps() })
	down := Drop("posts")
	old := migrator
	b.Cleanup(func() { migrator = old })
	b.ReportAllocs()
	for b.Loop() {
		migrator = &Migrator{Versions: []string{}, Migrations: map[string]*Migration{}}
		for _, name := range names {
			Add(name, up, down)
		}
	}
}
