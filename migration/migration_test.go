package migration

import (
	"database/sql"
	"errors"
	"go/parser"
	"go/token"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	_ "github.com/glebarez/go-sqlite"
)

func TestDownStepRollsBackLatestBatches(t *testing.T) {
	db, err := sql.Open(DriverSQLite, filepath.Join(t.TempDir(), "migration.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	oldMigrator := migrator
	defer func() { migrator = oldMigrator }()
	migrator = &Migrator{Versions: []string{}, Migrations: map[string]*Migration{}}

	mg1 := &Migration{Version: "001", Up: func(*sql.Tx) error { return nil }, Down: func(*sql.Tx) error { return nil }}
	mg2 := &Migration{Version: "002", Up: func(*sql.Tx) error { return nil }, Down: func(*sql.Tx) error { return nil }}
	migrator.AddMigration(mg1)
	migrator.AddMigration(mg2)
	m, err := Init(db, DriverSQLite)
	if err != nil {
		t.Fatal(err)
	}

	if err := m.Up(1); err != nil {
		t.Fatal(err)
	}
	if err := m.Up(1); err != nil {
		t.Fatal(err)
	}
	if err := m.Down(1); err != nil {
		t.Fatal(err)
	}

	var remaining int
	if err := db.QueryRow("SELECT COUNT(*) FROM schema_migrations").Scan(&remaining); err != nil {
		t.Fatal(err)
	}
	if remaining != 1 {
		t.Fatalf("remaining migrations = %d, want 1", remaining)
	}
	if mg2.done {
		t.Fatal("latest migration is still marked done")
	}
}

func TestDownStepDoesNotRequireOlderMigrationsToBeRegistered(t *testing.T) {
	db, m := newSQLiteMigrator(t)
	m.AddMigration(&Migration{
		Version: "002",
		Up:      func(*sql.Tx) error { return nil },
		Down: func(tx *sql.Tx) error {
			_, err := tx.Exec("DROP TABLE known_migration")
			return err
		},
	})
	if _, err := db.Exec(`CREATE TABLE known_migration (value TEXT);
		INSERT INTO schema_migrations VALUES ('legacy_unknown', 1);
		INSERT INTO schema_migrations VALUES ('002', 2);`); err != nil {
		t.Fatal(err)
	}
	if _, err := Init(db, DriverSQLite); err != nil {
		t.Fatal(err)
	}
	if err := m.Down(1); err != nil {
		t.Fatalf("down latest registered migration: %v", err)
	}
	var remaining int
	if err := db.QueryRow("SELECT COUNT(*) FROM schema_migrations WHERE version = 'legacy_unknown'").Scan(&remaining); err != nil {
		t.Fatal(err)
	}
	if remaining != 1 {
		t.Fatalf("unknown older migration rows = %d, want 1", remaining)
	}
}

func newSQLiteMigrator(t *testing.T) (*sql.DB, *Migrator) {
	t.Helper()

	db, err := sql.Open(DriverSQLite, filepath.Join(t.TempDir(), "migration.db"))
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })

	m := &Migrator{Versions: []string{}, Migrations: map[string]*Migration{}}
	oldMigrator := migrator
	migrator = m
	t.Cleanup(func() { migrator = oldMigrator })
	initialized, err := Init(db, DriverSQLite)
	if err != nil {
		t.Fatal(err)
	}
	return db, initialized
}

type pathScopedMigrator interface {
	AddMigrationIn(string, *Migration) error
	UsePaths(...string) error
}

func requirePathScopedMigrator(t *testing.T, m *Migrator) pathScopedMigrator {
	t.Helper()
	scoped, ok := any(m).(pathScopedMigrator)
	if !ok {
		t.Fatal("Migrator does not expose path-aware registration and selection")
	}
	return scoped
}

func addPathTableMigration(t *testing.T, scoped pathScopedMigrator, path, version, table string) {
	t.Helper()
	err := scoped.AddMigrationIn(path, &Migration{
		Version: version,
		Up: func(tx *sql.Tx) error {
			_, err := tx.Exec("CREATE TABLE " + table + " (value TEXT)")
			if err != nil {
				return err
			}
			_, err = tx.Exec("INSERT INTO " + table + " VALUES ('preserved')")
			return err
		},
		Down: func(tx *sql.Tx) error {
			_, err := tx.Exec("DROP TABLE " + table)
			return err
		},
	})
	if err != nil {
		t.Fatalf("register %s migration: %v", path, err)
	}
}

func TestMigratorAppliesOnlySelectedPathAndKeepsLegacyAllPaths(t *testing.T) {
	db, m := newSQLiteMigrator(t)
	scoped := requirePathScopedMigrator(t, m)

	for _, migration := range []struct {
		path, version, table string
	}{
		{path: "platform", version: "001", table: "platform_only"},
		{path: "tenant", version: "002", table: "tenant_only"},
	} {
		migration := migration
		err := scoped.AddMigrationIn(migration.path, &Migration{
			Version: migration.version,
			Up: func(tx *sql.Tx) error {
				_, err := tx.Exec("CREATE TABLE " + migration.table + " (id INTEGER)")
				return err
			},
			Down: func(tx *sql.Tx) error {
				_, err := tx.Exec("DROP TABLE " + migration.table)
				return err
			},
		})
		if err != nil {
			t.Fatalf("register %s migration: %v", migration.path, err)
		}
	}

	if err := scoped.UsePaths("tenant"); err != nil {
		t.Fatalf("select tenant path: %v", err)
	}
	if err := m.Up(0); err != nil {
		t.Fatalf("apply tenant path: %v", err)
	}
	if _, err := db.Exec("SELECT * FROM tenant_only"); err != nil {
		t.Fatalf("tenant migration was not applied: %v", err)
	}
	if _, err := db.Exec("SELECT * FROM platform_only"); err == nil {
		t.Fatal("platform migration ran while only the tenant path was selected")
	}

	if err := scoped.UsePaths(); err != nil {
		t.Fatalf("clear path selection: %v", err)
	}
	if err := m.Up(0); err != nil {
		t.Fatalf("apply legacy all-path set: %v", err)
	}
	if _, err := db.Exec("SELECT * FROM platform_only"); err != nil {
		t.Fatalf("unscoped platform migration was not applied: %v", err)
	}
}

func TestMigratorDownOnlyRevertsSelectedPath(t *testing.T) {
	db, m := newSQLiteMigrator(t)
	scoped := requirePathScopedMigrator(t, m)
	addPathTableMigration(t, scoped, "platform", "001", "platform_down")
	addPathTableMigration(t, scoped, "tenant", "002", "tenant_down")
	if err := m.Up(0); err != nil {
		t.Fatal(err)
	}
	if err := scoped.UsePaths("tenant"); err != nil {
		t.Fatal(err)
	}
	if err := m.Down(0); err != nil {
		t.Fatalf("down tenant path: %v", err)
	}
	if _, err := db.Exec("SELECT * FROM platform_down"); err != nil {
		t.Fatalf("platform migration was reverted: %v", err)
	}
	if _, err := db.Exec("SELECT * FROM tenant_down"); err == nil {
		t.Fatal("tenant migration remains after down of the tenant path")
	}
	if got := countMigrations(t, db); got != 1 {
		t.Fatalf("applied migrations after tenant down = %d, want 1", got)
	}
}

func TestMigratorStatusListsOnlySelectedPath(t *testing.T) {
	_, m := newSQLiteMigrator(t)
	scoped := requirePathScopedMigrator(t, m)
	addPathTableMigration(t, scoped, "platform", "001", "platform_status")
	addPathTableMigration(t, scoped, "tenant", "002", "tenant_status")
	if err := m.Up(0); err != nil {
		t.Fatal(err)
	}
	if err := scoped.UsePaths("platform"); err != nil {
		t.Fatal(err)
	}

	oldStdout := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	statusErr := m.MigrationStatus()
	_ = w.Close()
	os.Stdout = oldStdout
	output, readErr := io.ReadAll(r)
	_ = r.Close()
	if statusErr != nil {
		t.Fatalf("migration status: %v", statusErr)
	}
	if readErr != nil {
		t.Fatalf("read status output: %v", readErr)
	}
	if !strings.Contains(string(output), "001") || strings.Contains(string(output), "002") {
		t.Fatalf("platform status output = %q, want only migration 001", output)
	}
}

func TestMigratorFreshOnlyRecreatesSelectedPath(t *testing.T) {
	db, m := newSQLiteMigrator(t)
	scoped := requirePathScopedMigrator(t, m)
	addPathTableMigration(t, scoped, "platform", "001", "platform_fresh")
	addPathTableMigration(t, scoped, "tenant", "002", "tenant_fresh")
	if err := m.Up(0); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO platform_fresh VALUES ('keep')"); err != nil {
		t.Fatal(err)
	}
	if err := scoped.UsePaths("tenant"); err != nil {
		t.Fatal(err)
	}
	if err := m.Fresh(); err != nil {
		t.Fatalf("fresh tenant path: %v", err)
	}
	var platformRows, tenantRows int
	if err := db.QueryRow("SELECT COUNT(*) FROM platform_fresh").Scan(&platformRows); err != nil {
		t.Fatalf("read platform table after tenant fresh: %v", err)
	}
	if err := db.QueryRow("SELECT COUNT(*) FROM tenant_fresh").Scan(&tenantRows); err != nil {
		t.Fatalf("read tenant table after tenant fresh: %v", err)
	}
	if platformRows != 2 || tenantRows != 1 {
		t.Fatalf("rows after tenant fresh: platform=%d tenant=%d, want platform=2 tenant=1", platformRows, tenantRows)
	}
	if got := countMigrations(t, db); got != 2 {
		t.Fatalf("applied migrations after tenant fresh = %d, want 2", got)
	}
}

func TestMigratorRejectsInvalidSelectedPathWithoutChangingSelection(t *testing.T) {
	db, m := newSQLiteMigrator(t)
	scoped := requirePathScopedMigrator(t, m)
	addPathTableMigration(t, scoped, "tenant", "001", "safe_tenant")
	if err := scoped.UsePaths("tenant"); err != nil {
		t.Fatal(err)
	}
	if err := scoped.UsePaths("../tenant"); err == nil {
		t.Fatal("parent traversal path was accepted")
	}
	if err := m.Up(0); err != nil {
		t.Fatalf("previous valid selection was lost after invalid path: %v", err)
	}
	if _, err := db.Exec("SELECT * FROM safe_tenant"); err != nil {
		t.Fatalf("safe selected path was not applied: %v", err)
	}
}

func TestInitResetsSelectedPaths(t *testing.T) {
	db, m := newSQLiteMigrator(t)
	scoped := requirePathScopedMigrator(t, m)
	addPathTableMigration(t, scoped, "tenant", "init-reset-tenant", "init_reset_tenant")
	if err := scoped.UsePaths("tenant"); err != nil {
		t.Fatal(err)
	}
	if _, err := Init(db, DriverSQLite); err != nil {
		t.Fatalf("reinitialize migrator: %v", err)
	}
	if err := m.Up(0); err != nil {
		t.Fatalf("run after Init reset: %v", err)
	}
	if _, err := db.Exec("SELECT * FROM init_reset_tenant"); err != nil {
		t.Fatalf("Init did not reset selected paths: %v", err)
	}
}

func TestCreateMigrationInGeneratesScopedRegistrationUnderRoot(t *testing.T) {
	root := t.TempDir()
	t.Setenv("MIGRATIONS_DIR", root)
	if err := CreateMigrationIn("tenant", "create_orders_table"); err != nil {
		t.Fatalf("CreateMigrationIn() error = %v", err)
	}
	files, err := filepath.Glob(filepath.Join(root, "tenant", "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 {
		t.Fatalf("generated files = %v, want one migration under tenant path", files)
	}
	content, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(content), `AddIn("tenant", "`) {
		t.Fatalf("generated migration lacks scoped registration: %s", content)
	}
	if !strings.Contains(string(content), "package tenant") {
		t.Fatalf("generated migration has wrong package name: %s", content)
	}
	if _, err := parser.ParseFile(token.NewFileSet(), files[0], content, parser.AllErrors); err != nil {
		t.Fatalf("generated migration is invalid Go: %v", err)
	}
}

func TestCreateMigrationInRejectsTraversal(t *testing.T) {
	root := t.TempDir()
	t.Setenv("MIGRATIONS_DIR", root)
	if err := CreateMigrationIn("../outside", "create_orders_table"); err == nil {
		t.Fatal("CreateMigrationIn accepted a traversal path")
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(root), "outside")); !os.IsNotExist(err) {
		t.Fatalf("unexpected outside path state: %v", err)
	}
}

func TestUpRollsBackMigrationErrorAndDoneState(t *testing.T) {
	db, m := newSQLiteMigrator(t)
	wantErr := errors.New("up failed")
	mg := &Migration{
		Version: "001",
		Up: func(tx *sql.Tx) error {
			if _, err := tx.Exec("CREATE TABLE rolled_back (id INTEGER)"); err != nil {
				return err
			}
			return wantErr
		},
		Down: func(*sql.Tx) error { return nil },
	}
	m.AddMigration(mg)

	if err := m.Up(0); !errors.Is(err, wantErr) {
		t.Fatalf("Up error = %v, want %v", err, wantErr)
	}
	if mg.done {
		t.Fatal("failed migration is marked done")
	}
	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM schema_migrations").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("schema_migrations rows = %d, want 0", count)
	}
	if _, err := db.Exec("SELECT * FROM rolled_back"); err == nil {
		t.Fatal("migration DDL was not rolled back")
	}
}

func TestUpCommitErrorRollsBackAndPreservesDoneState(t *testing.T) {
	db, m := newSQLiteMigrator(t)
	mg := &Migration{
		Version: "001",
		Up: func(tx *sql.Tx) error {
			// Force the runner's commit path to observe a closed transaction.
			return tx.Rollback()
		},
		Down: func(*sql.Tx) error { return nil },
	}
	m.AddMigration(mg)

	if err := m.Up(0); err == nil {
		t.Fatal("Up succeeded, want transaction error")
	}
	if mg.done {
		t.Fatal("commit-failed migration is marked done")
	}
	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM schema_migrations").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("schema_migrations rows = %d, want 0", count)
	}
}

func TestDownRollsBackMigrationErrorAndDoneState(t *testing.T) {
	db, m := newSQLiteMigrator(t)
	mg := &Migration{
		Version: "001",
		Up: func(tx *sql.Tx) error {
			_, err := tx.Exec("CREATE TABLE retained (id INTEGER)")
			return err
		},
		Down: func(tx *sql.Tx) error {
			if _, err := tx.Exec("DROP TABLE retained"); err != nil {
				return err
			}
			return errors.New("down failed")
		},
	}
	m.AddMigration(mg)
	if err := m.Up(0); err != nil {
		t.Fatal(err)
	}

	if err := m.Down(1); err == nil {
		t.Fatal("Down succeeded, want error")
	}
	if !mg.done {
		t.Fatal("failed rollback changed done state")
	}
	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM schema_migrations").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("schema_migrations rows = %d, want 1", count)
	}
	if _, err := db.Exec("SELECT * FROM retained"); err != nil {
		t.Fatalf("migration changes were not rolled back: %v", err)
	}
}

// TestDownStepCountsMigrationsNotBatches is the case the old test could not
// see, and the reason it could not: it applied its two migrations in two Up
// calls, so each batch held exactly one migration and "one batch" and "one
// migration" were the same number.
//
// Applied together, they are not. Down(1) used to take the latest *batch* —
// both of them — while the flag that reaches it says "Number of migrations".
// On a project whose schema went up in one `migrate up`, which is every
// project on its first deploy, asking to undo one migration dropped
// everything.
func TestDownStepCountsMigrationsNotBatches(t *testing.T) {
	db, m := newSQLiteMigrator(t)

	for _, version := range []string{"001", "002", "003"} {
		m.AddMigration(&Migration{
			Version: version,
			Up:      func(*sql.Tx) error { return nil },
			Down:    func(*sql.Tx) error { return nil },
		})
	}
	if _, err := Init(db, DriverSQLite); err != nil {
		t.Fatal(err)
	}

	// One batch, three migrations.
	if err := m.Up(0); err != nil {
		t.Fatal(err)
	}
	if got := countMigrations(t, db); got != 3 {
		t.Fatalf("applied = %d, want 3", got)
	}
	if got := countBatches(t, db); got != 1 {
		t.Fatalf("batches = %d, want 1 — the premise of this test", got)
	}

	if err := m.Down(1); err != nil {
		t.Fatal(err)
	}
	if got := countMigrations(t, db); got != 2 {
		t.Fatalf("after Down(1), applied = %d, want 2; a step is a migration, not a batch", got)
	}

	// And a step larger than one still stops where it was told to.
	if err := m.Down(1); err != nil {
		t.Fatal(err)
	}
	if got := countMigrations(t, db); got != 1 {
		t.Fatalf("after a second Down(1), applied = %d, want 1", got)
	}
}

// A bare Down takes the whole latest batch, which is the long-standing
// default and the one behaviour this change had to leave alone.
func TestDownWithNoStepTakesTheLatestBatch(t *testing.T) {
	db, m := newSQLiteMigrator(t)

	for _, version := range []string{"001", "002", "003"} {
		m.AddMigration(&Migration{
			Version: version,
			Up:      func(*sql.Tx) error { return nil },
			Down:    func(*sql.Tx) error { return nil },
		})
	}
	if _, err := Init(db, DriverSQLite); err != nil {
		t.Fatal(err)
	}

	// Two batches: one migration, then two.
	if err := m.Up(1); err != nil {
		t.Fatal(err)
	}
	if err := m.Up(0); err != nil {
		t.Fatal(err)
	}
	if got := countBatches(t, db); got != 2 {
		t.Fatalf("batches = %d, want 2", got)
	}

	if err := m.Down(0); err != nil {
		t.Fatal(err)
	}
	if got := countMigrations(t, db); got != 1 {
		t.Fatalf("after a bare Down, applied = %d, want 1 — the second batch held two", got)
	}
}

func TestFreshDropsEveryAppliedBatchAndReappliesAllMigrations(t *testing.T) {
	db, m := newSQLiteMigrator(t)
	upCount, downCount := 0, 0
	m.AddMigration(&Migration{
		Version: "001",
		Up: func(tx *sql.Tx) error {
			upCount++
			_, err := tx.Exec(`CREATE TABLE fresh_first (id INTEGER PRIMARY KEY)`)
			return err
		},
		Down: func(tx *sql.Tx) error {
			downCount++
			_, err := tx.Exec(`DROP TABLE fresh_first`)
			return err
		},
	})
	m.AddMigration(&Migration{
		Version: "002",
		Up: func(tx *sql.Tx) error {
			upCount++
			_, err := tx.Exec(`CREATE TABLE fresh_second (id INTEGER PRIMARY KEY)`)
			return err
		},
		Down: func(tx *sql.Tx) error {
			downCount++
			_, err := tx.Exec(`DROP TABLE fresh_second`)
			return err
		},
	})
	if err := m.Up(1); err != nil {
		t.Fatal(err)
	}
	if err := m.Up(1); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO fresh_first VALUES (1)`); err != nil {
		t.Fatal(err)
	}

	if err := m.Fresh(); err != nil {
		t.Fatalf("Fresh(): %v", err)
	}
	if upCount != 4 || downCount != 2 {
		t.Fatalf("migration calls after fresh: up=%d down=%d, want up=4 down=2", upCount, downCount)
	}
	var rows int
	if err := db.QueryRow(`SELECT COUNT(*) FROM fresh_first`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 0 {
		t.Fatalf("fresh_first rows = %d, want 0 after recreate", rows)
	}
	if !m.Migrations["001"].done || !m.Migrations["002"].done {
		t.Fatal("Fresh did not mark the complete migration set applied")
	}
	var applied int
	if err := db.QueryRow(`SELECT COUNT(*) FROM schema_migrations`).Scan(&applied); err != nil {
		t.Fatal(err)
	}
	if applied != 2 {
		t.Fatalf("applied migrations = %d, want 2", applied)
	}
}

func countMigrations(t *testing.T, db *sql.DB) int {
	t.Helper()
	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM schema_migrations").Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

func countBatches(t *testing.T, db *sql.DB) int {
	t.Helper()
	var count int
	if err := db.QueryRow("SELECT COUNT(DISTINCT batch) FROM schema_migrations").Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

// Registering one version twice registers it once.
//
// Migrations is a map and was always overwritten correctly; Versions is the
// ORDERED list the runner walks, and the version used to be appended to it
// unconditionally. So a second call ran that migration twice, and the second
// run met the table the first had just created:
//
//	Running migration 20261118160000
//	Finished running migration 20261118160000
//	Running migration 20261118160000
//	pq: relation "shifts" already exists
//
// Nothing caught it because every caller registered from init, which runs
// once per process. It appeared the moment a host started collecting
// migrations from compiled-in feature modules and calling AddMigration per
// composed application — which a test binary does several times.
func TestAddingOneVersionTwiceRegistersItOnce(t *testing.T) {
	m := &Migrator{Migrations: map[string]*Migration{}}

	first := &Migration{Version: "20260101000000"}
	second := &Migration{Version: "20260102000000"}

	m.AddMigration(first)
	m.AddMigration(second)
	m.AddMigration(first)

	if len(m.Versions) != 2 {
		t.Fatalf("Versions = %v, want two entries — the runner walks this list, so "+
			"a repeated version runs its migration twice", m.Versions)
	}
	if len(m.Migrations) != 2 {
		t.Errorf("Migrations holds %d, want 2", len(m.Migrations))
	}
	// And still sorted, which is what the insertion sort is for.
	if m.Versions[0] > m.Versions[1] {
		t.Errorf("Versions = %v, not in order", m.Versions)
	}
}

// Re-registering a version replaces what runs, rather than keeping the first
// registration.
//
// The map was always the authority, and this pins that: a host that composes
// an application twice gets the second composition's closures, which is what
// it asked for.
func TestReRegisteringAVersionReplacesIt(t *testing.T) {
	m := &Migrator{Migrations: map[string]*Migration{}}

	m.AddMigration(&Migration{Version: "20260101000000"})
	replacement := &Migration{Version: "20260101000000"}
	m.AddMigration(replacement)

	if m.Migrations["20260101000000"] != replacement {
		t.Error("the second registration did not replace the first")
	}
	if len(m.Versions) != 1 {
		t.Errorf("Versions = %v, want one entry", m.Versions)
	}
}

// Insertion order does not change the result, because the runner depends on
// Versions being sorted and a host hands modules over in whatever order its
// composition root lists them.
func TestVersionsAreSortedWhateverTheOrderOfRegistration(t *testing.T) {
	for _, order := range [][]string{
		{"3", "1", "2"},
		{"1", "2", "3"},
		{"2", "3", "1"},
		{"3", "2", "1"},
	} {
		m := &Migrator{Migrations: map[string]*Migration{}}
		for _, version := range order {
			m.AddMigration(&Migration{Version: version})
		}
		if got := strings.Join(m.Versions, ""); got != "123" {
			t.Errorf("registering %v gave %v", order, m.Versions)
		}
	}
}

// `migrate create` writes the v0.8 shape: the name once, in an Add call.
func TestCreateMigrationWritesAnAddCall(t *testing.T) {
	root := filepath.Join(t.TempDir(), "migrations")
	t.Setenv("MIGRATIONS_DIR", root)
	if err := CreateMigration("add_slug_to_posts"); err != nil {
		t.Fatal(err)
	}
	files, err := filepath.Glob(filepath.Join(root, "*_add_slug_to_posts.go"))
	if err != nil || len(files) != 1 {
		t.Fatalf("files %v, %v", files, err)
	}
	content, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	version, _, _ := strings.Cut(filepath.Base(files[0]), "_")
	if !strings.Contains(string(content), `var _ = migration.Add("`+version+`_add_slug_to_posts",`) {
		t.Fatalf("the migration is not registered with Add under its name:\n%s", content)
	}
	if strings.Contains(string(content), "AddMigration") || strings.Count(string(content), version) != 1 {
		t.Fatalf("the version is written more than once:\n%s", content)
	}
	if _, err := parser.ParseFile(token.NewFileSet(), files[0], content, parser.AllErrors); err != nil {
		t.Fatalf("generated migration is invalid Go: %v", err)
	}
}
