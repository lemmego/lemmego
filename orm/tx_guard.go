package orm

import (
	"context"
	"database/sql"
	"errors"
)

// ErrConcurrentTx reports a statement started on a transaction while
// another of its statements was still running — from another goroutine,
// since one goroutine runs its statements one after another. A transaction
// is one connection, and a connection runs one statement at a time: the
// second would interleave with the first's result on the wire (PostgreSQL's
// driver answers "conn busy", MySQL's "busy buffer"), and both would race
// on what the transaction records — the changes its commit announces, its
// AfterCommit callbacks, its savepoints. It is refused before anything is
// sent, and the transaction is left as it was for the statement already
// running.
//
// Typical causes: goroutines handed the context of a transaction (orm.Transaction's ctx,
// a request switched with orm.UseTx) that query at once; an errgroup inside
// a tenant transaction. Run that work one statement after another, or give
// each goroutine a transaction or the connection of its own.
var ErrConcurrentTx = errors.New("orm: a statement was started on a transaction while another of its statements was running; " +
	"a transaction is one connection and runs one statement at a time: run the work one after another, " +
	"or give each goroutine a transaction or the connection of its own")

// guardedTx is a transaction's innermost executor: each statement holds the
// transaction's busy flag while it runs, and one started while the flag is
// held is refused with ErrConcurrentTx.
//
// The flag costs one atomic compare-and-swap and a store per statement, and
// the guard is made once per transaction. A statement run within a read
// that holds the flag already — budget.read holds it from before the query
// until its rows are closed, and runs a budget's setting statements inside
// that — carries the transaction on its context and does not take it again;
// the context is consulted only when the flag is found taken.
type guardedTx struct {
	inner executor
	tx    *Tx
}

// guarded is tx's guard, made on first use.
func (tx *Tx) guarded() *guardedTx {
	if g := tx.guard.Load(); g != nil {
		return g
	}
	var inner executor = tx.tx
	if tx.db.statements != nil {
		inner = cachedTx{tx: tx.tx, cache: tx.db.statements}
	}
	g := &guardedTx{inner: inner, tx: tx}
	if tx.guard.CompareAndSwap(nil, g) {
		return g
	}
	return tx.guard.Load()
}

// heldTxKey marks a context whose read holds a transaction's busy flag.
type heldTxKey struct{}

// enter takes tx's busy flag for a statement made with ctx: acquired says it
// was taken, and is to be released; false with no error means the context's
// read holds it already.
func (tx *Tx) enter(ctx context.Context) (acquired bool, err error) {
	if tx.busy.CompareAndSwap(false, true) {
		return true, nil
	}
	if held, _ := ctx.Value(heldTxKey{}).(*Tx); held == tx {
		return false, nil
	}
	return false, ErrConcurrentTx
}

// releaseTx releases what holdTx took; nil holds nothing.
func releaseTx(tx *Tx) {
	if tx != nil {
		tx.busy.Store(false)
	}
}

func (g *guardedTx) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	acquired, err := g.tx.enter(ctx)
	if err != nil {
		return nil, err
	}
	if acquired {
		defer g.tx.busy.Store(false)
	}
	return g.inner.ExecContext(ctx, query, args...)
}

// QueryContext holds the flag while the statement is sent and its first
// result arrives. A read that goes on to scan the rows holds it until they
// are closed, through holdTx.
func (g *guardedTx) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	acquired, err := g.tx.enter(ctx)
	if err != nil {
		return nil, err
	}
	if acquired {
		defer g.tx.busy.Store(false)
	}
	return g.inner.QueryContext(ctx, query, args...)
}

// guardOf is the transaction guard in exec's chain, if exec runs in a
// transaction of this package's.
func guardOf(exec executor) (*guardedTx, bool) {
	switch wrapped := exec.(type) {
	case *guardedTx:
		return wrapped, true
	case tenantExecutor:
		return guardOf(wrapped.executor)
	case *loggingExecutor:
		return guardOf(wrapped.inner)
	}
	return nil, false
}

// holdTx holds exec's transaction for a whole read — the statement and the
// scan of its rows — and returns the context its statements run with, which
// says they are part of it, and the transaction for releaseTx. Outside a
// transaction it holds nothing.
func holdTx(ctx context.Context, exec executor) (context.Context, *Tx, error) {
	guard, ok := guardOf(exec)
	if !ok {
		return ctx, nil, nil
	}
	acquired, err := guard.tx.enter(ctx)
	if err != nil {
		return nil, nil, err
	}
	if !acquired {
		return ctx, nil, nil
	}
	return context.WithValue(ctx, heldTxKey{}, guard.tx), guard.tx, nil
}

// queryRows runs a read whose rows the caller scans itself, holding exec's
// transaction from the statement until done, which closes the rows.
func queryRows(ctx context.Context, exec executor, query string, args ...any) (rows *sql.Rows, done func(), err error) {
	ctx, held, err := holdTx(ctx, exec)
	if err != nil {
		return nil, nil, err
	}
	rows, err = exec.QueryContext(ctx, query, args...)
	if err != nil {
		releaseTx(held)
		return nil, nil, err
	}
	return rows, func() { rows.Close(); releaseTx(held) }, nil
}
