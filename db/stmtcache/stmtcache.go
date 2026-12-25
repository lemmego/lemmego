// Package stmtcache keeps a bounded set of prepared statements for one
// database/sql pool, so a query the application runs again and again is
// parsed by the server once per connection instead of once per call.
//
// Most drivers run a query that has arguments in two or three steps: prepare
// an unnamed statement, execute it, and (on MySQL) close it. MySQL through
// go-sql-driver/mysql pays a network round trip per step. A statement
// prepared once and kept executes in one. SQLite and libSQL prepare
// in-process, where the saving is the parse alone. Postgres through pgx needs
// none of this — pgx prepares and caches statements on each connection
// itself — so the ORM connector leaves the cache off there unless a size is
// configured.
//
// The cache is vendor-neutral: it uses nothing but database/sql's own
// *sql.Stmt, which prepares lazily on each pool connection that runs it and
// re-prepares on a fresh connection by itself. What this package adds is the
// bound, the reuse across calls, and the cases where reuse would be wrong:
//
//   - Only queries with arguments are cached. A query without arguments goes
//     through the drivers' simple-query path, which is already one round
//     trip, and DDL is not always preparable.
//   - Text holding more than one statement is never prepared: a prepared
//     statement runs only the first, where the driver's own path runs all.
//   - A statement is prepared on the second time its text is seen, not the
//     first, so SQL generated per call — an IN list of varying length, a bulk
//     insert — passes through without evicting the statements that repeat.
//   - The cache holds at most Size statements, least recently used out
//     first. database/sql prepares each on every connection that runs it, so
//     the server holds up to Size × open connections; see DefaultSize.
//   - A statement the server no longer accepts because the schema changed
//     under it (Postgres: "cached plan must not change result type"; MySQL
//     error 1615) is dropped, and the query is run again unprepared — once,
//     and only outside a transaction, where nothing has executed yet. Inside
//     a transaction the error is returned, because Postgres has already
//     aborted the transaction; the statement is dropped either way.
//   - A server that has lost the statements altogether (a transaction-mode
//     connection pooler that does not track prepared statements answers
//     "prepared statement ... does not exist"), or that has run out of room
//     for them (MySQL error 1461, max_prepared_stmt_count), turns the cache
//     off for the rest of the pool's life and runs the query unprepared.
//   - Any schema change made through the lemmego migrator, or DDL executed
//     through a Cache, drops every cached statement (SchemaChanged).
//   - A statement leaving the cache is closed by a goroutine of the cache's
//     own, never by the caller whose query evicted it. Closing a *sql.Stmt
//     takes the lock of every pool connection it was prepared on, and
//     database/sql holds that lock for the whole of a query running there.
//     A caller inside a transaction that closed the statement itself could
//     wait on a connection whose query is waiting on that transaction's row
//     lock — a deadlock the server cannot see, broken only by its lock wait
//     timeout.
//
// Callers see the same rows and the same errors as before: a statement that
// cannot be prepared, or whose preparation fails for any reason, is run the
// way it would have been without the cache, so the error that comes back is
// the driver's own.
package stmtcache

import (
	"container/list"
	"context"
	"database/sql"
	"strings"
	"sync"
	"sync/atomic"
)

// DefaultSize is how many statements a cache keeps unless told otherwise.
//
// It is sized for MySQL, the one server with a hard, server-wide limit:
// max_prepared_stmt_count defaults to 16382 across every client. Each cached
// statement is prepared on every pool connection that runs it, so a pool of
// 100 connections (lemmego's default for MySQL and Postgres) holds at most
// 6400 — leaving room for a second process on the same server. Size a larger
// cache, or more processes, against that limit.
const DefaultSize = 64

// generation counts schema changes in this process. Every cache compares it
// on each lookup and drops its statements when it has moved.
var generation atomic.Uint64

// SchemaChanged tells every cache in the process that the schema may have
// changed, so each drops its prepared statements before its next query.
//
// The migrator calls it after every run. It is process-wide rather than per
// database because a migrator holds a *sql.DB, not a cache, and dropping the
// statements of an unrelated pool costs only a re-prepare.
func SchemaChanged() { generation.Add(1) }

// Cache is a bounded set of prepared statements over one pool. It is safe
// for concurrent use. The zero value is not usable; call New.
type Cache struct {
	db   *sql.DB
	size int

	mu      sync.Mutex
	entries map[string]*entry
	lru     list.List // of *entry, most recently used at the front
	// seen holds texts run once and not yet prepared: a text is prepared the
	// second time it arrives. Cleared when it reaches 4 × size.
	seen   map[string]struct{}
	gen    uint64
	closed bool

	// off is set when the server has shown it cannot keep statements for us.
	// Read without the lock on every call.
	off atomic.Bool

	// Statements to close wait in pending for the closer, one goroutine
	// started when there is something to close and gone when there is not.
	// closeMu is never held while a statement closes, so handing one over
	// cannot wait on a connection; mu is never taken by the closer at all.
	closeMu       sync.Mutex
	pending       []*sql.Stmt
	closerRunning bool
	closerIdle    sync.Cond // on closeMu; signalled as the closer stops
	closeErr      error     // the first close that failed, for Close
}

type entry struct {
	query string
	// stmt is nil for a text the driver refused to prepare but ran without
	// complaint: it runs unprepared from then on, without a wasted attempt.
	stmt    *sql.Stmt
	elem    *list.Element
	refs    int
	evicted bool
}

// New returns a cache of at most size statements over db. A size of zero or
// less is DefaultSize.
func New(db *sql.DB, size int) *Cache {
	if size <= 0 {
		size = DefaultSize
	}
	c := &Cache{
		db:      db,
		size:    size,
		entries: make(map[string]*entry),
		seen:    make(map[string]struct{}),
		gen:     generation.Load(),
	}
	c.closerIdle.L = &c.closeMu
	return c
}

// Size is the most statements the cache keeps.
func (c *Cache) Size() int { return c.size }

// Len is how many statements the cache holds now, after any schema change
// announced since it last looked.
func (c *Cache) Len() int {
	c.mu.Lock()
	closing := c.syncGenerationLocked()
	n := len(c.entries)
	c.mu.Unlock()
	c.closeLater(closing...)
	return n
}

// Enabled reports whether the cache is still preparing statements: false
// once it is closed, or once the server has shown it cannot keep them.
func (c *Cache) Enabled() bool {
	if c.off.Load() {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return !c.closed
}

// QueryContext runs query on the pool, through a cached statement when it
// can. It behaves as (*sql.DB).QueryContext.
func (c *Cache) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	if !cacheable(query, args) || c.off.Load() {
		return c.db.QueryContext(ctx, query, args...)
	}
	e, prepared := c.acquire(ctx, query, true)
	if e == nil {
		rows, err := c.db.QueryContext(ctx, query, args...)
		if err == nil && prepared {
			// The driver would not prepare it, yet it ran: remember that,
			// so the next call does not try again.
			c.unpreparable(query)
		}
		return rows, err
	}
	rows, err := e.stmt.QueryContext(ctx, args...)
	// Released before the rows are read. Should the statement be closed
	// while they are open, database/sql finishes that close when the caller
	// closes the rows, on the caller's goroutine; a transaction's rows
	// belong to its own statement, so this happens only here, outside one.
	c.release(e)
	if err == nil {
		return rows, nil
	}
	if c.recover(e, err) {
		return c.db.QueryContext(ctx, query, args...)
	}
	return rows, err
}

// ExecContext runs query on the pool unprepared, as (*sql.DB).ExecContext.
// Writes are not cached; DDL run here drops every cached statement.
func (c *Cache) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	result, err := c.db.ExecContext(ctx, query, args...)
	if isDDL(query) {
		SchemaChanged()
	}
	return result, err
}

// TxQueryContext runs query on tx, through a statement the cache already
// holds when it has one. A transaction never prepares a statement for the
// cache: preparing on the pool would need a second connection while the
// transaction holds one, which deadlocks a pool at its limit.
func (c *Cache) TxQueryContext(ctx context.Context, tx *sql.Tx, query string, args ...any) (*sql.Rows, error) {
	if !cacheable(query, args) || c.off.Load() {
		return tx.QueryContext(ctx, query, args...)
	}
	e, _ := c.acquire(ctx, query, false)
	if e == nil {
		return tx.QueryContext(ctx, query, args...)
	}
	// StmtContext reuses the statement where it is already prepared on the
	// transaction's connection, and prepares it there otherwise; either way
	// it stays in the pool statement for later transactions.
	stmt := tx.StmtContext(ctx, e.stmt)
	rows, err := stmt.QueryContext(ctx, args...)
	// Closed now rather than at commit, so a long transaction does not
	// accumulate one per query. The rows do not need it: the driver
	// statement belongs to the pool statement. Closing it here is safe on the
	// caller's goroutine: it touches no connection while the reference this
	// call holds keeps the pool statement open, which is why it comes before
	// release.
	_ = stmt.Close()
	c.release(e)
	if err == nil {
		return rows, nil
	}
	if c.recover(e, err) && isArgumentCount(err) {
		// Refused by database/sql before anything reached the server, so
		// the transaction is intact and the driver's own error is one call
		// away.
		return tx.QueryContext(ctx, query, args...)
	}
	return rows, err
}

// TxExecContext runs query on tx unprepared, as (*sql.Tx).ExecContext. DDL
// run here drops every cached statement.
func (c *Cache) TxExecContext(ctx context.Context, tx *sql.Tx, query string, args ...any) (sql.Result, error) {
	result, err := tx.ExecContext(ctx, query, args...)
	if isDDL(query) {
		SchemaChanged()
	}
	return result, err
}

// Invalidate drops every cached statement. Statements in use close when
// their last caller is done with them.
func (c *Cache) Invalidate() {
	c.mu.Lock()
	closing := c.evictAllLocked()
	c.mu.Unlock()
	c.closeLater(closing...)
}

// Close drops every statement and stops caching; later calls run
// unprepared. It returns once every statement the cache has let go of is
// closed, waiting for any query still running on a connection one was
// prepared on; a statement still in use closes when its caller is done. It
// does not close the pool. It is safe to call twice.
func (c *Cache) Close() error {
	c.mu.Lock()
	c.closed = true
	closing := c.evictAllLocked()
	c.mu.Unlock()
	c.closeLater(closing...)
	return c.waitForCloses()
}

// acquire returns the cached statement for query, holding a reference the
// caller gives back with release. With prepare false it only looks. A nil
// entry means run the query unprepared; prepared reports that a preparation
// was attempted and failed, so the caller can record the outcome.
func (c *Cache) acquire(ctx context.Context, query string, prepare bool) (e *entry, prepareFailed bool) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil, false
	}
	closing := c.syncGenerationLocked()
	if found, ok := c.entries[query]; ok {
		c.lru.MoveToFront(found.elem)
		if found.stmt == nil {
			c.mu.Unlock()
			c.closeLater(closing...)
			return nil, false
		}
		found.refs++
		c.mu.Unlock()
		c.closeLater(closing...)
		return found, false
	}
	if !prepare {
		c.mu.Unlock()
		c.closeLater(closing...)
		return nil, false
	}
	if _, ok := c.seen[query]; !ok {
		if len(c.seen) >= 4*c.size {
			clear(c.seen)
		}
		c.seen[query] = struct{}{}
		c.mu.Unlock()
		c.closeLater(closing...)
		return nil, false
	}
	gen := c.gen
	c.mu.Unlock()
	c.closeLater(closing...)

	stmt, err := c.db.PrepareContext(ctx, query)
	if err != nil {
		// Whatever the reason — the driver cannot prepare this text, the
		// text is wrong, the context ended — the caller runs it unprepared
		// and gets the driver's own answer.
		return nil, true
	}

	c.mu.Lock()
	if c.closed || c.off.Load() || c.gen != gen || generation.Load() != gen {
		// Closed, turned off or invalidated while preparing: this statement
		// may predate a schema change, so it is not kept.
		c.mu.Unlock()
		c.closeLater(stmt)
		return nil, false
	}
	if found, ok := c.entries[query]; ok && found.stmt != nil {
		// Another caller prepared it first.
		c.lru.MoveToFront(found.elem)
		found.refs++
		c.mu.Unlock()
		c.closeLater(stmt)
		return found, false
	} else if ok {
		c.removeLocked(found)
	}
	delete(c.seen, query)
	e = &entry{query: query, stmt: stmt, refs: 1}
	e.elem = c.lru.PushFront(e)
	c.entries[query] = e
	closing = c.trimLocked()
	c.mu.Unlock()
	c.closeLater(closing...)
	return e, false
}

// release gives back a reference from acquire, closing the statement if it
// was evicted while in use.
func (c *Cache) release(e *entry) {
	c.mu.Lock()
	e.refs--
	closeNow := e.evicted && e.refs == 0
	c.mu.Unlock()
	if closeNow {
		c.closeLater(e.stmt)
	}
}

// unpreparable records a text the driver would not prepare but ran.
func (c *Cache) unpreparable(query string) {
	c.mu.Lock()
	if _, ok := c.entries[query]; ok || c.closed {
		c.mu.Unlock()
		return
	}
	delete(c.seen, query)
	e := &entry{query: query}
	e.elem = c.lru.PushFront(e)
	c.entries[query] = e
	closing := c.trimLocked()
	c.mu.Unlock()
	c.closeLater(closing...)
}

// recover handles a failed execution of a cached statement, reporting
// whether the failure was the cache's doing and the query can be run again
// unprepared — which the caller does only where nothing has executed.
func (c *Cache) recover(e *entry, err error) bool {
	switch classify(err) {
	case stale:
		c.mu.Lock()
		if current, ok := c.entries[e.query]; ok && current == e {
			c.removeLocked(e)
		}
		closeNow := e.evicted && e.refs == 0
		c.mu.Unlock()
		if closeNow {
			c.closeLater(e.stmt)
		}
		return true
	case lost, exhausted:
		c.off.Store(true)
		c.Invalidate()
		return true
	case argumentCount:
		return true
	}
	return false
}

// syncGenerationLocked drops every statement if the schema has changed since
// this cache last looked, returning what to close once unlocked.
func (c *Cache) syncGenerationLocked() []*sql.Stmt {
	if current := generation.Load(); current != c.gen {
		c.gen = current
		return c.evictAllLocked()
	}
	return nil
}

// trimLocked evicts from the back until the cache fits its size.
func (c *Cache) trimLocked() []*sql.Stmt {
	var closing []*sql.Stmt
	for len(c.entries) > c.size {
		back := c.lru.Back()
		if back == nil {
			break
		}
		if stmt := c.removeLocked(back.Value.(*entry)); stmt != nil {
			closing = append(closing, stmt)
		}
	}
	return closing
}

// removeLocked takes e out of the cache, returning its statement when it can
// be closed now; an entry still in use is closed by its last release.
func (c *Cache) removeLocked(e *entry) *sql.Stmt {
	delete(c.entries, e.query)
	c.lru.Remove(e.elem)
	e.evicted = true
	if e.stmt != nil && e.refs == 0 {
		return e.stmt
	}
	return nil
}

func (c *Cache) evictAllLocked() []*sql.Stmt {
	var closing []*sql.Stmt
	for _, e := range c.entries {
		if stmt := c.removeLocked(e); stmt != nil {
			closing = append(closing, stmt)
		}
	}
	clear(c.seen)
	return closing
}

// closeLater hands stmts to the closer, starting it if it is not running.
// It never waits on a connection: the caller may be inside a transaction
// holding row locks, and closing a statement waits for every query running
// on a connection the statement was prepared on — a query that may itself be
// waiting on those locks.
func (c *Cache) closeLater(stmts ...*sql.Stmt) {
	if len(stmts) == 0 {
		return
	}
	c.closeMu.Lock()
	c.pending = append(c.pending, stmts...)
	start := !c.closerRunning
	c.closerRunning = true
	c.closeMu.Unlock()
	if start {
		go c.closeLoop()
	}
}

// closeLoop closes pending statements until there are none, then stops. One
// runs at a time per cache; a statement waiting on a busy connection holds
// up the ones behind it, not the cache.
func (c *Cache) closeLoop() {
	for {
		c.closeMu.Lock()
		batch := c.pending
		c.pending = nil
		if len(batch) == 0 {
			c.closerRunning = false
			c.closerIdle.Broadcast()
			c.closeMu.Unlock()
			return
		}
		c.closeMu.Unlock()
		for _, stmt := range batch {
			if err := stmt.Close(); err != nil {
				c.closeMu.Lock()
				if c.closeErr == nil {
					c.closeErr = err
				}
				c.closeMu.Unlock()
			}
		}
	}
}

// waitForCloses returns once every statement handed to the closer is
// closed, with the first error a close returned since it last reported one.
func (c *Cache) waitForCloses() error {
	c.closeMu.Lock()
	defer c.closeMu.Unlock()
	for c.closerRunning {
		c.closerIdle.Wait()
	}
	err := c.closeErr
	c.closeErr = nil
	return err
}

// cacheable reports whether query may run through a prepared statement.
func cacheable(query string, args []any) bool {
	if len(args) == 0 {
		return false
	}
	// A ';' before the end means more than one statement, or a literal that
	// holds one; either way it runs the driver's way.
	trimmed := strings.TrimRight(query, " \t\r\n;")
	return strings.IndexByte(trimmed, ';') < 0
}

// isDDL reports whether query changes the schema, by its first keyword.
func isDDL(query string) bool {
	trimmed := strings.TrimLeft(query, " \t\r\n(")
	end := strings.IndexAny(trimmed, " \t\r\n")
	if end < 0 {
		end = len(trimmed)
	}
	switch strings.ToUpper(trimmed[:end]) {
	case "ALTER", "DROP", "CREATE", "RENAME":
		return true
	}
	return false
}
