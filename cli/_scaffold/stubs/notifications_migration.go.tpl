package migrations

import (
	"lemmego.org/db"
	"lemmego.org/migration"
	"lemmego.org/notify/channel/database/sqlstore"
)

// The notifications table, for notify's in-app channel.
//
// The DDL comes from the module rather than being written out here, and that
// is the point: the store issues fixed SQL against fixed column names, and a
// second copy of the schema in this file is a second thing to keep in step.
// It drifts the first time the module adds a column, and the symptom is a
// query failing against a table that looks right.
//
// SQLFor asks the module for the database being migrated. It ships
// statements for Postgres and SQLite and none for anything else, by design:
// an untested dialect is worse than an honest refusal, because it looks like
// support right up to the point where somebody's JSON column or partial index
// fails inside their migration — so on another database this migration fails,
// naming it.
var _ = migration.Add("20261110000000_create_notifications_table",
	migration.SQLFor(func(dialect db.Dialect) []string {
		return sqlstore.SchemaStatements(dialect, sqlstore.DefaultTable)
	}),
	migration.SQL("DROP TABLE IF EXISTS "+sqlstore.DefaultTable),
)
