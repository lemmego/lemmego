package orm

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"lemmego.org/clock"
	"lemmego.org/db/stmtcache"
)

type DB struct {
	db      *sql.DB
	dialect Dialect
	logger  Logger

	// statements runs queries with arguments on prepared statements kept
	// for the life of the handle; nil when turned off. See
	// WithStatementCache.
	statements *stmtcache.Cache
	// statementCacheSize is what WithStatementCache asked for, read once by
	// Open: zero or less turns the cache off. statementCacheSet records that
	// it was asked for at all; otherwise the dialect's default applies.
	statementCacheSize int
	statementCacheSet  bool

	// tenantEnter is told about a tenant transaction as it opens, so the
	// database can be scoped too. Nil when the application installs none.
	// See tenant.go.
	tenantEnter TenantEnter

	// observerState carries the registered observers and their lock. See
	// observe.go.
	observerState

	// clock is what CreatedAt, UpdatedAt and DeletedAt are stamped from;
	// nil reads the system clock. See WithClock.
	clock *clock.Clock
}

type Option func(*DB)

// WithClock stamps CreatedAt, UpdatedAt and DeletedAt from c rather than the
// system clock. The ORM connector passes the application's clock, so a test
// that freezes it (apptest's a.FreezeTime) knows the exact stamp a write gets.
func WithClock(c *clock.Clock) Option {
	return func(db *DB) { db.clock = c }
}

// now is the instant a write is stamped with, in UTC.
func (db *DB) now() time.Time {
	if db == nil {
		return time.Now().UTC()
	}
	return db.clock.Now().UTC()
}

func WithDialect(dialect Dialect) Option {
	return func(db *DB) { db.dialect = dialect }
}

// WithStatementCache sets how many prepared statements the handle keeps:
// queries with arguments run on a statement prepared once per connection
// rather than once per call. It is on by default, at
// stmtcache.DefaultSize; zero or less turns it off, for a connection pooler
// that cannot keep prepared statements (PgBouncer in transaction mode before
// 1.21, or with max_prepared_statements = 0). See package
// lemmego.org/db/stmtcache for what is cached and when it steps aside.
//
// On Postgres it is off by default. pgx, lemmego's Postgres driver, prepares
// and caches statements on each connection itself, and a second cache in
// front of it gains nothing: pgx names a statement it is asked to prepare
// after its text, so after a schema change the cache's unprepared retry
// would meet the same stale statement it was dropping.
func WithStatementCache(size int) Option {
	return func(db *DB) { db.statementCacheSize, db.statementCacheSet = size, true }
}

func Open(db *sql.DB, dialect Dialect, options ...Option) *DB {
	ormDB := &DB{db: db, dialect: dialect}
	for _, option := range options {
		option(ormDB)
	}
	size := ormDB.statementCacheSize
	if !ormDB.statementCacheSet {
		size = defaultStatementCacheSize(ormDB.dialect)
	}
	if size > 0 {
		ormDB.statements = stmtcache.New(db, size)
	}
	return ormDB
}

// defaultStatementCacheSize is the statement cache a dialect gets unless
// WithStatementCache says otherwise: none on Postgres, whose driver caches
// statements itself, and stmtcache.DefaultSize everywhere else.
func defaultStatementCacheSize(dialect Dialect) int {
	if dialect != nil && dialect.Name() == "postgres" {
		return 0
	}
	return stmtcache.DefaultSize
}

// StatementCache returns the handle's prepared-statement cache, or nil when
// it is turned off.
func (db *DB) StatementCache() *stmtcache.Cache { return db.statements }

func (db *DB) SQLDB() *sql.DB { return db.db }

func (db *DB) Dialect() Dialect { return db.dialect }

// Model starts a typed query. Raw starts a typed hand-written query.
//
// These are generic methods, which Go 1.27 permits on concrete types. That is
// why DB and Tx are concrete and why there is no shared interface over them:
// a method with its own type parameters can never satisfy an interface, so a
// Querier abstraction carrying Model[T] would not compile.
func (db *DB) Model[T any]() *Query[T] {
	// Observed by the handle, so a write outside a transaction announces
	// itself immediately.
	return newQuery[T](db, db.executor(), db)
}

// executor returns the connection, through the statement cache when there
// is one and wrapped for logging when a logger is installed. The logger sits
// outside the cache, so it sees every statement exactly as the caller issued
// it.
func (db *DB) executor() executor {
	if db.statements != nil {
		return withLogging(cachedPool{pool: db.db, cache: db.statements}, db.logger)
	}
	return withLogging(pool{db: db.db}, db.logger)
}

// Logger returns the installed statement logger, or nil.
func (db *DB) Logger() Logger { return db.logger }

// Raw starts a typed query over hand-written SQL. Placeholders are written ?
// on every database and numbered for PostgreSQL ($1, $2, …) when it runs;
// ?? is a literal ?, and nothing inside a string, a quoted name or a comment
// is touched. A statement written with $1… and no bare ? is sent as it is.
// See RawQuery.
func (db *DB) Raw[T any](query string, args ...any) *RawQuery[T] {
	return &RawQuery[T]{executor: db.executor(), dialect: db.dialect, db: db, query: query, args: append([]any(nil), args...)}
}

// Exec runs a hand-written statement. Its placeholders are written ? on
// every database, as Raw's are.
func (db *DB) Exec(ctx context.Context, query string, args ...any) (sql.Result, error) {
	args, err := spliced(handle{db: db, exec: db.executor(), sink: db}, args)
	if err != nil {
		return nil, err
	}
	query, args, err = rebind(db.dialect, query, args)
	if err != nil {
		return nil, err
	}
	result, err := db.executor().ExecContext(ctx, query, args...)
	if err != nil {
		return nil, db.dialect.ClassifyError(err)
	}
	return result, nil
}

// Close closes the prepared statements and then the pool.
func (db *DB) Close() error {
	if db.statements != nil {
		_ = db.statements.Close()
	}
	return db.db.Close()
}

// Transaction runs fn inside a transaction, rolling back on error or panic.
// It is deliberately not bound to one entity type, so a single transaction can
// span as many models as the unit of work needs.
func (db *DB) Transaction(ctx context.Context, fn func(*Tx) error) error {
	tx, err := db.beginTx(ctx, nil)
	if err != nil {
		return err
	}

	ormTx := &Tx{db: db, tx: tx}
	defer func() {
		if recovered := recover(); recovered != nil {
			_ = ormTx.Rollback()
			panic(recovered)
		}
	}()
	if err := fn(ormTx); err != nil {
		_ = ormTx.Rollback()
		return err
	}
	return ormTx.CommitContext(ctx)
}

// Begin starts a transaction the caller is responsible for finishing.
//
// Transaction is the safer choice and should be preferred: it commits, rolls
// back and handles panics for you. Begin exists for callers that must hand the
// handle around, such as an adapter implementing an external contract.
func (db *DB) Begin(ctx context.Context) (*Tx, error) {
	return db.BeginTx(ctx, nil)
}

func (db *DB) BeginTx(ctx context.Context, opts *sql.TxOptions) (*Tx, error) {
	tx, err := db.beginTx(ctx, opts)
	if err != nil {
		return nil, err
	}
	return &Tx{db: db, tx: tx}, nil
}

// beginTx opens a transaction, dropping any option the dialect cannot
// express. Every path that starts a transaction goes through here, so a
// capability is honoured once rather than at each call site.
func (db *DB) beginTx(ctx context.Context, opts *sql.TxOptions) (*sql.Tx, error) {
	if opts != nil && opts.ReadOnly && !SupportsReadOnlyTransactions(db.dialect) {
		// Copied, never mutated: the caller may reuse the struct, and
		// tenancy hands the same intent in on every request.
		downgraded := *opts
		downgraded.ReadOnly = false
		opts = &downgraded
	}
	return db.db.BeginTx(ctx, opts)
}

// WrapTx returns an ORM transaction over an existing database/sql transaction.
// The caller retains responsibility for committing or rolling it back through
// the returned handle. This supports units of work that must interoperate with
// APIs requiring *sql.Tx while still using typed ORM queries.
func (db *DB) WrapTx(tx *sql.Tx) *Tx {
	return &Tx{db: db, tx: tx}
}

type Tx struct {
	db     *DB
	tx     *sql.Tx
	closed atomic.Bool

	// busy is set while one of the transaction's statements runs: a
	// transaction is one connection, which runs one statement at a time,
	// and a second started meanwhile — from another goroutine — is refused
	// with ErrConcurrentTx rather than left to race. See tx_guard.go.
	busy  atomic.Bool
	guard atomic.Pointer[guardedTx]

	// mu guards afterCommit, savepoints and changes, which a misuse from
	// two goroutines would otherwise race on before ErrConcurrentTx could
	// say so.
	mu          sync.Mutex
	afterCommit []func(context.Context) error

	// tenant is the tenant every query built from this transaction is
	// filtered by, or nil for an unbound transaction. Set only by
	// TenantTx; see tenant.go.
	tenant *TenantBinding

	// savepoints numbers the savepoints a nested orm.Transaction takes, so
	// each has a name of its own. See ambient.go.
	savepoints int

	// changes are held until the commit succeeds, and discarded by a
	// rollback.
	changes []Change
}

// Model and Raw mirror the DB methods so a transaction is a drop-in
// replacement for the connection in any unit of work.
func (tx *Tx) Model[T any]() *Query[T] {
	// Observed by the transaction, not by the handle: a change raised here is
	// held until the commit succeeds. This is the line that makes
	// DB.Observe's after-commit guarantee true, and it is also where
	// tx.Model used to throw the owning transaction away.
	return newQuery[T](tx.db, tx.executor(), tx)
}

// executor returns the transaction, wrapped for logging when one is installed
// and carrying the tenant binding when this transaction has one.
//
// This is the one place tenancy propagates from. Every query, every relation
// handle and every eager load is built from this executor, so a binding
// attached here reaches all of them — which is why adding multi-tenancy did
// not require changing any other signature in this package.
func (tx *Tx) executor() executor {
	return bindTenant(withLogging(tx.guarded(), tx.db.logger), tx.tenant)
}

func (tx *Tx) Raw[T any](query string, args ...any) *RawQuery[T] {
	return &RawQuery[T]{executor: tx.executor(), dialect: tx.db.dialect, db: tx.db, query: query, args: append([]any(nil), args...)}
}

func (tx *Tx) Dialect() Dialect { return tx.db.dialect }

func (tx *Tx) Exec(ctx context.Context, query string, args ...any) (sql.Result, error) {
	if tx.closed.Load() {
		return nil, ErrClosed
	}
	exec := tx.executor()
	args, err := spliced(handle{db: tx.db, exec: exec, sink: tx}, args)
	if err != nil {
		return nil, err
	}
	query, args, err = rebind(tx.db.dialect, query, args)
	if err != nil {
		return nil, err
	}
	result, err := exec.ExecContext(ctx, query, args...)
	if err != nil {
		return nil, tx.db.dialect.ClassifyError(err)
	}
	return result, nil
}

func (tx *Tx) Commit() error {
	return tx.CommitContext(context.Background())
}

func (tx *Tx) CommitContext(ctx context.Context) error {
	if !tx.closed.CompareAndSwap(false, true) {
		return ErrClosed
	}
	if err := tx.tx.Commit(); err != nil {
		return err
	}

	// Observers first, then the callbacks. An observer is the mechanical
	// consequence of the writes — a search index, a cache — and a callback is
	// what this caller wants done afterwards, so the index is up to date
	// before anything is told to go and look at it.
	tx.mu.Lock()
	changes, callbacks := tx.changes, tx.afterCommit
	tx.changes = nil
	tx.mu.Unlock()
	tx.db.dispatch(ctx, changes...)

	// Every callback runs, and their errors are joined rather than the first
	// one returned. Stopping at the first would silently skip the rest, which
	// for work registered after a commit means it simply never happens.
	var failures []error
	for _, callback := range callbacks {
		if err := callback(ctx); err != nil {
			failures = append(failures, err)
		}
	}
	if len(failures) > 0 {
		// Wrapped, because the caller cannot otherwise tell this from a
		// commit failure — and the natural response to a commit failure is to
		// retry the unit of work, which here would apply it twice. The
		// transaction committed; something registered to run afterwards did
		// not.
		return fmt.Errorf("%w: %w", ErrAfterCommit, errors.Join(failures...))
	}
	return nil
}

// AfterCommit registers a callback that runs only once the database commit
// has succeeded. It cannot roll the transaction back.
func (tx *Tx) AfterCommit(callback func(context.Context) error) error {
	if tx.closed.Load() {
		return ErrClosed
	}
	if callback != nil {
		tx.mu.Lock()
		tx.afterCommit = append(tx.afterCommit, callback)
		tx.mu.Unlock()
	}
	return nil
}

// Savepoint marks a point inside the transaction that RollbackTo can return
// to, allowing part of a unit of work to be undone without discarding all of
// it.
//
// Savepoint names cannot be bound as parameters, so they are validated as
// plain identifiers rather than interpolated blindly.
func (tx *Tx) Savepoint(ctx context.Context, name string) error {
	return tx.savepointStatement(ctx, "SAVEPOINT ", name)
}

// RollbackTo undoes everything done since the named savepoint.
func (tx *Tx) RollbackTo(ctx context.Context, name string) error {
	return tx.savepointStatement(ctx, "ROLLBACK TO SAVEPOINT ", name)
}

// ReleaseSavepoint discards a savepoint, keeping the work done since it.
func (tx *Tx) ReleaseSavepoint(ctx context.Context, name string) error {
	return tx.savepointStatement(ctx, "RELEASE SAVEPOINT ", name)
}

func (tx *Tx) savepointStatement(ctx context.Context, keyword, name string) error {
	if tx.closed.Load() {
		return ErrClosed
	}
	if err := CheckIdentifier(name); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, keyword+tx.db.dialect.Quote(name))
	return err
}

func (tx *Tx) Rollback() error {
	if !tx.closed.CompareAndSwap(false, true) {
		return nil
	}
	// Discarded, which is the point: nothing happened, so nothing is
	// announced. A change dispatched here would tell an observer about a row
	// that does not exist.
	tx.mu.Lock()
	tx.changes = nil
	tx.mu.Unlock()
	return tx.tx.Rollback()
}
