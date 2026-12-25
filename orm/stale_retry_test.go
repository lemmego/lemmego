package orm

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
)

// staleError is how pgx reports Postgres refusing a statement it cached on
// the connection before the table changed under it.
var staleError = errors.New("ERROR: cached plan must not change result type (SQLSTATE 0A000)")

// staleDriver hands out connections that each refuse their first statement
// as stale, as every connection holding a cached copy does after an ALTER
// TABLE, and run it from then on — pgx forgets the statement as it reports
// the error.
type staleDriver struct {
	mu    sync.Mutex
	conns []*staleConn
}

func (d *staleDriver) Open(string) (driver.Conn, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	c := &staleConn{}
	d.conns = append(d.conns, c)
	return c, nil
}

type staleConn struct {
	stale    bool
	executed int
}

func (c *staleConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("no prepare") }
func (c *staleConn) Close() error                        { return nil }
func (c *staleConn) Begin() (driver.Tx, error)           { return staleTx{}, nil }

func (c *staleConn) QueryContext(context.Context, string, []driver.NamedValue) (driver.Rows, error) {
	if c.stale {
		c.stale = false
		return nil, staleError
	}
	c.executed++
	return &fakeRows{columns: []string{"id"}, data: [][]driver.Value{{int64(7)}}}, nil
}

func (c *staleConn) ExecContext(context.Context, string, []driver.NamedValue) (driver.Result, error) {
	if c.stale {
		c.stale = false
		return nil, staleError
	}
	c.executed++
	return fakeExecResult{}, nil
}

type staleTx struct{}

func (staleTx) Commit() error   { return nil }
func (staleTx) Rollback() error { return nil }

type staleRow struct{ ID int64 }

// openStaleDB opens a pool of three connections, opens all three, and then
// marks each as holding a stale statement.
func openStaleDB(t *testing.T) (*DB, *staleDriver) {
	t.Helper()
	d := &staleDriver{}
	name := fmt.Sprintf("orm_stale_%d", fakeDriverSequence.Add(1))
	sql.Register(name, d)
	sqlDB, err := sql.Open(name, "")
	if err != nil {
		t.Fatal(err)
	}
	sqlDB.SetMaxOpenConns(3)
	sqlDB.SetMaxIdleConns(3)
	t.Cleanup(func() { sqlDB.Close() })
	ctx := context.Background()
	var held []*sql.Conn
	for range 3 {
		conn, err := sqlDB.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		held = append(held, conn)
	}
	for _, conn := range held {
		conn.Close()
	}
	for _, c := range d.conns {
		c.stale = true
	}
	// No cache of the handle's own: what is under test is the driver's.
	return Open(sqlDB, Postgres(), WithStatementCache(0)), d
}

// Outside a transaction, a statement refused because the schema changed
// under the driver's cached copy is run again until it runs, on every
// connection that held a copy.
func TestAStaleStatementIsRunAgainOutsideATransaction(t *testing.T) {
	db, d := openStaleDB(t)
	ctx := context.Background()
	for range 6 {
		rows, err := db.Raw[staleRow](`SELECT * FROM t WHERE id = $1`, 7).All(ctx)
		if err != nil {
			t.Fatalf("a read after the schema changed: %v", err)
		}
		if len(rows) != 1 || rows[0].ID != 7 {
			t.Fatalf("read %+v", rows)
		}
	}
	for _, c := range d.conns {
		c.stale = true
	}
	for range 6 {
		if _, err := db.Exec(ctx, `UPDATE t SET n = n + 1 WHERE id = $1`, 7); err != nil {
			t.Fatalf("a write after the schema changed: %v", err)
		}
	}
}

// Inside a transaction Postgres has aborted it by the time it answers, so
// the error is the caller's.
func TestAStaleStatementInATransactionIsReturned(t *testing.T) {
	db, _ := openStaleDB(t)
	err := db.Transaction(context.Background(), func(tx *Tx) error {
		_, err := tx.Raw[staleRow](`SELECT * FROM t WHERE id = $1`, 7).All(context.Background())
		return err
	})
	if err == nil || !strings.Contains(err.Error(), "cached plan must not change result type") {
		t.Fatalf("a stale statement in a transaction returned %v", err)
	}
}

// Postgres's driver caches statements itself, so the handle keeps none of
// its own there unless asked; every other dialect gets the default cache.
func TestTheStatementCacheIsOffByDefaultOnPostgres(t *testing.T) {
	name := fmt.Sprintf("orm_stale_%d", fakeDriverSequence.Add(1))
	sql.Register(name, &staleDriver{})
	sqlDB, err := sql.Open(name, "")
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	if db := Open(sqlDB, Postgres()); db.StatementCache() != nil {
		t.Error("Postgres has a statement cache by default")
	}
	if db := Open(sqlDB, Postgres(), WithStatementCache(8)); db.StatementCache() == nil || db.StatementCache().Size() != 8 {
		t.Error("WithStatementCache(8) did not turn the cache on for Postgres")
	}
	if db := Open(sqlDB, MySQL()); db.StatementCache() == nil {
		t.Error("MySQL lost its statement cache")
	}
	if db := Open(sqlDB, MySQL(), WithDialect(Postgres())); db.StatementCache() != nil {
		t.Error("the default followed the dialect Open was given, not the one WithDialect set")
	}
}
