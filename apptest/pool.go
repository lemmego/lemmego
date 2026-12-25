package apptest

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"

	"lemmego.org/db/dbdriver"
	"lemmego.org/migration"
)

// Main runs a package's tests with its scratch databases migrated once and
// shared out, rather than migrated again for every test:
//
//	func TestMain(m *testing.M) { os.Exit(apptest.Main(m)) }
//
// Migrating is nearly all of what WithScratchDB costs. An application with
// sixty migrations spends over a second on them per test against MySQL,
// which writes every DDL statement through to disk, and a package of seventy
// tests spends most of its time rebuilding the same schema.
//
// Every test still has a database to itself, so nothing about isolation
// changes. On Postgres each test's database is a copy of a template migrated
// once, made with CREATE DATABASE … TEMPLATE. MySQL has no templates, so a
// database is handed to the next test once the last is done with it: every
// table emptied and the rows the migrations inserted put back.
//
// What a test can tell apart is small and worth knowing. On MySQL an
// AUTO_INCREMENT counter carries on from the previous test, since emptying a
// table does not reset it, so a test should not expect its first row to have
// id 1. And a test that changes the schema itself, beyond inserting rows,
// should use WithScratchDBNoMigrate, which is never shared.
//
// Without Main, WithScratchDB creates and migrates a database for every test
// as it always has. Main is what makes sharing safe: it is the one point at
// which every test in the package is known to be finished, so the shared
// databases are dropped there rather than left on the server.
func Main(m *testing.M) int {
	scratchPool.enable()
	code := m.Run()
	scratchPool.drain()
	return code
}

var scratchPool = &pool{}

// pool holds the migrated databases a package's tests share: one Postgres
// template, or idle MySQL databases waiting for their next test, for each
// server and set of migrations.
type pool struct {
	mu        sync.Mutex
	enabled   bool
	templates map[string]*template
	idle      map[string][]*reusable
}

// template is a Postgres database migrated once and copied for every test.
// Its mutex is held while it is first migrated, so tests running in parallel
// wait for one migration rather than each starting their own.
type template struct {
	mu      sync.Mutex
	scratch *scratchDB
}

// reusable is a MySQL database a test has finished with, and the rows its
// migrations inserted, which emptying it would otherwise lose.
type reusable struct {
	scratch *scratchDB
	tables  []string
	seeds   []tableRows
}

type tableRows struct {
	table   string
	columns []string
	rows    [][]any
}

func (p *pool) enable() {
	p.mu.Lock()
	p.enabled = true
	p.mu.Unlock()
}

func (p *pool) on() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.enabled
}

// poolKey names a server and the migrations registered: a database migrated
// with one set is not the database a test registering another expects.
func poolKey(driver, adminDSN string) string {
	sum := sha256.Sum256([]byte(strings.Join(migration.GetMigrator().Versions, ",")))
	return driver + "\x00" + adminDSN + "\x00" + hex.EncodeToString(sum[:8])
}

// sharedScratch gives the test a database from the pool, migrating one only
// when the pool has none to give.
func (a *App) sharedScratch(driver, adminDSN string) *scratchDB {
	a.t.Helper()
	key := poolKey(driver, adminDSN)
	if driver == migration.DriverPostgres {
		return a.copyOfTemplate(key, driver, adminDSN)
	}

	scratchPool.mu.Lock()
	var db *reusable
	if idle := scratchPool.idle[key]; len(idle) > 0 {
		db, scratchPool.idle[key] = idle[len(idle)-1], idle[:len(idle)-1]
	}
	scratchPool.mu.Unlock()

	if db == nil {
		scratch, err := createScratchFor(driver, adminDSN)
		if err != nil {
			a.t.Fatalf("apptest: %v", err)
		}
		// Dropped if migrating fails; once it is in the pool, Main drops it.
		migrated := false
		a.t.Cleanup(func() {
			if !migrated {
				unregisterScratch(scratch)
				_ = dropScratch(scratch)
			}
		})
		a.runMigrations(driver, scratchDSN(driver, adminDSN, scratch.name))
		db = &reusable{scratch: scratch}
		if err := db.snapshot(); err != nil {
			a.t.Fatalf("apptest: reading what the migrations inserted into %s: %v", scratch.name, err)
		}
		migrated = true
	}

	a.t.Cleanup(func() {
		if err := db.reset(); err != nil {
			// Not shared again: a database that could not be emptied would
			// hand the next test this one's rows.
			a.t.Logf("apptest: emptying %s for the next test failed, so it is dropped: %v", db.scratch.name, err)
			unregisterScratch(db.scratch)
			if err := dropScratch(db.scratch); err != nil {
				a.t.Logf("apptest: dropping %s: %v — drop it by hand", db.scratch.name, err)
			}
			return
		}
		scratchPool.mu.Lock()
		if scratchPool.idle == nil {
			scratchPool.idle = map[string][]*reusable{}
		}
		scratchPool.idle[key] = append(scratchPool.idle[key], db)
		scratchPool.mu.Unlock()
	})
	return db.scratch
}

// copyOfTemplate creates the test's database as a copy of the migrated
// template, migrating the template first if this is the first test to need
// it. The copy is dropped when the test ends, as any scratch database is.
func (a *App) copyOfTemplate(key, driver, adminDSN string) *scratchDB {
	a.t.Helper()
	scratchPool.mu.Lock()
	if scratchPool.templates == nil {
		scratchPool.templates = map[string]*template{}
	}
	tpl := scratchPool.templates[key]
	if tpl == nil {
		tpl = &template{}
		scratchPool.templates[key] = tpl
	}
	scratchPool.mu.Unlock()

	tpl.mu.Lock()
	if tpl.scratch == nil {
		scratch, err := createScratchFor(driver, adminDSN)
		if err != nil {
			tpl.mu.Unlock()
			a.t.Fatalf("apptest: %v", err)
		}
		// Unlocked and dropped if migrating fails, so the next test tries
		// again rather than waiting on a lock that is never released.
		migrated := false
		a.t.Cleanup(func() {
			if !migrated {
				unregisterScratch(scratch)
				_ = dropScratch(scratch)
				tpl.mu.Unlock()
			}
		})
		// The migrator's connection is closed before returning, which
		// matters: Postgres refuses to copy a database anybody is connected to.
		a.runMigrations(driver, scratchDSN(driver, adminDSN, scratch.name))
		tpl.scratch = scratch
		migrated = true
	}
	source := tpl.scratch
	tpl.mu.Unlock()

	scratch, err := cloneScratch(adminDSN, source.name)
	if err != nil {
		a.t.Fatalf("apptest: %v", err)
	}
	a.t.Cleanup(func() {
		unregisterScratch(scratch)
		if err := dropScratch(scratch); err != nil {
			a.t.Logf("apptest: dropping %s: %v — drop it by hand", scratch.name, err)
		}
	})
	return scratch
}

// cloneScratch creates a uniquely named copy of a Postgres template.
func cloneScratch(adminDSN, template string) (*scratchDB, error) {
	admin, err := sql.Open(dbdriver.Postgres, adminDSN)
	if err != nil {
		return nil, fmt.Errorf("opening the configured database server: %w", err)
	}
	defer admin.Close()
	name := scratchName()
	// Both identifiers are generated here, not supplied.
	if _, err := admin.Exec(`CREATE DATABASE ` + quoteIdent(migration.DriverPostgres, name) +
		` TEMPLATE ` + quoteIdent(migration.DriverPostgres, template)); err != nil {
		return nil, fmt.Errorf("copying %s into %s: %w", template, name, err)
	}
	scratch := &scratchDB{adminDSN: adminDSN, name: name, driver: migration.DriverPostgres}
	registerScratch(scratch)
	return scratch, nil
}

// snapshot records the database's tables and every row the migrations
// inserted, which reset puts back.
func (r *reusable) snapshot() error {
	db, err := sql.Open(migration.DriverMySQL, scratchDSN(migration.DriverMySQL, r.scratch.adminDSN, r.scratch.name))
	if err != nil {
		return err
	}
	defer db.Close()
	ctx := context.Background()

	tables, err := stringColumn(ctx, db, `SELECT table_name FROM information_schema.tables
		WHERE table_schema = DATABASE() AND table_type = 'BASE TABLE' ORDER BY table_name`)
	if err != nil {
		return err
	}
	r.tables = tables
	for _, table := range tables {
		// A generated column refuses a value, so it is left for MySQL to
		// compute again.
		columns, err := stringColumn(ctx, db, `SELECT column_name FROM information_schema.columns
			WHERE table_schema = DATABASE() AND table_name = ? AND extra NOT LIKE '%GENERATED%'
			ORDER BY ordinal_position`, table)
		if err != nil {
			return err
		}
		rows, err := readRows(ctx, db, table, columns)
		if err != nil {
			return err
		}
		if len(rows) > 0 {
			r.seeds = append(r.seeds, tableRows{table: table, columns: columns, rows: rows})
		}
	}
	return nil
}

// reset empties every table and puts back what the migrations inserted.
// Foreign keys are not checked meanwhile, on this connection only, so the
// order tables are emptied and filled in does not matter.
func (r *reusable) reset() error {
	db, err := sql.Open(migration.DriverMySQL, scratchDSN(migration.DriverMySQL, r.scratch.adminDSN, r.scratch.name))
	if err != nil {
		return err
	}
	defer db.Close()
	ctx := context.Background()
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()

	if _, err := conn.ExecContext(ctx, `SET FOREIGN_KEY_CHECKS = 0`); err != nil {
		return err
	}
	for _, table := range r.tables {
		// DELETE, not TRUNCATE: TRUNCATE is DDL, which is the cost this
		// exists to avoid, and an empty table deletes in no time.
		if _, err := conn.ExecContext(ctx, "DELETE FROM `"+table+"`"); err != nil {
			return fmt.Errorf("emptying %s: %w", table, err)
		}
	}
	for _, seed := range r.seeds {
		if err := insertRows(ctx, conn, seed); err != nil {
			return fmt.Errorf("restoring %s: %w", seed.table, err)
		}
	}
	_, err = conn.ExecContext(ctx, `SET FOREIGN_KEY_CHECKS = 1`)
	return err
}

func stringColumn(ctx context.Context, db *sql.DB, query string, args ...any) ([]string, error) {
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var value string
		if err := rows.Scan(&value); err != nil {
			return nil, err
		}
		out = append(out, value)
	}
	return out, rows.Err()
}

func readRows(ctx context.Context, db *sql.DB, table string, columns []string) ([][]any, error) {
	rows, err := db.QueryContext(ctx, "SELECT "+quotedColumns(columns)+" FROM `"+table+"`")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out [][]any
	for rows.Next() {
		values := make([]any, len(columns))
		targets := make([]any, len(columns))
		for i := range values {
			targets[i] = &values[i]
		}
		if err := rows.Scan(targets...); err != nil {
			return nil, err
		}
		out = append(out, values)
	}
	return out, rows.Err()
}

func insertRows(ctx context.Context, conn *sql.Conn, seed tableRows) error {
	placeholders := "(" + strings.TrimSuffix(strings.Repeat("?,", len(seed.columns)), ",") + ")"
	statement := "INSERT INTO `" + seed.table + "` (" + quotedColumns(seed.columns) + ") VALUES " + placeholders
	for _, row := range seed.rows {
		if _, err := conn.ExecContext(ctx, statement, row...); err != nil {
			return err
		}
	}
	return nil
}

func quotedColumns(columns []string) string {
	quoted := make([]string, len(columns))
	for i, column := range columns {
		quoted[i] = "`" + strings.ReplaceAll(column, "`", "``") + "`"
	}
	return strings.Join(quoted, ", ")
}

// drain drops every database the pool holds. Main calls it once every test
// has finished.
func (p *pool) drain() {
	p.mu.Lock()
	var all []*scratchDB
	for _, tpl := range p.templates {
		if tpl.scratch != nil {
			all = append(all, tpl.scratch)
		}
	}
	for _, idle := range p.idle {
		for _, db := range idle {
			all = append(all, db.scratch)
		}
	}
	p.templates, p.idle = nil, nil
	p.mu.Unlock()

	for _, scratch := range all {
		unregisterScratch(scratch)
		if err := dropScratch(scratch); err != nil {
			fmt.Fprintf(os.Stderr, "apptest: dropping %s: %v — drop it by hand\n", scratch.name, err)
		}
	}
}
