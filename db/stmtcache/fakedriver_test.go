package stmtcache

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

// The fake driver stands in for a server, counting what the cache asks of it
// and failing where a test says to. A real server cannot be made to answer
// "cached plan must not change result type" or "max_prepared_stmt_count" on
// cue; these tests need both.

var fakeServers sync.Map // dsn -> *fakeServer
var fakeSeq atomic.Int64

func init() { sql.Register("stmtcache-fake", fakeDriver{}) }

type fakeServer struct {
	mu              sync.Mutex
	prepareAttempts int
	prepares        int
	stmtCloses      int
	stmtQueries     int
	connQueries     int
	connExecs       int

	// prepareErr, stmtErr and connErr, when set, fail a preparation, a
	// prepared execution and an unprepared one for the query they are
	// given.
	prepareErr func(query string) error
	stmtErr    func(query string) error
	connErr    func(query string) error
}

func (s *fakeServer) counts() (prepares, closes, stmtQueries, connQueries int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.prepares, s.stmtCloses, s.stmtQueries, s.connQueries
}

// openFake returns a pool over a new fake server, closed with the test.
func openFake(t *testing.T) (*sql.DB, *fakeServer) {
	t.Helper()
	dsn := fmt.Sprintf("fake-%d", fakeSeq.Add(1))
	server := &fakeServer{}
	fakeServers.Store(dsn, server)
	pool, err := sql.Open("stmtcache-fake", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pool.Close() })
	return pool, server
}

type fakeDriver struct{}

func (fakeDriver) Open(dsn string) (driver.Conn, error) {
	server, ok := fakeServers.Load(dsn)
	if !ok {
		return nil, fmt.Errorf("fake: no server %q", dsn)
	}
	return &fakeConn{server: server.(*fakeServer)}, nil
}

type fakeConn struct{ server *fakeServer }

func (c *fakeConn) Prepare(query string) (driver.Stmt, error) {
	return c.PrepareContext(context.Background(), query)
}

func (c *fakeConn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s := c.server
	s.mu.Lock()
	defer s.mu.Unlock()
	s.prepareAttempts++
	if s.prepareErr != nil {
		if err := s.prepareErr(query); err != nil {
			return nil, err
		}
	}
	s.prepares++
	return &fakeStmt{conn: c, query: query}, nil
}

func (c *fakeConn) Close() error { return nil }

func (c *fakeConn) Begin() (driver.Tx, error) { return fakeTx{}, nil }

func (c *fakeConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s := c.server
	s.mu.Lock()
	s.connQueries++
	connErr := s.connErr
	s.mu.Unlock()
	if connErr != nil {
		if err := connErr(query); err != nil {
			return nil, err
		}
	}
	if want := strings.Count(query, "?"); want != len(args) {
		return nil, fmt.Errorf("fake: %d placeholders, %d arguments", want, len(args))
	}
	return newFakeRows(args), nil
}

func (c *fakeConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c.server.mu.Lock()
	c.server.connExecs++
	c.server.mu.Unlock()
	return driver.RowsAffected(1), nil
}

type fakeTx struct{}

func (fakeTx) Commit() error   { return nil }
func (fakeTx) Rollback() error { return nil }

type fakeStmt struct {
	conn  *fakeConn
	query string
}

func (s *fakeStmt) Close() error {
	server := s.conn.server
	server.mu.Lock()
	server.stmtCloses++
	server.mu.Unlock()
	return nil
}

func (s *fakeStmt) NumInput() int { return strings.Count(s.query, "?") }

func (s *fakeStmt) Exec([]driver.Value) (driver.Result, error) {
	return nil, fmt.Errorf("fake: Exec without a context")
}

func (s *fakeStmt) Query([]driver.Value) (driver.Rows, error) {
	return nil, fmt.Errorf("fake: Query without a context")
}

func (s *fakeStmt) QueryContext(ctx context.Context, args []driver.NamedValue) (driver.Rows, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	server := s.conn.server
	server.mu.Lock()
	server.stmtQueries++
	stmtErr := server.stmtErr
	server.mu.Unlock()
	if stmtErr != nil {
		if err := stmtErr(s.query); err != nil {
			return nil, err
		}
	}
	return newFakeRows(args), nil
}

// fakeRows returns each argument as one row of one column, v.
type fakeRows struct {
	values []driver.Value
	next   int
}

func newFakeRows(args []driver.NamedValue) *fakeRows {
	values := make([]driver.Value, len(args))
	for i, arg := range args {
		values[i] = arg.Value
	}
	return &fakeRows{values: values}
}

func (r *fakeRows) Columns() []string { return []string{"v"} }
func (r *fakeRows) Close() error      { return nil }

func (r *fakeRows) Next(dest []driver.Value) error {
	if r.next >= len(r.values) {
		return io.EOF
	}
	dest[0] = r.values[r.next]
	r.next++
	return nil
}

// pgError carries a SQLSTATE the way lib/pq's and pgx's errors do.
type pgError struct{ state, message string }

func (e *pgError) Error() string    { return "pq: " + e.message }
func (e *pgError) SQLState() string { return e.state }
