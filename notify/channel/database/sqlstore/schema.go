// Package sqlstore keeps notifications in the application's own database.
//
// It takes an db.Connection rather than opening anything, so it shares
// the pool the application's ORM already uses — orm.Open wraps a *sql.DB it
// is handed, and both ormconnector and gormconnector register that pool as
// the db.Connection — and so the dialect travels with the connection instead
// of being re-derived from configuration, which is how migration and queue
// have disagreed before now.
//
// The statements are hand-written rather than going through the ORM, for
// three reasons. The ORM names every mapped column in its INSERT, so a
// jsonb DEFAULT and a created_at DEFAULT would both be overwritten with Go's
// zero values. Dialect-specific atomic deduplication is not expressible
// through orm or gpa. And this is seven transitions, not CRUD on an entity,
// which is the shape a repository abstraction is for.
package sqlstore

import (
	"fmt"
	"regexp"

	"lemmego.org/db"
)

// DefaultTable is where notifications live unless a prefix moves them.
const DefaultTable = "notifications"

var bareIdentifier = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// SchemaStatements returns the DDL for one supported dialect, in order.
//
// Returns nil for an unsupported dialect or an invalid table name. Table names
// are interpolated into DDL and queries, so they must be bare identifiers.
func SchemaStatements(dialect db.Dialect, table string) []string {
	if table == "" {
		table = DefaultTable
	}
	if !bareIdentifier.MatchString(table) {
		return nil
	}
	switch dialect {
	case db.Postgres:
		return postgresSchema(table)
	case db.SQLite:
		return sqliteSchema(table)
	case db.MySQL:
		return mysqlSchema(table)
	default:
		return nil
	}
}

func mysqlSchema(table string) []string {
	if len(table) > 48 {
		return nil
	}
	quoted := quoteIdentifier(db.MySQL, table)
	return []string{fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
    id              BIGINT         NOT NULL AUTO_INCREMENT,
    notifiable_type VARBINARY(64)   NOT NULL,
    notifiable_id   VARBINARY(64)   NOT NULL,
    type            VARCHAR(191) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL,
    data            JSON            NOT NULL,
    dedupe_key      VARBINARY(128),
    read_at         DATETIME(6),
    created_at      DATETIME(6)     NOT NULL,
    PRIMARY KEY (id),
    KEY %s (notifiable_type, notifiable_id, id),
    KEY %s (notifiable_type, notifiable_id, read_at, id),
    UNIQUE KEY %s (notifiable_type, notifiable_id, dedupe_key),
    KEY %s (read_at, created_at, id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin`,
		quoted,
		quoteIdentifier(db.MySQL, table+"_owner_idx"),
		quoteIdentifier(db.MySQL, table+"_unread_idx"),
		quoteIdentifier(db.MySQL, table+"_dedupe_idx"),
		quoteIdentifier(db.MySQL, table+"_prunable_idx"))}
}

func postgresSchema(table string) []string {
	quoted := quoteIdentifier(db.Postgres, table)
	return []string{
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
    id              BIGSERIAL    PRIMARY KEY,
    notifiable_type VARCHAR(64)  NOT NULL,
    notifiable_id   VARCHAR(64)  NOT NULL,
    type            VARCHAR(191) NOT NULL,
    data            JSONB        NOT NULL DEFAULT '{}'::jsonb,
    dedupe_key      VARCHAR(128),
    read_at         TIMESTAMPTZ,
    created_at      TIMESTAMPTZ  NOT NULL DEFAULT now()
)`, quoted),

		// Owner plus id, which serves both the newest-first page and the
		// keyset step. Plain id rather than id DESC: a btree scans backwards
		// as cheaply as forwards, so DESC adds nothing but a question for
		// whoever reads this next.
		fmt.Sprintf(`CREATE INDEX IF NOT EXISTS %s
    ON %s (notifiable_type, notifiable_id, id)`, quoteIdentifier(db.Postgres, table+"_owner_idx"), quoted),

		// Partial, so the index's entire size is the number of unread
		// notifications in the system. That is what makes the badge's capped
		// count O(1) in the worst case rather than proportional to how busy
		// an account is.
		fmt.Sprintf(`CREATE INDEX IF NOT EXISTS %s
    ON %s (notifiable_type, notifiable_id)
 WHERE read_at IS NULL`, quoteIdentifier(db.Postgres, table+"_unread_idx"), quoted),

		// The second defence against a duplicate notification, after the call
		// site. Partial so rows without a key never collide with each other —
		// an unconditional unique index would let one keyless notification
		// suppress every other keyless one for the same owner.
		fmt.Sprintf(`CREATE UNIQUE INDEX IF NOT EXISTS %s
    ON %s (notifiable_type, notifiable_id, dedupe_key)
 WHERE dedupe_key IS NOT NULL`, quoteIdentifier(db.Postgres, table+"_dedupe_idx"), quoted),

		// Prune reads this one: read rows, oldest first.
		fmt.Sprintf(`CREATE INDEX IF NOT EXISTS %s
    ON %s (created_at)
 WHERE read_at IS NOT NULL`, quoteIdentifier(db.Postgres, table+"_prunable_idx"), quoted),
	}
}

func sqliteSchema(table string) []string {
	quoted := quoteIdentifier(db.SQLite, table)
	return []string{
		// TEXT for the timestamps and a json_valid CHECK for the payload,
		// which is this dialect's norm. SQLite is here so the contract suite
		// runs in-process on every `go test`; Postgres is the target.
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    notifiable_type TEXT NOT NULL,
    notifiable_id   TEXT NOT NULL,
    type            TEXT NOT NULL,
    data            TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(data)),
    dedupe_key      TEXT,
    read_at         TEXT,
    created_at      TEXT NOT NULL
)`, quoted),
		fmt.Sprintf(`CREATE INDEX IF NOT EXISTS %s
    ON %s (notifiable_type, notifiable_id, id)`, quoteIdentifier(db.SQLite, table+"_owner_idx"), quoted),
		fmt.Sprintf(`CREATE INDEX IF NOT EXISTS %s
    ON %s (notifiable_type, notifiable_id) WHERE read_at IS NULL`, quoteIdentifier(db.SQLite, table+"_unread_idx"), quoted),
		fmt.Sprintf(`CREATE UNIQUE INDEX IF NOT EXISTS %s
    ON %s (notifiable_type, notifiable_id, dedupe_key)
 WHERE dedupe_key IS NOT NULL`, quoteIdentifier(db.SQLite, table+"_dedupe_idx"), quoted),
		fmt.Sprintf(`CREATE INDEX IF NOT EXISTS %s
    ON %s (created_at) WHERE read_at IS NOT NULL`, quoteIdentifier(db.SQLite, table+"_prunable_idx"), quoted),
	}
}

func quoteIdentifier(dialect db.Dialect, name string) string {
	if dialect == db.MySQL {
		return "`" + name + "`"
	}
	return `"` + name + `"`
}
