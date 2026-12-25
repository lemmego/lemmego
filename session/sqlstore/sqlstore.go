// Package sqlstore keeps sessions in the application's SQL database, on any
// dialect lemmego connects to: SQLite (and libSQL), MySQL, MariaDB and
// PostgreSQL. It is the store behind SESSION_DRIVER=database.
//
// It reads and writes the sessions table the per-database stores used, with
// the same columns and the same encoding of each, so a row one wrote the other
// reads — an upgrade keeps everybody signed in:
//
//	sessions(token, data, expiry)
//
// expiry is a TIMESTAMPTZ on PostgreSQL, a TIMESTAMP(6) in UTC on MySQL and
// MariaDB, and a Julian day number (REAL) on SQLite.
//
// Expiry is judged by the application's clock, not the database server's, so
// a test that travels past a session's lifetime finds it gone and one that
// freezes the clock keeps it.
package sqlstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"sync"
	"sync/atomic"
	"time"

	"lemmego.org/clock"
	"lemmego.org/db"
)

// DefaultTable is the table sessions are kept in.
const DefaultTable = "sessions"

// DefaultCleanupInterval is how often expired rows are deleted.
const DefaultCleanupInterval = 5 * time.Minute

// sqliteTime is how a time is handed to SQLite's julianday(): UTC, to the
// millisecond, the form the rows already in the table were written with.
const sqliteTime = "2006-01-02T15:04:05.999"

// Store is a session store over a SQL connection. It implements scs's Store,
// CtxStore and IterableCtxStore, so a *session.Session takes it as its Store.
type Store struct {
	pool    *sql.DB
	dialect db.Dialect

	find, commit, remove, all, sweep string

	clock atomic.Pointer[clock.Clock]

	cleanupInterval time.Duration
	stop            chan struct{}
	stopOnce        sync.Once
	done            chan struct{}
}

// Option changes a Store as New builds it.
type Option func(*options)

type options struct {
	table           string
	cleanupInterval time.Duration
}

// Table keeps sessions in name rather than "sessions".
func Table(name string) Option { return func(o *options) { o.table = name } }

// CleanupInterval sets how often expired rows are deleted; zero or less never
// deletes them, leaving it to something else. The default is five minutes,
// which against a lifetime of hours leaves an expired row for at most one
// sweep, at the cost of one indexed DELETE.
func CleanupInterval(d time.Duration) Option {
	return func(o *options) { o.cleanupInterval = d }
}

var tableName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*(\.[A-Za-z_][A-Za-z0-9_]*)?$`)

// New returns a store on conn's pool, in conn's dialect. The pool is
// borrowed: the store never closes it, so the connector that opened it closes
// it at shutdown, after StopCleanup.
func New(conn db.Connection, opts ...Option) (*Store, error) {
	if conn == nil || conn.SQLDB() == nil {
		return nil, errors.New("sqlstore: no SQL connection")
	}
	return NewPool(conn.SQLDB(), conn.Dialect(), opts...)
}

// NewPool is New for a pool and dialect held directly.
func NewPool(pool *sql.DB, dialect db.Dialect, opts ...Option) (*Store, error) {
	o := options{table: DefaultTable, cleanupInterval: DefaultCleanupInterval}
	for _, opt := range opts {
		opt(&o)
	}
	if pool == nil {
		return nil, errors.New("sqlstore: no SQL connection")
	}
	if !tableName.MatchString(o.table) {
		return nil, fmt.Errorf("sqlstore: %q is not a table name", o.table)
	}
	s := &Store{pool: pool, dialect: dialect, cleanupInterval: o.cleanupInterval}
	t := o.table
	switch dialect {
	case db.Postgres:
		s.find = "SELECT data FROM " + t + " WHERE token = $1 AND expiry > $2"
		s.commit = "INSERT INTO " + t + " (token, data, expiry) VALUES ($1, $2, $3) " +
			"ON CONFLICT (token) DO UPDATE SET data = EXCLUDED.data, expiry = EXCLUDED.expiry"
		s.remove = "DELETE FROM " + t + " WHERE token = $1"
		s.all = "SELECT token, data FROM " + t + " WHERE expiry > $1"
		s.sweep = "DELETE FROM " + t + " WHERE expiry < $1"
	case db.MySQL:
		// VALUES() in the update rather than a row alias, which MariaDB does
		// not support.
		s.find = "SELECT data FROM " + t + " WHERE token = ? AND expiry > ?"
		s.commit = "INSERT INTO " + t + " (token, data, expiry) VALUES (?, ?, ?) " +
			"ON DUPLICATE KEY UPDATE data = VALUES(data), expiry = VALUES(expiry)"
		s.remove = "DELETE FROM " + t + " WHERE token = ?"
		s.all = "SELECT token, data FROM " + t + " WHERE expiry > ?"
		s.sweep = "DELETE FROM " + t + " WHERE expiry < ?"
	case db.SQLite:
		s.find = "SELECT data FROM " + t + " WHERE token = ? AND expiry > julianday(?)"
		s.commit = "INSERT INTO " + t + " (token, data, expiry) VALUES (?, ?, julianday(?)) " +
			"ON CONFLICT (token) DO UPDATE SET data = excluded.data, expiry = excluded.expiry"
		s.remove = "DELETE FROM " + t + " WHERE token = ?"
		s.all = "SELECT token, data FROM " + t + " WHERE expiry > julianday(?)"
		s.sweep = "DELETE FROM " + t + " WHERE expiry < julianday(?)"
	default:
		return nil, fmt.Errorf("sqlstore: no session store for the %q dialect (there is one for %s, %s and %s)",
			dialect, db.SQLite, db.MySQL, db.Postgres)
	}
	if s.cleanupInterval > 0 {
		s.stop = make(chan struct{})
		s.done = make(chan struct{})
		go s.cleanup()
	}
	return s, nil
}

// SetClock judges expiry by c rather than the system clock. The session
// provider sets the application's.
func (s *Store) SetClock(c *clock.Clock) { s.clock.Store(c) }

// now is the store clock's time.
func (s *Store) now() time.Time { return s.clock.Load().Now() }

// expiry turns the system-clock expiry the session manager computes into one
// on the store's clock: a session committed with two hours to live expires
// two hours later by the application's clock, however a test moved it.
func (s *Store) expiry(systemExpiry time.Time) time.Time {
	c := s.clock.Load()
	if !c.Adjusted() {
		return systemExpiry
	}
	return c.Now().Add(time.Until(systemExpiry))
}

// arg is a time as the dialect's expiry column compares and stores it.
func (s *Store) arg(t time.Time) any {
	switch s.dialect {
	case db.SQLite:
		return t.UTC().Format(sqliteTime)
	case db.MySQL:
		return t.UTC()
	}
	return t
}

// FindCtx returns the data of the unexpired session token names.
func (s *Store) FindCtx(ctx context.Context, token string) ([]byte, bool, error) {
	var data []byte
	err := s.pool.QueryRowContext(ctx, s.find, token, s.arg(s.now())).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("sqlstore: finding a session: %w", err)
	}
	return data, true, nil
}

// CommitCtx writes a session, replacing what token held.
func (s *Store) CommitCtx(ctx context.Context, token string, b []byte, expiry time.Time) error {
	if _, err := s.pool.ExecContext(ctx, s.commit, token, b, s.arg(s.expiry(expiry))); err != nil {
		return fmt.Errorf("sqlstore: committing a session: %w", err)
	}
	return nil
}

// DeleteCtx removes a session.
func (s *Store) DeleteCtx(ctx context.Context, token string) error {
	if _, err := s.pool.ExecContext(ctx, s.remove, token); err != nil {
		return fmt.Errorf("sqlstore: deleting a session: %w", err)
	}
	return nil
}

// AllCtx returns every unexpired session by token.
func (s *Store) AllCtx(ctx context.Context) (map[string][]byte, error) {
	rows, err := s.pool.QueryContext(ctx, s.all, s.arg(s.now()))
	if err != nil {
		return nil, fmt.Errorf("sqlstore: listing sessions: %w", err)
	}
	defer rows.Close()
	sessions := make(map[string][]byte)
	for rows.Next() {
		var token string
		var data []byte
		if err := rows.Scan(&token, &data); err != nil {
			return nil, fmt.Errorf("sqlstore: listing sessions: %w", err)
		}
		sessions[token] = data
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("sqlstore: listing sessions: %w", err)
	}
	return sessions, nil
}

// Find is FindCtx without a context, for scs's plain Store.
func (s *Store) Find(token string) ([]byte, bool, error) {
	return s.FindCtx(context.Background(), token)
}

// Commit is CommitCtx without a context.
func (s *Store) Commit(token string, b []byte, expiry time.Time) error {
	return s.CommitCtx(context.Background(), token, b, expiry)
}

// Delete is DeleteCtx without a context.
func (s *Store) Delete(token string) error {
	return s.DeleteCtx(context.Background(), token)
}

// All is AllCtx without a context.
func (s *Store) All() (map[string][]byte, error) {
	return s.AllCtx(context.Background())
}

// DeleteExpired removes every session that has expired by the store's
// clock. The cleanup sweep calls it.
func (s *Store) DeleteExpired(ctx context.Context) error {
	if _, err := s.pool.ExecContext(ctx, s.sweep, s.arg(s.now())); err != nil {
		return fmt.Errorf("sqlstore: deleting expired sessions: %w", err)
	}
	return nil
}

func (s *Store) cleanup() {
	defer close(s.done)
	ticker := time.NewTicker(s.cleanupInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			if err := s.DeleteExpired(ctx); err != nil {
				slog.Error("session: sweeping expired sessions", "error", err)
			}
			cancel()
		case <-s.stop:
			return
		}
	}
}

// StopCleanup stops the sweep and waits for one in progress to finish, so
// the connection can be closed after it. Safe to call more than once.
func (s *Store) StopCleanup() {
	if s.stop == nil {
		return
	}
	s.stopOnce.Do(func() { close(s.stop) })
	<-s.done
}
