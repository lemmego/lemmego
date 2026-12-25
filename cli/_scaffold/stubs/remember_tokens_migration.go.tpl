package migrations

import (
	"database/sql"
	"fmt"

	"lemmego.org/auth"
	"lemmego.org/db"
	"lemmego.org/migration"
)

func init() {
	migration.GetMigrator().AddMigration(&migration.Migration{
		Version: "20250903034030",
		Up:      mig_20250903034030_create_remember_tokens_table_up,
		Down:    mig_20250903034030_create_remember_tokens_table_down,
	})
}

// The remember_tokens table, where auth.Attempt(…, auth.Remember(true)) keeps
// a remember-me token: never the secret, only its SHA-256, with the user's id,
// a fingerprint of the password hash it was issued under, and its expiry.
//
// The DDL comes from auth rather than being written out here: the store
// issues fixed SQL against fixed columns, and a second copy of the schema is
// a second thing to keep in step. This file was generated for {{.SQLDriver}}.
func mig_20250903034030_create_remember_tokens_table_up(tx *sql.Tx) error {
	for _, statement := range auth.RememberTokensTable({{if eq (printf "%s" .SQLDriver) "postgres"}}db.Postgres{{else if eq (printf "%s" .SQLDriver) "mysql"}}db.MySQL{{else}}db.SQLite{{end}}) {
		if _, err := tx.Exec(statement); err != nil {
			return fmt.Errorf("creating the remember_tokens table: %w", err)
		}
	}
	return nil
}

// Dropping the table forgets every remembered browser; their sessions stay.
func mig_20250903034030_create_remember_tokens_table_down(tx *sql.Tx) error {
	_, err := tx.Exec(`DROP TABLE IF EXISTS remember_tokens`)
	return err
}
