// Package store reads and writes which modules a tenant has, and the
// vocabulary it has chosen.
//
// # Every method takes the request's transaction, and the scope comes off it
//
// Not a database handle, and not a scope parameter. The scope is resolved
// from the handle — Config.ScopeOf, which by default reads the tenant the
// ORM transaction is bound to — so there is no spelling of any of these
// calls that could name a scope other than the one the caller is in.
//
// # Table and column names come from Config and nowhere else
//
// They are interpolated into the statements once, in New, because a
// placeholder cannot carry an identifier in any SQL dialect. Nothing from a
// request ever reaches that interpolation: the values are an application's
// own schema, fixed at boot. Everything that varies per call — the scope, a
// module name, a term key — is bound.
//
// # Enablement and vocabulary are one store
//
// They are two tables and could be two packages, and they are not, because
// they are read together on every request, invalidated by the same cache
// tag, and scoped by the same rule. A second package would duplicate the
// scope resolution, which is the one piece of this that must not have two
// copies.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/lemmego/orm"

	"github.com/lemmego/modules"
)

// Defaults for Config. An application whose schema already spells these
// differently configures them rather than migrating.
const (
	DefaultModulesTable = "tenant_modules"
	DefaultTermsTable   = "tenant_terms"
	DefaultScopeColumn  = "tenant_id"
)

// ErrNoScope means ScopeOf could not answer, so nothing can be read or
// written. It is an error rather than an empty scope deliberately: an empty
// scope is a legitimate value for a single-tenant application, so treating
// "I could not tell" as "" would hand one application's answer to another's
// question.
var ErrNoScope = errors.New("modules/store: the transaction names no scope")

// ScopeFromTenant reads the scope from the tenant the ORM transaction is
// bound to. The default, and the only one that is safe by omission: a store
// that answered "" for every transaction would share one tenant's modules
// with all of them, and every test would pass.
func ScopeFromTenant(tx *orm.Tx) (string, error) {
	value, bound := tx.TenantValue()
	if !bound {
		return "", ErrNoScope
	}
	switch scope := value.(type) {
	case string:
		if scope == "" {
			return "", ErrNoScope
		}
		return scope, nil
	case fmt.Stringer:
		return scope.String(), nil
	}
	return fmt.Sprint(value), nil
}

// Unscoped answers the same scope for every transaction, for an application
// that has one.
func Unscoped(scope string) func(*orm.Tx) (string, error) {
	return func(*orm.Tx) (string, error) { return scope, nil }
}

// Config is the schema this store reads.
type Config struct {
	// ModulesTable holds one row per tenant per module; TermsTable one row
	// per tenant per overridden term.
	ModulesTable string
	TermsTable   string

	// ScopeColumn is the tenant key in both tables.
	ScopeColumn string

	// ScopeOf resolves the scope from a transaction. Defaults to
	// ScopeFromTenant.
	ScopeOf func(*orm.Tx) (string, error)
}

// WithDefaults fills the blanks.
func (c Config) WithDefaults() Config {
	if c.ModulesTable == "" {
		c.ModulesTable = DefaultModulesTable
	}
	if c.TermsTable == "" {
		c.TermsTable = DefaultTermsTable
	}
	if c.ScopeColumn == "" {
		c.ScopeColumn = DefaultScopeColumn
	}
	if c.ScopeOf == nil {
		c.ScopeOf = ScopeFromTenant
	}
	return c
}

// Store is the configured statements.
type Store struct {
	cfg Config

	enabled     string
	rows        string
	setEnabled  string
	settings    string
	setSettings string
	provision   string
	terms       string
	setTerm     string
	deleteTerm  string
}

// New builds every statement once from cfg.
func New(cfg Config) *Store {
	cfg = cfg.WithDefaults()
	s := &Store{cfg: cfg}

	scope, mods, terms := cfg.ScopeColumn, cfg.ModulesTable, cfg.TermsTable

	s.enabled = `
		SELECT module, enabled FROM ` + mods + `
		 WHERE ` + scope + ` = $1 AND enabled
		 ORDER BY module`

	s.rows = `
		SELECT module, enabled FROM ` + mods + `
		 WHERE ` + scope + ` = $1
		 ORDER BY module`

	s.setEnabled = `
		INSERT INTO ` + mods + ` (` + scope + `, module, enabled)
		VALUES ($1, $2, $3)
		ON CONFLICT (` + scope + `, module) DO UPDATE
		   SET enabled = excluded.enabled, updated_at = now()`

	s.settings = `
		SELECT settings FROM ` + mods + `
		 WHERE ` + scope + ` = $1 AND module = $2`

	s.setSettings = `
		INSERT INTO ` + mods + ` (` + scope + `, module, enabled, settings)
		VALUES ($1, $2, false, $3)
		ON CONFLICT (` + scope + `, module) DO UPDATE
		   SET settings = excluded.settings, updated_at = now()`

	// Provision takes the scope as a parameter rather than off a handle, so
	// it is the one statement here that is not scope-resolved.
	s.provision = `
		INSERT INTO ` + mods + ` (` + scope + `, module, enabled)
		VALUES ($1, $2, true)
		ON CONFLICT (` + scope + `, module) DO UPDATE SET enabled = true`

	s.terms = `
		SELECT term_key, singular, plural FROM ` + terms + `
		 WHERE ` + scope + ` = $1
		 ORDER BY term_key`

	s.setTerm = `
		INSERT INTO ` + terms + ` (` + scope + `, term_key, singular, plural)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (` + scope + `, term_key) DO UPDATE
		   SET singular = excluded.singular, plural = excluded.plural, updated_at = now()`

	s.deleteTerm = `
		DELETE FROM ` + terms + `
		 WHERE ` + scope + ` = $1 AND term_key = $2`

	return s
}

// Config returns the resolved configuration, for a migration that wants the
// same table names this store reads.
func (s *Store) Config() Config { return s.cfg }

func (s *Store) scope(tx *orm.Tx) (string, error) {
	scope, err := s.cfg.ScopeOf(tx)
	if err != nil {
		return "", err
	}
	return scope, nil
}

// Row is one tenant's record for one module.
type Row struct {
	Module  string `db:"module"`
	Enabled bool   `db:"enabled"`
}

// EnabledOf is the names this tenant has switched on, as the DATABASE holds
// them.
//
// Core modules are deliberately not added here. They are unioned in by
// modules.Union, so "core is always on" lives in exactly one place — and so
// this function answers what the table says rather than what the rule says,
// which is what makes the two separable in a test.
func (s *Store) EnabledOf(ctx context.Context, tx *orm.Tx) ([]string, error) {
	scope, err := s.scope(tx)
	if err != nil {
		return nil, err
	}
	rows, err := tx.Raw[Row](s.enabled, scope).All(ctx)
	if err != nil {
		return nil, s.wrap("reading enabled modules", err)
	}
	names := make([]string, 0, len(rows))
	for _, row := range rows {
		names = append(names, row.Module)
	}
	return names, nil
}

// Rows is every record this tenant has, enabled or not, for a picker.
func (s *Store) Rows(ctx context.Context, tx *orm.Tx) ([]Row, error) {
	scope, err := s.scope(tx)
	if err != nil {
		return nil, err
	}
	rows, err := tx.Raw[Row](s.rows, scope).All(ctx)
	if err != nil {
		return nil, s.wrap("reading module rows", err)
	}
	return rows, nil
}

// SetEnabled switches a module on or off, creating the record if this tenant
// has never had one.
//
// An upsert rather than an update, because a tenant created before a module
// existed has no row for it — and "enable something nobody has ever
// mentioned" is the normal case the first time a module ships.
//
// It enforces none of the registry's rules: Registry.CanEnable and
// CanDisable are the policy, and they are separate because they need the
// tenant's whole set and this needs a transaction. A caller that writes
// without asking gets what it asked for, which is the right behaviour for a
// provisioning script and the wrong one for a settings screen.
func (s *Store) SetEnabled(ctx context.Context, tx *orm.Tx, name string, enabled bool) error {
	scope, err := s.scope(tx)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, s.setEnabled, scope, name, enabled); err != nil {
		return s.wrap("setting "+name, err)
	}
	return nil
}

// Settings reads one module's settings document.
func (s *Store) Settings(ctx context.Context, tx *orm.Tx, name string) ([]byte, error) {
	scope, err := s.scope(tx)
	if err != nil {
		return nil, err
	}
	type settingsRow struct {
		Settings []byte `db:"settings"`
	}
	row, err := tx.Raw[settingsRow](s.settings, scope, name).First(ctx)
	if errors.Is(err, orm.ErrNotFound) {
		// No row is no settings, not an error: a tenant that has never been
		// offered a module has nothing to say about it.
		return []byte("{}"), nil
	}
	if err != nil {
		return nil, s.wrap("reading "+name+" settings", err)
	}
	if len(row.Settings) == 0 {
		return []byte("{}"), nil
	}
	return row.Settings, nil
}

// SetSettings writes one module's settings document, leaving enablement
// alone.
func (s *Store) SetSettings(ctx context.Context, tx *orm.Tx, name string, settings []byte) error {
	scope, err := s.scope(tx)
	if err != nil {
		return err
	}
	if len(settings) == 0 {
		settings = []byte("{}")
	}
	if _, err := tx.Exec(ctx, s.setSettings, scope, name, settings); err != nil {
		return s.wrap("setting "+name+" settings", err)
	}
	return nil
}

// Terms is this tenant's overrides, as the database holds them. Layer them
// over the registry's defaults with modules.MergeTerms.
func (s *Store) Terms(ctx context.Context, tx *orm.Tx) ([]modules.Term, error) {
	scope, err := s.scope(tx)
	if err != nil {
		return nil, err
	}
	type termRow struct {
		Key      string `db:"term_key"`
		Singular string `db:"singular"`
		Plural   string `db:"plural"`
	}
	rows, err := tx.Raw[termRow](s.terms, scope).All(ctx)
	if err != nil {
		return nil, s.wrap("reading term overrides", err)
	}
	terms := make([]modules.Term, 0, len(rows))
	for _, row := range rows {
		terms = append(terms, modules.Term{Key: row.Key, Singular: row.Singular, Plural: row.Plural})
	}
	return terms, nil
}

// SetTerm overrides one term for this tenant.
func (s *Store) SetTerm(ctx context.Context, tx *orm.Tx, term modules.Term) error {
	if err := term.Validate(); err != nil {
		return err
	}
	scope, err := s.scope(tx)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, s.setTerm, scope, term.Key, term.Singular, term.Plural); err != nil {
		return s.wrap("setting term "+term.Key, err)
	}
	return nil
}

// ClearTerm removes one override, so the module's default applies again.
//
// A delete rather than a write of the default value, because the default is
// the module's to change: a tenant that reset "guard" to "guard" and then
// upgraded to a module calling it "officer" should see "officer".
func (s *Store) ClearTerm(ctx context.Context, tx *orm.Tx, key string) error {
	scope, err := s.scope(tx)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, s.deleteTerm, scope, key); err != nil {
		return s.wrap("clearing term "+key, err)
	}
	return nil
}

// Provision writes a tenant's starting module set.
//
// Takes the scope explicitly, unlike everything else here, because there is
// no bound handle yet: this runs in the transaction that is creating the
// tenant, before anything is scoped to it. Exec is the raw executor for the
// same reason — the caller may hold a plain *sql.Tx at that point.
func (s *Store) Provision(ctx context.Context, exec Execer, scope string, enabled []string) error {
	for _, name := range enabled {
		if _, err := exec.ExecContext(ctx, s.provision, scope, name); err != nil {
			return s.wrap("provisioning "+name, err)
		}
	}
	return nil
}

// Execer is the one method Provision needs.
//
// A type ALIAS to an unnamed interface, not a defined type, and that is
// load-bearing: Go compares a function parameter's type by identity, and an
// alias stays identical to the literal — so *sql.Tx and *sql.DB satisfy it
// with no adapter, and a caller holding something else can pass it without
// importing this package to name the type.
type Execer = interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// Migrated reports whether the modules table exists.
//
// Asked of information_schema rather than inferred from a failed statement's
// error text, because every driver words that differently and a store that
// matched on the words would report "not migrated" for an unrelated failure
// on one vendor and nothing on another. A provider calls this to decide
// whether to warn and boot or to refuse — and booting is usually right,
// since the command that runs the migrations cannot start otherwise.
func (s *Store) Migrated(ctx context.Context, db *orm.DB) (bool, error) {
	var exists bool
	if err := db.SQLDB().QueryRowContext(ctx, `
		SELECT EXISTS (SELECT 1 FROM information_schema.tables
		                WHERE table_name = $1)`, s.cfg.ModulesTable).Scan(&exists); err != nil {
		return false, fmt.Errorf("modules/store: checking for the %s table: %w",
			s.cfg.ModulesTable, err)
	}
	return exists, nil
}

func (s *Store) wrap(what string, err error) error {
	return fmt.Errorf("modules/store: %s: %w", what, err)
}
