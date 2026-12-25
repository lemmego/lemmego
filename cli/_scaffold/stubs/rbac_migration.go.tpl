package migrations

import (
	"lemmego.org/migration"
	"lemmego.org/rbac/rbacstore"
)

// The roles, grants and assignments tables.
//
// The DDL comes from the module rather than being written out here: the store
// issues fixed SQL against fixed column names, and a second copy of the
// schema in this file is a second thing to keep in step. It drifts the first
// time the module adds a column, and the symptom is a query failing against a
// table that looks right.
//
// A zero SchemaConfig takes every default — text scope, text subject, no
// foreign keys — which is what plugins.RbacStore() is built with, so the two
// cannot disagree. Set ScopeReferences and SubjectReferences when your scopes
// and subjects are rows you want the database to enforce against; the
// subject reference is composite and names the scope column too.
var _ = migration.Add("20261113000000_create_rbac_tables",
	migration.SQL(rbacstore.SchemaStatements(rbacstore.SchemaConfig{})...),
	migration.SQL(rbacstore.DropStatements(rbacstore.SchemaConfig{})...),
)
