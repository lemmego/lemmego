// Package sqlstore keeps the audit log in the application's own database:
// MySQL, Postgres or SQLite, through the db.Connection the database
// connector registers, so it shares the application's pool and dialect.
//
// Create the table from SchemaStatements in a migration. Entries are only
// ever inserted, listed newest first by id (a keyset cursor, so a page deep
// in a long log costs what the first does) and pruned by age.
package sqlstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"lemmego.org/audit"
	"lemmego.org/db"
)

// DefaultTable is where entries live unless WithTable moves them.
const DefaultTable = "audit_logs"

var bareIdentifier = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,47}$`)

// Store is an audit.Store over SQL.
type Store struct {
	pool    *sql.DB
	dialect db.Dialect
	table   string
}

var _ audit.Store = (*Store)(nil)

// Option configures a Store.
type Option func(*Store)

// WithTable keeps entries in another table.
func WithTable(name string) Option { return func(s *Store) { s.table = name } }

// New is a store over the application's connection.
func New(conn db.Connection, opts ...Option) (*Store, error) {
	if conn == nil {
		return nil, fmt.Errorf("audit/sqlstore: New needs a connection; is a database connector registered?")
	}
	return NewWithPool(conn.SQLDB(), conn.Dialect(), opts...)
}

// NewWithPool is a store over a pool of a known dialect.
func NewWithPool(pool *sql.DB, dialect db.Dialect, opts ...Option) (*Store, error) {
	if pool == nil {
		return nil, fmt.Errorf("audit/sqlstore: NewWithPool needs a pool")
	}
	s := &Store{pool: pool, dialect: dialect, table: DefaultTable}
	for _, opt := range opts {
		opt(s)
	}
	if SchemaStatements(s.dialect, s.table) == nil {
		return nil, fmt.Errorf("audit/sqlstore: unsupported dialect %q or invalid table name %q", s.dialect, s.table)
	}
	return s, nil
}

// SchemaStatements is the DDL creating the table and its indexes in one
// dialect, or nil for an unsupported dialect or a table name that is not a
// bare identifier of at most 48 characters.
func SchemaStatements(dialect db.Dialect, table string) []string {
	if table == "" {
		table = DefaultTable
	}
	if !bareIdentifier.MatchString(table) {
		return nil
	}
	q := func(name string) string { return quote(dialect, name) }
	index := func(suffix, columns string) string {
		return fmt.Sprintf(`CREATE INDEX %s ON %s (%s)`, q(table+"_"+suffix), q(table), columns)
	}
	indexes := []string{
		index("scope_idx", "scope, id"),
		index("actor_idx", "scope, actor_id, id"),
		index("subject_idx", "scope, subject_type, subject_id, id"),
		index("created_idx", "created_at"),
	}
	var create string
	switch dialect {
	case db.MySQL:
		create = `CREATE TABLE %s (
    id            BIGINT        NOT NULL AUTO_INCREMENT PRIMARY KEY,
    scope         VARCHAR(64)   NOT NULL DEFAULT '',
    actor_kind    VARCHAR(64)   NOT NULL DEFAULT '',
    actor_id      VARCHAR(64)   NOT NULL DEFAULT '',
    actor_name    VARCHAR(255)  NOT NULL DEFAULT '',
    action        VARCHAR(128)  NOT NULL,
    subject_type  VARCHAR(64)   NOT NULL DEFAULT '',
    subject_id    VARCHAR(64)   NOT NULL DEFAULT '',
    subject_label VARCHAR(255)  NOT NULL DEFAULT '',
    changes       TEXT          NULL,
    metadata      TEXT          NULL,
    ip            VARCHAR(45)   NOT NULL DEFAULT '',
    user_agent    VARCHAR(512)  NOT NULL DEFAULT '',
    created_at    DATETIME(6)   NOT NULL
)`
	case db.Postgres:
		create = `CREATE TABLE %s (
    id            BIGSERIAL     PRIMARY KEY,
    scope         VARCHAR(64)   NOT NULL DEFAULT '',
    actor_kind    VARCHAR(64)   NOT NULL DEFAULT '',
    actor_id      VARCHAR(64)   NOT NULL DEFAULT '',
    actor_name    VARCHAR(255)  NOT NULL DEFAULT '',
    action        VARCHAR(128)  NOT NULL,
    subject_type  VARCHAR(64)   NOT NULL DEFAULT '',
    subject_id    VARCHAR(64)   NOT NULL DEFAULT '',
    subject_label VARCHAR(255)  NOT NULL DEFAULT '',
    changes       TEXT          NULL,
    metadata      TEXT          NULL,
    ip            VARCHAR(45)   NOT NULL DEFAULT '',
    user_agent    VARCHAR(512)  NOT NULL DEFAULT '',
    created_at    TIMESTAMPTZ   NOT NULL
)`
	case db.SQLite:
		create = `CREATE TABLE %s (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    scope         TEXT NOT NULL DEFAULT '',
    actor_kind    TEXT NOT NULL DEFAULT '',
    actor_id      TEXT NOT NULL DEFAULT '',
    actor_name    TEXT NOT NULL DEFAULT '',
    action        TEXT NOT NULL,
    subject_type  TEXT NOT NULL DEFAULT '',
    subject_id    TEXT NOT NULL DEFAULT '',
    subject_label TEXT NOT NULL DEFAULT '',
    changes       TEXT NULL,
    metadata      TEXT NULL,
    ip            TEXT NOT NULL DEFAULT '',
    user_agent    TEXT NOT NULL DEFAULT '',
    created_at    TEXT NOT NULL
)`
	default:
		return nil
	}
	return append([]string{fmt.Sprintf(create, q(table))}, indexes...)
}

func quote(dialect db.Dialect, name string) string {
	if dialect == db.MySQL {
		return "`" + name + "`"
	}
	return `"` + name + `"`
}

// timeLayout is fixed width, so SQLite's TEXT sorts as time does and MySQL
// stores UTC whatever the driver's location.
const timeLayout = "2006-01-02 15:04:05.000000"

func (s *Store) writeTime(at time.Time) any {
	if s.dialect == db.Postgres {
		return at.UTC()
	}
	return at.UTC().Format(timeLayout)
}

func (s *Store) placeholder(n int) string { return db.Placeholder(s.dialect, n) }

// truncate keeps a value within its column, by runes.
func truncate(value string, max int) string {
	if runes := []rune(value); len(runes) > max {
		return string(runes[:max])
	}
	return value
}

func encode(value any, empty bool) (any, error) {
	if empty {
		return nil, nil
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil, fmt.Errorf("audit/sqlstore: encode: %w", err)
	}
	return string(encoded), nil
}

func (s *Store) Append(ctx context.Context, entry *audit.Entry) error {
	if strings.TrimSpace(entry.Action) == "" {
		return audit.ErrNoAction
	}
	if entry.At.IsZero() {
		entry.At = time.Now()
	}
	entry.At = entry.At.UTC()
	changes, err := encode(entry.Changes, len(entry.Changes) == 0)
	if err != nil {
		return err
	}
	metadata, err := encode(entry.Metadata, len(entry.Metadata) == 0)
	if err != nil {
		return err
	}
	columns := []string{"scope", "actor_kind", "actor_id", "actor_name", "action", "subject_type", "subject_id",
		"subject_label", "changes", "metadata", "ip", "user_agent", "created_at"}
	values := []any{truncate(entry.Scope, 64), truncate(entry.Actor.Kind, 64), truncate(entry.Actor.ID, 64),
		truncate(entry.Actor.Name, 255), truncate(entry.Action, 128), truncate(entry.Subject.Type, 64),
		truncate(entry.Subject.ID, 64), truncate(entry.Subject.Label, 255), changes, metadata,
		truncate(entry.IP, 45), truncate(entry.UserAgent, 512), s.writeTime(entry.At)}
	marks := make([]string, len(values))
	for i := range values {
		marks[i] = s.placeholder(i + 1)
	}
	statement := fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s)", quote(s.dialect, s.table),
		strings.Join(columns, ", "), strings.Join(marks, ", "))
	if s.dialect == db.Postgres {
		return s.pool.QueryRowContext(ctx, statement+" RETURNING id", values...).Scan(&entry.ID)
	}
	result, err := s.pool.ExecContext(ctx, statement, values...)
	if err != nil {
		return fmt.Errorf("audit/sqlstore: append: %w", err)
	}
	entry.ID, err = result.LastInsertId()
	return err
}

func (s *Store) List(ctx context.Context, query audit.Query) ([]audit.Entry, error) {
	var where []string
	var args []any
	add := func(clause string, value any) {
		args = append(args, value)
		where = append(where, fmt.Sprintf(clause, s.placeholder(len(args))))
	}
	add("scope = %s", query.Scope)
	if query.Before > 0 {
		add("id < %s", query.Before)
	}
	if query.ActorID != "" {
		add("actor_id = %s", query.ActorID)
	}
	if query.SubjectType != "" {
		add("subject_type = %s", query.SubjectType)
	}
	if query.SubjectID != "" {
		add("subject_id = %s", query.SubjectID)
	}
	if query.ActionPrefix != "" {
		args = append(args, query.ActionPrefix, escapeLike(query.ActionPrefix)+".%")
		where = append(where, fmt.Sprintf("(action = %s OR action LIKE %s ESCAPE '!')",
			s.placeholder(len(args)-1), s.placeholder(len(args))))
	}
	args = append(args, query.PageSize())
	statement := fmt.Sprintf(`SELECT id, scope, actor_kind, actor_id, actor_name, action, subject_type, subject_id,
		subject_label, changes, metadata, ip, user_agent, created_at FROM %s WHERE %s ORDER BY id DESC LIMIT %s`,
		quote(s.dialect, s.table), strings.Join(where, " AND "), s.placeholder(len(args)))
	rows, err := s.pool.QueryContext(ctx, statement, args...)
	if err != nil {
		return nil, fmt.Errorf("audit/sqlstore: list: %w", err)
	}
	defer rows.Close()
	entries := []audit.Entry{}
	for rows.Next() {
		var e audit.Entry
		var changes, metadata sql.NullString
		at := scannedTime{naive: s.dialect == db.MySQL}
		if err := rows.Scan(&e.ID, &e.Scope, &e.Actor.Kind, &e.Actor.ID, &e.Actor.Name, &e.Action, &e.Subject.Type,
			&e.Subject.ID, &e.Subject.Label, &changes, &metadata, &e.IP, &e.UserAgent, &at); err != nil {
			return nil, fmt.Errorf("audit/sqlstore: list: %w", err)
		}
		e.At = at.at
		if changes.Valid {
			_ = json.Unmarshal([]byte(changes.String), &e.Changes)
		}
		if metadata.Valid {
			_ = json.Unmarshal([]byte(metadata.String), &e.Metadata)
		}
		entries = append(entries, e)
	}
	return entries, rows.Err()
}

// escapeLike escapes LIKE's wildcards, with ! as the escape character.
func escapeLike(value string) string {
	return strings.NewReplacer("!", "!!", "%", "!%", "_", "!_").Replace(value)
}

func (s *Store) Prune(ctx context.Context, before time.Time) (int64, error) {
	result, err := s.pool.ExecContext(ctx, fmt.Sprintf("DELETE FROM %s WHERE created_at < %s",
		quote(s.dialect, s.table), s.placeholder(1)), s.writeTime(before))
	if err != nil {
		return 0, fmt.Errorf("audit/sqlstore: prune: %w", err)
	}
	return result.RowsAffected()
}

// scannedTime reads a timestamp however the driver returns it: a time.Time
// from Postgres and some MySQL drivers, text from SQLite and others. MySQL's
// DATETIME has no zone, so its wall-clock value is read as UTC.
type scannedTime struct {
	at    time.Time
	naive bool
}

func (t *scannedTime) Scan(value any) error {
	switch typed := value.(type) {
	case time.Time:
		if t.naive {
			year, month, day := typed.Date()
			hour, minute, second := typed.Clock()
			t.at = time.Date(year, month, day, hour, minute, second, typed.Nanosecond(), time.UTC)
		} else {
			t.at = typed.UTC()
		}
		return nil
	case string:
		return t.parse(typed)
	case []byte:
		return t.parse(string(typed))
	default:
		return fmt.Errorf("audit/sqlstore: a timestamp arrived as %T", value)
	}
}

func (t *scannedTime) parse(value string) error {
	for _, layout := range []string{timeLayout, "2006-01-02 15:04:05.999999999", "2006-01-02 15:04:05", time.RFC3339Nano} {
		if at, err := time.Parse(layout, value); err == nil {
			t.at = at.UTC()
			return nil
		}
	}
	return fmt.Errorf("audit/sqlstore: %q is not a timestamp", value)
}
