package migrations

import "lemmego.org/migration"

// The sessions table, for SESSION_DRIVER=database.
//
// Written as raw SQL rather than through the schema builder because the schema
// is not this project's to choose: lemmego.org/session/sqlstore, the store
// behind SESSION_DRIVER=database, issues fixed SQL against fixed column names
// and types. The builder would produce the house conventions — an id,
// timestamps — and a table the store cannot query.
//
// The types differ per database because each database stores `expiry` its
// own way — a TIMESTAMPTZ, a UTC TIMESTAMP(6), a Julian day number — and they
// are the types sessions tables have always had, so the store reads tables
// created before it. SQLFor picks them for the database being migrated.
//
// The index is what keeps the store's periodic sweep of expired rows cheap;
// without it every sweep scans the table.
//
// Dropping the table signs everybody out, which is the honest consequence of
// rolling this back: the sessions are the data.
var _ = migration.Add("20250903034100_create_sessions_table",
	migration.SQLFor(sessionsTable),
	migration.SQL(`DROP TABLE IF EXISTS sessions`),
)

func sessionsTable(dialect string) []string {
	var table string
	switch dialect {
	case "postgres":
		table = `CREATE TABLE sessions (
			token  TEXT        NOT NULL PRIMARY KEY,
			data   BYTEA       NOT NULL,
			expiry TIMESTAMPTZ NOT NULL
		)`
	case "mysql":
		table = `CREATE TABLE sessions (
			token  CHAR(43) COLLATE utf8mb4_bin NOT NULL PRIMARY KEY,
			data   BLOB         NOT NULL,
			expiry TIMESTAMP(6) NOT NULL
		)`
	case "sqlite":
		table = `CREATE TABLE sessions (
			token  TEXT NOT NULL PRIMARY KEY,
			data   BLOB NOT NULL,
			expiry REAL NOT NULL
		)`
	default:
		return nil // SQLFor fails the migration, naming the dialect
	}
	return []string{table, `CREATE INDEX sessions_expiry_idx ON sessions (expiry)`}
}
