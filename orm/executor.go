package orm

import (
	"context"
	"database/sql"

	"lemmego.org/db/stmtcache"
)

// executor is the minimal contract the query compiler needs.
//
// QueryRowContext is deliberately absent: *sql.Row hides its error until Scan,
// which makes it impossible to report failures to a logger. Every read goes
// through QueryContext instead, so instrumentation sees all of them.
type executor interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

var _ executor = (*sql.DB)(nil)
var _ executor = (*sql.Tx)(nil)

// cachedPool runs the handle's statements through its statement cache.
type cachedPool struct {
	pool  *sql.DB
	cache *stmtcache.Cache
}

func (p cachedPool) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return p.cache.ExecContext(ctx, query, args...)
}

func (p cachedPool) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	return p.cache.QueryContext(ctx, query, args...)
}

// cachedTx runs a transaction's statements on the handle's cached ones,
// where the cache already holds them.
type cachedTx struct {
	tx    *sql.Tx
	cache *stmtcache.Cache
}

func (t cachedTx) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return t.cache.TxExecContext(ctx, t.tx, query, args...)
}

func (t cachedTx) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	return t.cache.TxQueryContext(ctx, t.tx, query, args...)
}

// pool runs the handle's statements on the connection pool, with no
// statement cache of the handle's own.
//
// The driver may still have one: pgx, for one, prepares every statement with
// arguments on the connection that runs it and keeps it there. A table
// altered under such a statement — a column added under a SELECT *, a
// column's type changed — makes Postgres refuse its next run with "cached
// plan must not change result type", on each connection holding a copy,
// before anything has executed. pgx forgets the statement as it reports
// that, so outside a transaction the statement is run again, on one
// connection held for the purpose: if that connection had a copy too, the
// first run there clears it and the second succeeds. Inside a transaction
// the error is returned, because Postgres has already aborted it.
type pool struct{ db *sql.DB }

func (p pool) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	result, err := p.db.ExecContext(ctx, query, args...)
	if err == nil || !stmtcache.IsStale(err) {
		return result, err
	}
	conn, connErr := p.db.Conn(ctx)
	if connErr != nil {
		return nil, err
	}
	defer conn.Close()
	for range 2 {
		result, err = conn.ExecContext(ctx, query, args...)
		if err == nil || !stmtcache.IsStale(err) {
			break
		}
	}
	return result, err
}

func (p pool) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	rows, err := p.db.QueryContext(ctx, query, args...)
	if err == nil || !stmtcache.IsStale(err) {
		return rows, err
	}
	conn, connErr := p.db.Conn(ctx)
	if connErr != nil {
		return nil, err
	}
	for range 2 {
		rows, err = conn.QueryContext(ctx, query, args...)
		if err == nil {
			// The held connection goes back to the pool once the caller
			// closes the rows: Close waits for them.
			go conn.Close()
			return rows, nil
		}
		if !stmtcache.IsStale(err) {
			break
		}
	}
	conn.Close()
	return nil, err
}

var _ executor = cachedPool{}
var _ executor = cachedTx{}
var _ executor = pool{}
