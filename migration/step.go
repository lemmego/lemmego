package migration

import (
	"database/sql"
	"errors"
	"fmt"
	"runtime"
	"strings"
)

// Step is one direction of a migration: what Up runs, or what Down runs. A
// schema from Create, Alter or Drop is a step, and so are SQL, SQLFor, Steps
// and Func:
//
//	var _ = migration.Add("20261225000000_create_posts",
//		migration.Create("posts", func(t *migration.Table) {
//			t.ID()
//			t.ForeignID("user_id").Constrained().CascadeOnDelete()
//			t.String("title", 255)
//			t.Timestamps()
//		}),
//		migration.Drop("posts"),
//	)
//
// It is an interface rather than a function type so that a *Schema — which
// existing migrations build and call Build on — is one as it stands.
type Step interface {
	Apply(tx *sql.Tx) error
}

// Func is a step written as a function, for work no other step expresses:
// moving data, or DDL that depends on what is already there.
type Func func(tx *sql.Tx) error

// Apply runs the function.
func (f Func) Apply(tx *sql.Tx) error { return f(tx) }

// SQL is a step that executes each statement in turn. One statement per
// argument: MySQL's driver refuses several in one Exec unless the DSN opts
// into multiStatements, so they are never joined.
func SQL(statements ...string) Step {
	if len(statements) == 0 {
		panic("migration: SQL needs at least one statement")
	}
	return sqlStep(statements)
}

type sqlStep []string

func (s sqlStep) Apply(tx *sql.Tx) error { return execStatements(tx, s) }

// SQLFor is a step whose statements depend on the database being migrated.
// fn is called when the step runs, with that database's dialect — "sqlite",
// "mysql" (MySQL and MariaDB) or "postgres" — and its statements are
// executed in turn. A function a module ships for its table fits as it is:
//
//	migration.SQLFor(auth.RememberTokensTable)
//
// Returning no statements fails the step naming the dialect, so a module
// that ships no schema for a database says so instead of migrating nothing.
func SQLFor[D ~string](fn func(dialect D) []string) Step {
	if fn == nil {
		panic("migration: SQLFor needs a function")
	}
	return Func(func(tx *sql.Tx) error {
		dialect := determineDialect()
		statements := fn(D(dialect))
		if len(statements) == 0 {
			return fmt.Errorf("migration: no SQL for dialect %q", dialect)
		}
		return execStatements(tx, statements)
	})
}

// Steps runs several steps in order, as one: an Up that creates two tables,
// or a Down that drops them.
func Steps(steps ...Step) Step {
	for i, step := range steps {
		if step == nil {
			panic(fmt.Sprintf("migration: Steps was given a nil step at position %d", i))
		}
	}
	return Func(func(tx *sql.Tx) error {
		for _, step := range steps {
			if err := step.Apply(tx); err != nil {
				return err
			}
		}
		return nil
	})
}

// Apply renders the schema for the database being migrated — or the one its
// dialect was pinned to with CreateFor, AlterFor or DropFor — and executes
// its statements in turn. Each call renders afresh, so one registered
// migration applied to a SQLite database and then a Postgres one gets each
// its own DDL. A schema the database would refuse is an error here, where
// Build panics.
func (s *Schema) Apply(tx *sql.Tx) error {
	dialect := s.dialect
	if !s.pinned {
		dialect = determineDialect()
	}
	run := &Schema{dialect: dialect, pinned: true, tableName: s.tableName, operation: s.operation, define: s.define}
	statements, err := run.render()
	if err != nil {
		return err
	}
	return execStatements(tx, statements)
}

// render is Statements with the builder's panics — an invalid schema, an
// alteration SQLite cannot make — returned as errors. A runtime error is a
// bug in the callback, and keeps its stack.
func (s *Schema) render() (statements []string, err error) {
	defer func() {
		r := recover()
		if r == nil {
			return
		}
		if _, ok := r.(runtime.Error); ok {
			panic(r)
		}
		if e, ok := r.(error); ok {
			err = e
			return
		}
		err = fmt.Errorf("%v", r)
	}()
	if err := s.Validate(); err != nil {
		return nil, err
	}
	return s.Statements(), nil
}

func execStatements(tx *sql.Tx, statements []string) error {
	for _, statement := range statements {
		if strings.TrimSpace(statement) == "" {
			continue
		}
		if _, err := tx.Exec(statement); err != nil {
			return fmt.Errorf("%w\n\tin: %s", err, statement)
		}
	}
	return nil
}

// splitName reads a migration's name: a version — the digits
// schema_migrations records — an underscore, and a description of letters,
// digits and underscores. By hand rather than with a regular expression,
// because it runs once per migration at init.
func splitName(name string) (version string, ok bool) {
	digits := 0
	for digits < len(name) && name[digits] >= '0' && name[digits] <= '9' {
		digits++
	}
	if digits == 0 || digits+1 >= len(name) || name[digits] != '_' {
		return "", false
	}
	for i := digits + 1; i < len(name); i++ {
		c := name[i]
		if !(c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z') {
			return "", false
		}
	}
	return name[:digits], true
}

// Add registers a migration under name, whose leading digits are its version:
// "20261225000000_create_posts" is version 20261225000000, which is what
// schema_migrations records — so a migration registered with AddMigration
// under that version and rewritten with Add is recognised as applied. up runs
// on migrate up, down on migrate down; a nil down makes the migration one
// that cannot be reverted.
//
// Call it from a package-level var, so the migrations package registers its
// migrations by being imported:
//
//	var _ = migration.Add("20261225000000_create_posts", up, down)
//
// Registering renders nothing and touches no database: a schema step runs
// its table callback when a migration run applies it. A malformed name, a nil
// up, or a version another name already holds panics, at init, naming both.
func Add(name string, up, down Step) *Migration {
	mg := newMigration(name, up, down)
	if err := migrator.addNamed("", mg); err != nil {
		panic(err)
	}
	return mg
}

// AddIn is Add for a named migration set, as AddMigrationIn is to
// AddMigration: `migrate --path billing` runs only that set.
func AddIn(pathName, name string, up, down Step) *Migration {
	normalized, err := normalizeMigrationPath(pathName)
	if err != nil {
		panic(err)
	}
	mg := newMigration(name, up, down)
	if err := migrator.addNamed(normalized, mg); err != nil {
		panic(err)
	}
	return mg
}

func newMigration(name string, up, down Step) *Migration {
	version, ok := splitName(name)
	if !ok {
		panic(fmt.Sprintf("migration: name %q must be a version and a description, "+
			"as in \"20261225000000_create_posts\"", name))
	}
	if up == nil {
		panic(fmt.Sprintf("migration: %s has no up step", name))
	}
	mg := &Migration{Version: version, Name: name, Up: up.Apply}
	if down != nil {
		mg.Down = down.Apply
	} else {
		mg.Down = func(*sql.Tx) error {
			return fmt.Errorf("migration: %s cannot be reverted: it was added without a down step", name)
		}
	}
	return mg
}

// errDuplicateVersion is what two migrations claiming one version are.
var errDuplicateVersion = errors.New("migration: two migrations share a version")

// addNamed registers a migration Add built. The same name again replaces it,
// so a host composing its application twice in one process registers once;
// another migration under the same version is refused, because only the
// version is recorded and the second would never run where the first had.
func (m *Migrator) addNamed(pathName string, mg *Migration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if existing := m.Migrations[mg.Version]; existing != nil {
		if existing.Name != mg.Name {
			was := existing.Name
			if was == "" {
				was = "a migration registered with AddMigration"
			}
			return fmt.Errorf("%w: %s and %s are both version %s; give one of them a new version",
				errDuplicateVersion, was, mg.Name, mg.Version)
		}
		if existing.path != pathName {
			return fmt.Errorf("migration: version %q is already registered in path %q", mg.Version, existing.path)
		}
	}
	mg.path = pathName
	m.addMigrationLocked(mg)
	return nil
}

// label is how output names a migration: its full name when it has one.
func (mg *Migration) label() string {
	if mg.Name != "" {
		return mg.Name
	}
	return mg.Version
}
