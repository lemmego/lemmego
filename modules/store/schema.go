package store

import (
	"strings"

	"github.com/lemmego/modules"
)

// SchemaConfig is the DDL's parameters: the store's own configuration plus
// the things only a schema cares about.
type SchemaConfig struct {
	Config

	// ScopeType is the SQL type of the scope column. Defaults to text, which
	// works for a slug, a uuid or a bigint rendered as one; an application
	// whose tenants are bigints says so here and gets a narrower column and
	// a usable foreign key.
	ScopeType string

	// ScopeReferences is the referenced table and column for the scope's
	// foreign key, such as "tenants (id)". Blank means no foreign key, which
	// is correct for an application whose tenant registry lives in another
	// database or is not a table at all.
	ScopeReferences string

	// SettingsType is the type of the per-module settings document.
	// Defaults to jsonb, which is Postgres; an application on another vendor
	// configures text and parses it itself.
	SettingsType string
}

// Defaults for SchemaConfig.
const (
	DefaultScopeType    = "text"
	DefaultSettingsType = "jsonb"
)

// WithDefaults fills the blanks.
func (c SchemaConfig) WithDefaults() SchemaConfig {
	c.Config = c.Config.WithDefaults()
	if c.ScopeType == "" {
		c.ScopeType = DefaultScopeType
	}
	if c.SettingsType == "" {
		c.SettingsType = DefaultSettingsType
	}
	return c
}

// SchemaStatements is the DDL, in order, for a migration to run.
//
// Statements rather than a Migrate call, deliberately. The schema is the
// APPLICATION's: it belongs in the application's migration directory, is
// listed in its schema_migrations table, is rolled back by its own tooling,
// and is visible in a diff when it changes. A library that created its own
// tables at boot would put tables in somebody's database that nothing in
// their project mentions — which is the reason lemmego/oauth2 writes down
// for publishing its schema rather than applying it, arrived at again.
//
// # Why the primary keys lead with the scope
//
// Both tables are keyed (scope, name). That is not tidiness: it makes a
// cross-tenant row unrepresentable rather than merely unlikely, and it is
// the index every statement in this package uses, since all of them lead
// with the scope.
//
// # Why the module name is checked in the database
//
// modules.NamePattern is the same rule the registry applies, and it is
// applied twice on purpose. A row written by a provisioning script, a psql
// session or a future service that never loads the registry would otherwise
// enable a module nothing can resolve — and the symptom is a tenant whose
// settings screen lists a feature the build does not have.
func SchemaStatements(cfg SchemaConfig) []string {
	cfg = cfg.WithDefaults()
	scope, mods, terms := cfg.ScopeColumn, cfg.ModulesTable, cfg.TermsTable

	scopeColumn := scope + " " + cfg.ScopeType + " NOT NULL"
	if cfg.ScopeReferences != "" {
		scopeColumn += " REFERENCES " + cfg.ScopeReferences + " ON DELETE CASCADE"
	}

	return []string{
		`CREATE TABLE IF NOT EXISTS ` + mods + ` (
			` + scopeColumn + `,
			module      text NOT NULL,
			enabled     boolean NOT NULL DEFAULT false,
			settings    ` + cfg.SettingsType + ` NOT NULL DEFAULT '{}',
			created_at  timestamptz NOT NULL DEFAULT now(),
			updated_at  timestamptz NOT NULL DEFAULT now(),
			PRIMARY KEY (` + scope + `, module),
			CONSTRAINT ` + mods + `_module_shape
				CHECK (module ~ '` + modules.NamePattern + `')
		)`,

		// Enabled rows only, because every read on the request path asks for
		// exactly those: the index's whole size is the number of features
		// anybody has bought rather than the number anybody has been
		// offered.
		`CREATE INDEX IF NOT EXISTS ` + mods + `_enabled
			ON ` + mods + ` (` + scope + `, module) WHERE enabled`,

		`CREATE TABLE IF NOT EXISTS ` + terms + ` (
			` + scopeColumn + `,
			term_key    text NOT NULL,
			singular    text NOT NULL,
			plural      text NOT NULL,
			created_at  timestamptz NOT NULL DEFAULT now(),
			updated_at  timestamptz NOT NULL DEFAULT now(),
			PRIMARY KEY (` + scope + `, term_key),
			CONSTRAINT ` + terms + `_key_shape
				CHECK (term_key ~ '` + modules.KeyPattern + `'),
			CONSTRAINT ` + terms + `_labels_present
				CHECK (length(btrim(singular)) > 0 AND length(btrim(plural)) > 0)
		)`,
	}
}

// DropStatements undoes SchemaStatements, in reverse, for a migration's down.
func DropStatements(cfg SchemaConfig) []string {
	cfg = cfg.WithDefaults()
	return []string{
		`DROP TABLE IF EXISTS ` + cfg.TermsTable,
		`DROP TABLE IF EXISTS ` + cfg.ModulesTable,
	}
}

// Script is the whole schema as one semicolon-separated string, for pasting
// into a migration or a psql session.
func Script(cfg SchemaConfig) string {
	return strings.Join(SchemaStatements(cfg), ";\n\n") + ";\n"
}
