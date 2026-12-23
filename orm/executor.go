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

var _ executor = cachedPool{}
var _ executor = cachedTx{}
