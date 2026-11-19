package store_test

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	_ "github.com/lib/pq"

	"github.com/lemmego/orm"

	"github.com/lemmego/modules"
	"github.com/lemmego/modules/store"
)

// A deliberately non-default schema throughout, because a test that uses the
// defaults proves the defaults and not the configuration — and the
// configuration is what makes this module usable by an application whose
// tables are already named something else.
func schema() store.SchemaConfig {
	return store.SchemaConfig{
		Config: store.Config{
			ModulesTable: "modtest_features",
			TermsTable:   "modtest_vocabulary",
			ScopeColumn:  "workspace_id",
		},
	}
}

func connect(t *testing.T, dsn string) *orm.DB {
	t.Helper()
	sqlDB, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatalf("opening postgres: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	return orm.Open(sqlDB, orm.Postgres())
}

// open builds the schema fresh and hands back a handle plus the store.
func open(t *testing.T) (*orm.DB, *store.Store) {
	t.Helper()

	dsn := os.Getenv("MODULES_POSTGRES_DSN")
	if dsn == "" {
		t.Fatal("MODULES_POSTGRES_DSN is not set.\n\n" +
			"This suite exercises the DDL this package ships — two CHECK constraints " +
			"with a regular expression, a partial index and composite primary keys — " +
			"and it is the only thing that runs it. Skipping would leave that schema " +
			"untested, and a skip and a pass share an exit code.")
	}

	db := connect(t, dsn)

	ctx := context.Background()
	drop := store.DropStatements(schema())
	for _, statement := range drop {
		if _, err := db.SQLDB().ExecContext(ctx, statement); err != nil {
			t.Fatalf("clearing: %v", err)
		}
	}
	for _, statement := range store.SchemaStatements(schema()) {
		if _, err := db.SQLDB().ExecContext(ctx, statement); err != nil {
			t.Fatalf("creating the schema: %v\n\nstatement:\n%s", err, statement)
		}
	}
	t.Cleanup(func() {
		for _, statement := range drop {
			_, _ = db.SQLDB().ExecContext(context.Background(), statement)
		}
	})

	return db, store.New(schema().Config)
}

// in runs fn inside a transaction bound to a scope, which is how every
// method here is meant to be called.
func in(t *testing.T, db *orm.DB, scope string, fn func(*orm.Tx)) {
	t.Helper()
	if err := db.TenantTx(context.Background(), scope, func(tx *orm.Tx) error {
		fn(tx)
		return nil
	}); err != nil {
		t.Fatalf("in scope %s: %v", scope, err)
	}
}

// inFailing runs fn in a scoped transaction and always rolls back, for a
// case that deliberately provokes a database error.
//
// PostgreSQL aborts the entire transaction on the first failed statement, so
// any later assertion in the same one fails with "could not complete
// operation in a failed transaction" — for the wrong reason — and so does
// the commit.
func inFailing(t *testing.T, db *orm.DB, scope string, fn func(*orm.Tx)) {
	t.Helper()
	deliberate := errors.New("rolling back deliberately")
	err := db.TenantTx(context.Background(), scope, func(tx *orm.Tx) error {
		fn(tx)
		return deliberate
	})
	if err != nil && !errors.Is(err, deliberate) {
		t.Fatalf("in scope %s: %v", scope, err)
	}
}

func ctx() context.Context { return context.Background() }

func TestEnablementRoundTrips(t *testing.T) {
	db, s := open(t)

	in(t, db, "acme", func(tx *orm.Tx) {
		for _, name := range []string{"scheduling", "payroll"} {
			if err := s.SetEnabled(ctx(), tx, name, true); err != nil {
				t.Fatal(err)
			}
		}
		if err := s.SetEnabled(ctx(), tx, "rounds", false); err != nil {
			t.Fatal(err)
		}

		enabled, err := s.EnabledOf(ctx(), tx)
		if err != nil {
			t.Fatal(err)
		}
		if want := []string{"payroll", "scheduling"}; !slices.Equal(enabled, want) {
			t.Errorf("enabled = %v, want %v", enabled, want)
		}

		// Rows is every record, enabled or not, which is what a picker needs
		// and what EnabledOf deliberately does not answer.
		rows, err := s.Rows(ctx(), tx)
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) != 3 {
			t.Errorf("Rows returned %d, want 3 — a disabled row must survive", len(rows))
		}
	})
}

// An upsert rather than an update: enabling something a tenant has never
// been offered is the normal case the first time a module ships.
func TestEnablingSomethingWithNoRowCreatesOne(t *testing.T) {
	db, s := open(t)

	in(t, db, "acme", func(tx *orm.Tx) {
		if err := s.SetEnabled(ctx(), tx, "brand_new", true); err != nil {
			t.Fatalf("enabling a module with no existing row: %v", err)
		}
		enabled, err := s.EnabledOf(ctx(), tx)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(enabled, "brand_new") {
			t.Errorf("enabled = %v, want it to hold brand_new", enabled)
		}
	})

	// And switching it back off updates rather than duplicating, which the
	// composite primary key is what guarantees.
	in(t, db, "acme", func(tx *orm.Tx) {
		if err := s.SetEnabled(ctx(), tx, "brand_new", false); err != nil {
			t.Fatal(err)
		}
		rows, err := s.Rows(ctx(), tx)
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) != 1 {
			t.Fatalf("Rows returned %d, want 1 — the upsert inserted a second row", len(rows))
		}
		if rows[0].Enabled {
			t.Error("the module is still enabled")
		}
	})
}

// The property the whole store exists for: there is no spelling of these
// calls that reaches another tenant's row.
func TestOneTenantCannotSeeAnothers(t *testing.T) {
	db, s := open(t)

	in(t, db, "acme", func(tx *orm.Tx) {
		if err := s.SetEnabled(ctx(), tx, "scheduling", true); err != nil {
			t.Fatal(err)
		}
	})
	in(t, db, "globex", func(tx *orm.Tx) {
		if err := s.SetEnabled(ctx(), tx, "payroll", true); err != nil {
			t.Fatal(err)
		}
	})

	for scope, want := range map[string][]string{
		"acme":   {"scheduling"},
		"globex": {"payroll"},
	} {
		in(t, db, scope, func(tx *orm.Tx) {
			enabled, err := s.EnabledOf(ctx(), tx)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(enabled, want) {
				t.Errorf("%s sees %v, want %v", scope, enabled, want)
			}
		})
	}
}

// An unbound transaction reads nothing and writes nothing, rather than
// defaulting to an empty scope — which would be one shared row for every
// tenant that forgot to bind.
func TestAnUnboundTransactionIsRefused(t *testing.T) {
	db, s := open(t)

	if err := db.Transaction(ctx(), func(tx *orm.Tx) error {
		if _, err := s.EnabledOf(ctx(), tx); !errors.Is(err, store.ErrNoScope) {
			t.Errorf("EnabledOf on an unbound transaction = %v, want ErrNoScope", err)
		}
		if err := s.SetEnabled(ctx(), tx, "scheduling", true); !errors.Is(err, store.ErrNoScope) {
			t.Errorf("SetEnabled on an unbound transaction = %v, want ErrNoScope", err)
		}
		if _, err := s.Terms(ctx(), tx); !errors.Is(err, store.ErrNoScope) {
			t.Errorf("Terms on an unbound transaction = %v, want ErrNoScope", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// The CHECK is the registry's own rule applied in the database, because a
// row written by a provisioning script or a psql session never loads the
// registry — and the symptom would be a tenant whose settings screen lists a
// feature the build does not have.
func TestTheDatabaseRefusesAMalformedModuleName(t *testing.T) {
	db, s := open(t)

	for _, name := range []string{"Scheduling", "pay-periods", "a.b", "1a", ""} {
		inFailing(t, db, "acme", func(tx *orm.Tx) {
			err := s.SetEnabled(ctx(), tx, name, true)
			if err == nil {
				t.Errorf("the database accepted the module name %q", name)
				return
			}
			if !strings.Contains(err.Error(), "module_shape") {
				t.Errorf("%q was refused by something other than the shape check: %v", name, err)
			}
		})
	}
}

func TestSettingsRoundTripAndDefaultToAnEmptyDocument(t *testing.T) {
	db, s := open(t)

	in(t, db, "acme", func(tx *orm.Tx) {
		// A module nobody has mentioned has no settings, and that is an
		// answer rather than an error.
		settings, err := s.Settings(ctx(), tx, "never_mentioned")
		if err != nil {
			t.Fatalf("reading settings for an unmentioned module: %v", err)
		}
		if string(settings) != "{}" {
			t.Errorf("settings = %s, want {}", settings)
		}

		if err := s.SetSettings(ctx(), tx, "scheduling", []byte(`{"week_starts":"monday"}`)); err != nil {
			t.Fatal(err)
		}
		settings, err = s.Settings(ctx(), tx, "scheduling")
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(settings), "monday") {
			t.Errorf("settings = %s, want the stored document", settings)
		}

		// Writing settings must not switch a module on: configuring
		// something and buying it are different acts.
		rows, err := s.Rows(ctx(), tx)
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range rows {
			if row.Module == "scheduling" && row.Enabled {
				t.Error("writing settings enabled the module")
			}
		}
	})
}

// And the reverse: switching a module on must not discard the settings it
// already had, which an upsert naming the settings column would do.
func TestEnablingDoesNotDiscardSettings(t *testing.T) {
	db, s := open(t)

	in(t, db, "acme", func(tx *orm.Tx) {
		if err := s.SetSettings(ctx(), tx, "scheduling", []byte(`{"week_starts":"monday"}`)); err != nil {
			t.Fatal(err)
		}
		if err := s.SetEnabled(ctx(), tx, "scheduling", true); err != nil {
			t.Fatal(err)
		}
		settings, err := s.Settings(ctx(), tx, "scheduling")
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(settings), "monday") {
			t.Errorf("settings = %s after enabling; the write discarded them", settings)
		}
	})
}

func TestTermOverridesRoundTripAndLayer(t *testing.T) {
	db, s := open(t)

	defaults := []modules.Term{
		{Key: "worker", Singular: "Worker", Plural: "Workers"},
		{Key: "site", Singular: "Site", Plural: "Sites"},
	}

	in(t, db, "acme", func(tx *orm.Tx) {
		if err := s.SetTerm(ctx(), tx, modules.Term{
			Key: "worker", Singular: "Guard", Plural: "Guards"}); err != nil {
			t.Fatal(err)
		}
		overrides, err := s.Terms(ctx(), tx)
		if err != nil {
			t.Fatal(err)
		}
		merged := modules.TermsByKey(modules.MergeTerms(defaults, overrides))
		if merged["worker"].Singular != "Guard" {
			t.Errorf("worker = %+v, want the override", merged["worker"])
		}
		if merged["site"].Singular != "Site" {
			t.Errorf("site = %+v, want the default", merged["site"])
		}
	})

	// Clearing restores the module's default rather than freezing today's
	// value, so a module that renames a thing is seen by a tenant that reset.
	in(t, db, "acme", func(tx *orm.Tx) {
		if err := s.ClearTerm(ctx(), tx, "worker"); err != nil {
			t.Fatal(err)
		}
		overrides, err := s.Terms(ctx(), tx)
		if err != nil {
			t.Fatal(err)
		}
		if len(overrides) != 0 {
			t.Fatalf("overrides = %v after clearing, want none", overrides)
		}
		merged := modules.TermsByKey(modules.MergeTerms(defaults, overrides))
		if merged["worker"].Singular != "Worker" {
			t.Errorf("worker = %+v after clearing, want the default", merged["worker"])
		}
	})
}

// Validated in Go before the statement runs, AND refused by the database if
// something writes around this package.
func TestABlankLabelIsRefusedTwice(t *testing.T) {
	db, s := open(t)

	in(t, db, "acme", func(tx *orm.Tx) {
		if err := s.SetTerm(ctx(), tx, modules.Term{
			Key: "worker", Singular: "  ", Plural: "Guards"}); err == nil {
			t.Error("a term with a blank singular was accepted by the store")
		}
		if err := s.SetTerm(ctx(), tx, modules.Term{
			Key: "Worker", Singular: "Guard", Plural: "Guards"}); err == nil {
			t.Error("a term with an uppercase key was accepted by the store")
		}
	})

	// The database's own half, reached by bypassing the Go validation.
	for _, statement := range []struct {
		name string
		sql  string
		args []any
	}{
		{"blank label", `INSERT INTO modtest_vocabulary (workspace_id, term_key, singular, plural)
			VALUES ($1, 'worker', '   ', 'Guards')`, []any{"acme"}},
		{"bad key", `INSERT INTO modtest_vocabulary (workspace_id, term_key, singular, plural)
			VALUES ($1, 'Worker', 'Guard', 'Guards')`, []any{"acme"}},
	} {
		inFailing(t, db, "acme", func(tx *orm.Tx) {
			if _, err := tx.Exec(ctx(), statement.sql, statement.args...); err == nil {
				t.Errorf("the database accepted a term with a %s", statement.name)
			}
		})
	}
}

// Provision takes the scope explicitly because there is no bound handle yet:
// it runs in the transaction that is creating the tenant.
func TestProvisionWritesAStartingSet(t *testing.T) {
	db, s := open(t)

	sqlTx, err := db.SQLDB().BeginTx(ctx(), nil)
	if err != nil {
		t.Fatal(err)
	}
	// *sql.Tx satisfies Execer with no adapter, which is what the type alias
	// is for — a defined interface type here would need a wrapper at this
	// call site.
	if err := s.Provision(ctx(), sqlTx, "newco", []string{"scheduling", "payroll"}); err != nil {
		t.Fatal(err)
	}
	if err := sqlTx.Commit(); err != nil {
		t.Fatal(err)
	}

	in(t, db, "newco", func(tx *orm.Tx) {
		enabled, err := s.EnabledOf(ctx(), tx)
		if err != nil {
			t.Fatal(err)
		}
		if want := []string{"payroll", "scheduling"}; !slices.Equal(enabled, want) {
			t.Errorf("provisioned = %v, want %v", enabled, want)
		}
	})
}

func TestMigratedReportsTheTable(t *testing.T) {
	db, s := open(t)

	migrated, err := s.Migrated(ctx(), db)
	if err != nil {
		t.Fatal(err)
	}
	if !migrated {
		t.Error("Migrated says no with the schema in place")
	}

	// And says no with the table gone, rather than reporting an error — so a
	// provider can warn and boot, which is what lets the command that runs
	// the migrations start at all.
	absent := store.New(store.Config{ModulesTable: "modtest_definitely_not_here"})
	migrated, err = absent.Migrated(ctx(), db)
	if err != nil {
		t.Fatal(err)
	}
	if migrated {
		t.Error("Migrated says yes for a table that does not exist")
	}
}
