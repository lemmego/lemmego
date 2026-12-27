package migrations

import (
	"lemmego.org/auth"
	"lemmego.org/migration"
)

// The remember_tokens table, where auth.Attempt(…, auth.Remember(true)) keeps
// a remember-me token: never the secret, only its SHA-256, with the user's id,
// a fingerprint of the password hash it was issued under, and its expiry.
//
// The DDL comes from auth rather than being written out here: the store
// issues fixed SQL against fixed columns, and a second copy of the schema is
// a second thing to keep in step. SQLFor hands auth the database being
// migrated, so the same file serves SQLite in development and Postgres or
// MySQL in production.
//
// The index on expires_at is what auth.PruneRememberTokens deletes expired
// tokens by; schedule it so a token whose browser never came back does not
// stay in the table forever.
//
// Dropping the table forgets every remembered browser; their sessions stay.
var _ = migration.Add("20250903034030_create_remember_tokens_table",
	migration.Steps(
		migration.SQLFor(auth.RememberTokensTable),
		migration.Alter("remember_tokens", func(t *migration.Table) { t.Index("expires_at") }),
	),
	migration.SQL(`DROP TABLE IF EXISTS remember_tokens`),
)
