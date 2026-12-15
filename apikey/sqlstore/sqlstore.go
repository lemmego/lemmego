// Package sqlstore keeps API keys in the application's own database: MySQL,
// Postgres or SQLite, through the connection the database connector
// registers. Create the table from SchemaStatements in a migration.
package sqlstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"time"

	"lemmego.org/apikey"
	"lemmego.org/db"
)

// DefaultTable is where keys live unless WithTable moves them.
const DefaultTable = "api_keys"

var bareIdentifier = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,47}$`)

// Store is an apikey.Store over SQL.
type Store struct {
	pool    *sql.DB
	dialect db.Dialect
	table   string
}

var _ apikey.Store = (*Store)(nil)

// Option configures a Store.
type Option func(*Store)

// WithTable keeps keys in another table.
func WithTable(name string) Option { return func(s *Store) { s.table = name } }

// New is a store over the application's connection.
func New(conn db.Connection, opts ...Option) (*Store, error) {
	if conn == nil {
		return nil, fmt.Errorf("apikey/sqlstore: New needs a connection; is a database connector registered?")
	}
	return NewWithPool(conn.SQLDB(), conn.Dialect(), opts...)
}

// NewWithPool is a store over a pool of a known dialect.
func NewWithPool(pool *sql.DB, dialect db.Dialect, opts ...Option) (*Store, error) {
	if pool == nil {
		return nil, fmt.Errorf("apikey/sqlstore: NewWithPool needs a pool")
	}
	s := &Store{pool: pool, dialect: dialect, table: DefaultTable}
	for _, opt := range opts {
		opt(s)
	}
	if SchemaStatements(s.dialect, s.table) == nil {
		return nil, fmt.Errorf("apikey/sqlstore: unsupported dialect %q or invalid table name %q", s.dialect, s.table)
	}
	return s, nil
}

// SchemaStatements is the DDL for the table and its index in one dialect, or
// nil for an unsupported dialect or a table name that is not a bare
// identifier of at most 48 characters.
func SchemaStatements(dialect db.Dialect, table string) []string {
	if table == "" {
		table = DefaultTable
	}
	if !bareIdentifier.MatchString(table) {
		return nil
	}
	var create string
	switch dialect {
	case db.MySQL:
		create = `CREATE TABLE %s (
    id           BIGINT        NOT NULL AUTO_INCREMENT PRIMARY KEY,
    scope        VARCHAR(64)   NOT NULL DEFAULT '',
    name         VARCHAR(255)  NOT NULL DEFAULT '',
    lookup       VARCHAR(32)   NOT NULL,
    hash         CHAR(64)      NOT NULL,
    abilities    TEXT          NOT NULL,
    created_by   VARCHAR(64)   NOT NULL DEFAULT '',
    created_at   DATETIME(6)   NOT NULL,
    last_used_at DATETIME(6)   NULL,
    revoked_at   DATETIME(6)   NULL
)`
	case db.Postgres:
		create = `CREATE TABLE %s (
    id           BIGSERIAL     PRIMARY KEY,
    scope        VARCHAR(64)   NOT NULL DEFAULT '',
    name         VARCHAR(255)  NOT NULL DEFAULT '',
    lookup       VARCHAR(32)   NOT NULL,
    hash         CHAR(64)      NOT NULL,
    abilities    TEXT          NOT NULL,
    created_by   VARCHAR(64)   NOT NULL DEFAULT '',
    created_at   TIMESTAMPTZ   NOT NULL,
    last_used_at TIMESTAMPTZ   NULL,
    revoked_at   TIMESTAMPTZ   NULL
)`
	case db.SQLite:
		create = `CREATE TABLE %s (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    scope        TEXT NOT NULL DEFAULT '',
    name         TEXT NOT NULL DEFAULT '',
    lookup       TEXT NOT NULL,
    hash         TEXT NOT NULL,
    abilities    TEXT NOT NULL,
    created_by   TEXT NOT NULL DEFAULT '',
    created_at   TEXT NOT NULL,
    last_used_at TEXT NULL,
    revoked_at   TEXT NULL
)`
	default:
		return nil
	}
	q := quote(dialect, table)
	return []string{
		fmt.Sprintf(create, q),
		fmt.Sprintf("CREATE UNIQUE INDEX %s ON %s (lookup)", quote(dialect, table+"_lookup_idx"), q),
		fmt.Sprintf("CREATE INDEX %s ON %s (scope, id)", quote(dialect, table+"_scope_idx"), q),
	}
}

func quote(dialect db.Dialect, name string) string {
	if dialect == db.MySQL {
		return "`" + name + "`"
	}
	return `"` + name + `"`
}

const timeLayout = "2006-01-02 15:04:05.000000"

func (s *Store) writeTime(at time.Time) any {
	if s.dialect == db.Postgres {
		return at.UTC()
	}
	return at.UTC().Format(timeLayout)
}

func (s *Store) p(n int) string { return db.Placeholder(s.dialect, n) }

func (s *Store) Create(ctx context.Context, key *apikey.Key) error {
	if key.CreatedAt.IsZero() {
		key.CreatedAt = time.Now()
	}
	abilities, err := json.Marshal(key.Abilities)
	if err != nil {
		return err
	}
	statement := fmt.Sprintf(`INSERT INTO %s (scope, name, lookup, hash, abilities, created_by, created_at)
		VALUES (%s, %s, %s, %s, %s, %s, %s)`, quote(s.dialect, s.table),
		s.p(1), s.p(2), s.p(3), s.p(4), s.p(5), s.p(6), s.p(7))
	args := []any{key.Scope, key.Name, key.Lookup, key.Hash, string(abilities), key.CreatedBy, s.writeTime(key.CreatedAt)}
	if s.dialect == db.Postgres {
		return s.pool.QueryRowContext(ctx, statement+" RETURNING id", args...).Scan(&key.ID)
	}
	result, err := s.pool.ExecContext(ctx, statement, args...)
	if err != nil {
		return fmt.Errorf("apikey/sqlstore: create: %w", err)
	}
	key.ID, err = result.LastInsertId()
	return err
}

const columns = "id, scope, name, lookup, hash, abilities, created_by, created_at, last_used_at, revoked_at"

func (s *Store) scan(row interface{ Scan(...any) error }) (*apikey.Key, error) {
	var key apikey.Key
	var abilities string
	created, used, revoked := scannedTime{naive: s.dialect == db.MySQL}, scannedTime{naive: s.dialect == db.MySQL}, scannedTime{naive: s.dialect == db.MySQL}
	if err := row.Scan(&key.ID, &key.Scope, &key.Name, &key.Lookup, &key.Hash, &abilities, &key.CreatedBy, &created, &used, &revoked); err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(abilities), &key.Abilities)
	key.CreatedAt, key.LastUsedAt, key.RevokedAt = created.at, used.pointer(), revoked.pointer()
	return &key, nil
}

func (s *Store) Find(ctx context.Context, lookup string) (*apikey.Key, error) {
	row := s.pool.QueryRowContext(ctx, fmt.Sprintf("SELECT %s FROM %s WHERE lookup = %s", columns, quote(s.dialect, s.table), s.p(1)), lookup)
	key, err := s.scan(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apikey.ErrNotFound
	}
	return key, err
}

func (s *Store) List(ctx context.Context, scope string) ([]apikey.Key, error) {
	rows, err := s.pool.QueryContext(ctx, fmt.Sprintf("SELECT %s FROM %s WHERE scope = %s ORDER BY id DESC", columns, quote(s.dialect, s.table), s.p(1)), scope)
	if err != nil {
		return nil, fmt.Errorf("apikey/sqlstore: list: %w", err)
	}
	defer rows.Close()
	keys := []apikey.Key{}
	for rows.Next() {
		key, err := s.scan(rows)
		if err != nil {
			return nil, err
		}
		keys = append(keys, *key)
	}
	return keys, rows.Err()
}

func (s *Store) Revoke(ctx context.Context, scope string, id int64, at time.Time) error {
	result, err := s.pool.ExecContext(ctx, fmt.Sprintf("UPDATE %s SET revoked_at = COALESCE(revoked_at, %s) WHERE scope = %s AND id = %s",
		quote(s.dialect, s.table), s.p(1), s.p(2), s.p(3)), s.writeTime(at), scope, id)
	if err != nil {
		return fmt.Errorf("apikey/sqlstore: revoke: %w", err)
	}
	// MySQL counts changed rows, not matched ones, so a key revoked
	// already changes nothing: it is not missing for that.
	if n, _ := result.RowsAffected(); n == 0 {
		if _, err := s.find(ctx, scope, id); err != nil {
			return err
		}
	}
	return nil
}

// find is a scope's key by id, or ErrNotFound.
func (s *Store) find(ctx context.Context, scope string, id int64) (*apikey.Key, error) {
	row := s.pool.QueryRowContext(ctx, fmt.Sprintf("SELECT %s FROM %s WHERE scope = %s AND id = %s", columns, quote(s.dialect, s.table), s.p(1), s.p(2)), scope, id)
	key, err := s.scan(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apikey.ErrNotFound
	}
	return key, err
}

func (s *Store) Touch(ctx context.Context, id int64, at time.Time) error {
	_, err := s.pool.ExecContext(ctx, fmt.Sprintf("UPDATE %s SET last_used_at = %s WHERE id = %s",
		quote(s.dialect, s.table), s.p(1), s.p(2)), s.writeTime(at), id)
	return err
}

// scannedTime reads a nullable timestamp however the driver returns it.
type scannedTime struct {
	at    time.Time
	valid bool
	naive bool
}

func (t *scannedTime) pointer() *time.Time {
	if !t.valid {
		return nil
	}
	at := t.at
	return &at
}

func (t *scannedTime) Scan(value any) error {
	switch typed := value.(type) {
	case nil:
		t.valid = false
		return nil
	case time.Time:
		if t.naive {
			year, month, day := typed.Date()
			hour, minute, second := typed.Clock()
			t.at = time.Date(year, month, day, hour, minute, second, typed.Nanosecond(), time.UTC)
		} else {
			t.at = typed.UTC()
		}
		t.valid = true
		return nil
	case string:
		return t.parse(typed)
	case []byte:
		return t.parse(string(typed))
	}
	return fmt.Errorf("apikey/sqlstore: a timestamp arrived as %T", value)
}

func (t *scannedTime) parse(value string) error {
	for _, layout := range []string{timeLayout, "2006-01-02 15:04:05.999999999", "2006-01-02 15:04:05", time.RFC3339Nano} {
		if at, err := time.Parse(layout, value); err == nil {
			t.at, t.valid = at.UTC(), true
			return nil
		}
	}
	return fmt.Errorf("apikey/sqlstore: %q is not a timestamp", value)
}
