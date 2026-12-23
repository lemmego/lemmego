package stmtcache

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"testing"
)

// query runs q through c and reads every row, failing the test on error.
func query(t *testing.T, c *Cache, q string, args ...any) []int64 {
	t.Helper()
	values, err := queryErr(c, q, args...)
	if err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return values
}

func queryErr(c *Cache, q string, args ...any) ([]int64, error) {
	rows, err := c.QueryContext(context.Background(), q, args...)
	if err != nil {
		return nil, err
	}
	return readRows(rows)
}

func readRows(rows *sql.Rows) ([]int64, error) {
	defer rows.Close()
	var values []int64
	for rows.Next() {
		var v int64
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		values = append(values, v)
	}
	return values, rows.Err()
}

func TestRepeatedQueryIsPreparedOnceOnItsSecondRun(t *testing.T) {
	pool, server := openFake(t)
	pool.SetMaxOpenConns(1)
	cache := New(pool, 8)

	for i := range 5 {
		got := query(t, cache, "SELECT v FROM t WHERE id = ?", int64(i))
		if len(got) != 1 || got[0] != int64(i) {
			t.Fatalf("run %d: rows %v, want [%d]", i, got, i)
		}
	}
	prepares, _, stmtQueries, connQueries := server.counts()
	if prepares != 1 {
		t.Errorf("prepared %d times, want 1", prepares)
	}
	if connQueries != 1 || stmtQueries != 4 {
		t.Errorf("ran %d unprepared and %d prepared, want 1 and 4: the first run is unprepared, the rest reuse the statement", connQueries, stmtQueries)
	}
	if cache.Len() != 1 {
		t.Errorf("cache holds %d statements, want 1", cache.Len())
	}
}

func TestQueriesThatAreNotCached(t *testing.T) {
	for _, tc := range []struct {
		name  string
		query string
		args  []any
	}{
		{"no arguments", "SELECT 1", nil},
		{"several statements", "INSERT INTO t VALUES (?); SELECT v FROM t WHERE id = ?", []any{int64(1), int64(2)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool, server := openFake(t)
			cache := New(pool, 8)
			for range 3 {
				if _, err := queryErr(cache, tc.query, tc.args...); err != nil {
					t.Fatal(err)
				}
			}
			if prepares, _, _, connQueries := server.counts(); prepares != 0 || connQueries != 3 {
				t.Fatalf("prepared %d and ran %d unprepared, want 0 and 3", prepares, connQueries)
			}
		})
	}

	t.Run("a trailing semicolon is one statement", func(t *testing.T) {
		pool, server := openFake(t)
		cache := New(pool, 8)
		for range 3 {
			query(t, cache, "SELECT v FROM t WHERE id = ?;", int64(1))
		}
		if prepares, _, _, _ := server.counts(); prepares != 1 {
			t.Fatalf("prepared %d times, want 1", prepares)
		}
	})
}

func TestTheCacheIsBoundedAndClosesWhatItEvicts(t *testing.T) {
	pool, server := openFake(t)
	pool.SetMaxOpenConns(1)
	cache := New(pool, 2)

	for _, q := range []string{"SELECT v FROM a WHERE id = ?", "SELECT v FROM b WHERE id = ?", "SELECT v FROM c WHERE id = ?"} {
		query(t, cache, q, int64(1))
		query(t, cache, q, int64(1))
	}
	if cache.Len() != 2 {
		t.Fatalf("cache holds %d statements, want its size, 2", cache.Len())
	}
	prepares, closes, _, _ := server.counts()
	if prepares != 3 || closes != 1 {
		t.Fatalf("prepared %d and closed %d, want 3 and 1: the least recently used statement is closed as it leaves", prepares, closes)
	}
	cache.mu.Lock()
	_, kept := cache.entries["SELECT v FROM a WHERE id = ?"]
	cache.mu.Unlock()
	if kept {
		t.Fatal("the least recently used statement is still cached")
	}
}

// SQL generated per call — an IN list of varying length — must not push the
// statements that repeat out of the cache.
func TestOneOffTextsDoNotEvictRepeatedOnes(t *testing.T) {
	pool, _ := openFake(t)
	cache := New(pool, 2)
	hot := "SELECT v FROM t WHERE id = ?"
	query(t, cache, hot, int64(1))
	query(t, cache, hot, int64(1))
	for n := 1; n <= 50; n++ {
		q := "SELECT v FROM t WHERE id IN (?" + repeat(",?", n-1) + ")"
		args := make([]any, n)
		for i := range args {
			args[i] = int64(i)
		}
		if _, err := queryErr(cache, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	cache.mu.Lock()
	_, kept := cache.entries[hot]
	cache.mu.Unlock()
	if !kept {
		t.Fatal("fifty one-off texts evicted the statement that repeats")
	}
}

func repeat(s string, n int) string {
	out := ""
	for range n {
		out += s
	}
	return out
}

// A statement evicted while a caller is using it is closed when that caller
// is done, not under it.
func TestAStatementInUseIsClosedByItsLastCaller(t *testing.T) {
	pool, server := openFake(t)
	cache := New(pool, 1)
	q := "SELECT v FROM t WHERE id = ?"
	query(t, cache, q, int64(1))
	query(t, cache, q, int64(1))

	e, _ := cache.acquire(context.Background(), q, true)
	if e == nil {
		t.Fatal("no cached statement to hold")
	}
	cache.Invalidate()
	if _, closes, _, _ := server.counts(); closes != 0 {
		t.Fatalf("a statement in use was closed under its caller (%d closes)", closes)
	}
	rows, err := e.stmt.QueryContext(context.Background(), int64(1))
	if err != nil {
		t.Fatalf("the held statement no longer runs: %v", err)
	}
	rows.Close()
	cache.release(e)
	if _, closes, _, _ := server.counts(); closes != 1 {
		t.Fatalf("closed %d statements after the last caller let go, want 1", closes)
	}
}

func TestAStaleStatementIsDroppedAndTheQueryRunsAgain(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"postgres", &pgError{state: "0A000", message: "cached plan must not change result type"}},
		{"mysql", errors.New("Error 1615 (HY000): Prepared statement needs to be re-prepared")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool, server := openFake(t)
			pool.SetMaxOpenConns(1)
			cache := New(pool, 8)
			q := "SELECT v FROM t WHERE id = ?"
			query(t, cache, q, int64(1))
			query(t, cache, q, int64(1))

			var failed bool
			server.mu.Lock()
			server.stmtErr = func(string) error {
				if failed {
					return nil
				}
				failed = true
				return tc.err
			}
			server.mu.Unlock()

			got := query(t, cache, q, int64(7))
			if len(got) != 1 || got[0] != 7 {
				t.Fatalf("rows %v, want [7]", got)
			}
			if !failed {
				t.Fatal("the stale statement was never run")
			}
			if cache.Len() != 0 {
				t.Fatalf("the stale statement is still cached (%d)", cache.Len())
			}
			if _, closes, _, _ := server.counts(); closes != 1 {
				t.Fatalf("closed %d statements, want the stale one", closes)
			}

			// And it is prepared afresh, on its second sighting again.
			query(t, cache, q, int64(1))
			query(t, cache, q, int64(1))
			if prepares, _, _, _ := server.counts(); prepares != 2 {
				t.Fatalf("prepared %d times, want 2", prepares)
			}
		})
	}
}

// Postgres aborts a transaction on any error, so a stale statement inside one
// cannot be retried: the error is the caller's, and the statement is dropped
// so the next transaction does not meet it.
func TestAStaleStatementInATransactionReturnsTheErrorAndIsDropped(t *testing.T) {
	pool, server := openFake(t)
	pool.SetMaxOpenConns(1)
	cache := New(pool, 8)
	q := "SELECT v FROM t WHERE id = ?"
	query(t, cache, q, int64(1))
	query(t, cache, q, int64(1))

	stale := &pgError{state: "0A000", message: "cached plan must not change result type"}
	server.mu.Lock()
	server.stmtErr = func(string) error { return stale }
	server.mu.Unlock()

	tx, err := pool.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	_, err = cache.TxQueryContext(context.Background(), tx, q, int64(1))
	if !errors.Is(err, stale) {
		t.Fatalf("error %v, want the server's own", err)
	}
	if cache.Len() != 0 {
		t.Fatal("the stale statement is still cached")
	}
	if _, _, _, connQueries := server.counts(); connQueries != 1 {
		t.Fatalf("the query was retried inside the transaction (%d unprepared runs)", connQueries)
	}
}

func TestAServerThatLosesStatementsTurnsTheCacheOff(t *testing.T) {
	for _, tc := range []struct {
		name    string
		err     error
		onStmts bool
	}{
		{"postgres statement gone", &pgError{state: "26000", message: `prepared statement "1" does not exist`}, true},
		{"mysql unknown handler", errors.New("Error 1243 (HY000): Unknown prepared statement handler (1) given to mysqld_stmt_execute"), true},
		{"mysql out of statements", errors.New("Error 1461 (42000): Can't create more than max_prepared_stmt_count statements (current value: 16382)"), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool, server := openFake(t)
			pool.SetMaxOpenConns(1)
			cache := New(pool, 8)
			q := "SELECT v FROM t WHERE id = ?"
			query(t, cache, q, int64(1))
			query(t, cache, q, int64(1))

			server.mu.Lock()
			server.stmtErr = func(string) error { return tc.err }
			server.mu.Unlock()

			got := query(t, cache, q, int64(3))
			if len(got) != 1 || got[0] != 3 {
				t.Fatalf("rows %v, want [3]", got)
			}
			if cache.Enabled() {
				t.Fatal("the cache is still on")
			}
			if cache.Len() != 0 {
				t.Fatal("the cache still holds statements")
			}
			for range 3 {
				query(t, cache, q, int64(1))
			}
			if prepares, _, _, _ := server.counts(); prepares != 1 {
				t.Fatalf("prepared %d times, want only the first", prepares)
			}
		})
	}
}

// A text the driver will not prepare, but runs, is remembered: preparing it
// again on every call would add a round trip the cache exists to remove.
func TestAnUnpreparableTextIsRemembered(t *testing.T) {
	pool, server := openFake(t)
	cache := New(pool, 8)
	server.prepareErr = func(string) error { return errors.New("fake: this statement cannot be prepared") }
	q := "SHOW v WHERE id = ?"
	for range 5 {
		query(t, cache, q, int64(1))
	}
	server.mu.Lock()
	attempts := server.prepareAttempts
	server.mu.Unlock()
	if attempts != 1 {
		t.Fatalf("tried to prepare %d times, want 1", attempts)
	}
}

var errNoTable = errors.New(`relation "missing" does not exist`)

type wrappedError struct{ cause error }

func (e *wrappedError) Error() string { return "fake: " + e.cause.Error() }
func (e *wrappedError) Unwrap() error { return e.cause }

// A failure to prepare yields the error the query would have met unprepared,
// wrapped exactly as the driver wraps it.
func TestAFailingQueryReturnsTheDriversOwnError(t *testing.T) {
	pool, server := openFake(t)
	cache := New(pool, 8)
	server.prepareErr = func(string) error { return errors.New("fake: prepare refused") }
	server.connErr = func(string) error { return &wrappedError{cause: errNoTable} }
	q := "SELECT v FROM missing WHERE id = ?"
	for range 3 {
		_, err := queryErr(cache, q, int64(1))
		var wrapped *wrappedError
		if !errors.As(err, &wrapped) || !errors.Is(err, errNoTable) {
			t.Fatalf("error %v (%T), want the unprepared query's wrapped error", err, err)
		}
	}
	// Nothing ran successfully, so nothing is remembered as unpreparable: a
	// migration may yet create the table.
	if cache.Len() != 0 {
		t.Fatalf("a failing text was cached (%d)", cache.Len())
	}
}

func TestAWrongArgumentCountIsReportedByTheDriver(t *testing.T) {
	pool, _ := openFake(t)
	cache := New(pool, 8)
	q := "SELECT v FROM t WHERE id = ? AND k = ?"
	query(t, cache, q, int64(1), int64(2))
	query(t, cache, q, int64(1), int64(2))
	_, err := queryErr(cache, q, int64(1))
	if err == nil || err.Error() != "fake: 2 placeholders, 1 arguments" {
		t.Fatalf("error %v, want the driver's", err)
	}

	tx, err := pool.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	_, err = cache.TxQueryContext(context.Background(), tx, q, int64(1))
	if err == nil || err.Error() != "fake: 2 placeholders, 1 arguments" {
		t.Fatalf("in a transaction: error %v, want the driver's", err)
	}
}

func TestACancelledContextIsReportedAsSuch(t *testing.T) {
	pool, _ := openFake(t)
	cache := New(pool, 8)
	q := "SELECT v FROM t WHERE id = ?"
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for range 3 {
		if _, err := cache.QueryContext(ctx, q, int64(1)); !errors.Is(err, context.Canceled) {
			t.Fatalf("error %v, want context.Canceled", err)
		}
	}
	query(t, cache, q, int64(1))
	query(t, cache, q, int64(1))
	if _, err := cache.QueryContext(ctx, q, int64(1)); !errors.Is(err, context.Canceled) {
		t.Fatalf("cached: error %v, want context.Canceled", err)
	}
}

func TestASchemaChangeDropsEveryStatement(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(t *testing.T, cache *Cache, pool *sql.DB)
	}{
		{"SchemaChanged", func(*testing.T, *Cache, *sql.DB) { SchemaChanged() }},
		{"DDL through the cache", func(t *testing.T, cache *Cache, _ *sql.DB) {
			if _, err := cache.ExecContext(context.Background(), "  alter TABLE t ADD COLUMN w int"); err != nil {
				t.Fatal(err)
			}
		}},
		{"DDL in a transaction", func(t *testing.T, cache *Cache, pool *sql.DB) {
			tx, err := pool.Begin()
			if err != nil {
				t.Fatal(err)
			}
			if _, err := cache.TxExecContext(context.Background(), tx, "DROP TABLE t"); err != nil {
				t.Fatal(err)
			}
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool, server := openFake(t)
			pool.SetMaxOpenConns(1)
			cache := New(pool, 8)
			q := "SELECT v FROM t WHERE id = ?"
			query(t, cache, q, int64(1))
			query(t, cache, q, int64(1))
			tc.change(t, cache, pool)
			query(t, cache, q, int64(1))
			if _, closes, _, _ := server.counts(); closes != 1 {
				t.Fatalf("closed %d statements after the schema changed, want 1", closes)
			}
		})
	}

	t.Run("a write is not a schema change", func(t *testing.T) {
		pool, server := openFake(t)
		cache := New(pool, 8)
		q := "SELECT v FROM t WHERE id = ?"
		query(t, cache, q, int64(1))
		query(t, cache, q, int64(1))
		if _, err := cache.ExecContext(context.Background(), "UPDATE t SET created = 1 WHERE id = ?", int64(1)); err != nil {
			t.Fatal(err)
		}
		query(t, cache, q, int64(1))
		if _, closes, _, _ := server.counts(); closes != 0 {
			t.Fatalf("an UPDATE closed %d statements", closes)
		}
	})
}

func TestATransactionUsesCachedStatementsButNeverPreparesOne(t *testing.T) {
	pool, server := openFake(t)
	pool.SetMaxOpenConns(1)
	cache := New(pool, 8)
	warm := "SELECT v FROM t WHERE id = ?"
	query(t, cache, warm, int64(1))
	query(t, cache, warm, int64(1))

	tx, err := pool.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	for i := range 3 {
		rows, err := cache.TxQueryContext(context.Background(), tx, warm, int64(i))
		if err != nil {
			t.Fatal(err)
		}
		if got, err := readRows(rows); err != nil || len(got) != 1 || got[0] != int64(i) {
			t.Fatalf("rows %v, %v", got, err)
		}
		cold := fmt.Sprintf("SELECT v FROM t%d WHERE id = ?", i)
		for range 2 {
			rows, err := cache.TxQueryContext(context.Background(), tx, cold, int64(i))
			if err != nil {
				t.Fatal(err)
			}
			rows.Close()
		}
	}
	prepares, _, stmtQueries, connQueries := server.counts()
	if prepares != 1 {
		t.Fatalf("prepared %d statements; a transaction must not prepare for the cache (one connection, held by the transaction)", prepares)
	}
	if stmtQueries != 1+3 || connQueries != 1+6 {
		t.Fatalf("ran %d prepared and %d unprepared, want 4 and 7", stmtQueries, connQueries)
	}
}

func TestCloseClosesEveryStatementAndStopsCaching(t *testing.T) {
	pool, server := openFake(t)
	cache := New(pool, 8)
	for _, q := range []string{"SELECT v FROM a WHERE id = ?", "SELECT v FROM b WHERE id = ?"} {
		query(t, cache, q, int64(1))
		query(t, cache, q, int64(1))
	}
	if err := cache.Close(); err != nil {
		t.Fatal(err)
	}
	if err := cache.Close(); err != nil {
		t.Fatalf("a second Close: %v", err)
	}
	prepares, closes, _, _ := server.counts()
	if prepares != closes {
		t.Fatalf("prepared %d and closed %d", prepares, closes)
	}
	query(t, cache, "SELECT v FROM a WHERE id = ?", int64(1))
	query(t, cache, "SELECT v FROM a WHERE id = ?", int64(1))
	if again, _, _, _ := server.counts(); again != prepares {
		t.Fatal("a closed cache prepared a statement")
	}
	if cache.Enabled() {
		t.Fatal("a closed cache reports itself enabled")
	}
}

// Many callers, few slots, schema changes in the middle: every statement
// prepared is closed by the end, and every row is the caller's own.
func TestConcurrentUseLeaksNothing(t *testing.T) {
	pool, server := openFake(t)
	pool.SetMaxOpenConns(4)
	cache := New(pool, 3)

	var wg sync.WaitGroup
	errs := make(chan error, 64)
	for worker := range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 200 {
				q := fmt.Sprintf("SELECT v FROM t%d WHERE id = ?", (worker+i)%6)
				want := int64(worker*1000 + i)
				var got []int64
				var err error
				if i%7 == 0 {
					tx, beginErr := pool.Begin()
					if beginErr != nil {
						errs <- beginErr
						return
					}
					rows, queryErr := cache.TxQueryContext(context.Background(), tx, q, want)
					if queryErr == nil {
						got, err = readRows(rows)
					} else {
						err = queryErr
					}
					_ = tx.Commit()
				} else {
					got, err = queryErr(cache, q, want)
				}
				if err != nil {
					errs <- err
					return
				}
				if len(got) != 1 || got[0] != want {
					errs <- fmt.Errorf("worker %d got %v, want [%d]", worker, got, want)
					return
				}
				if worker == 0 && i%50 == 0 {
					SchemaChanged()
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	if err := cache.Close(); err != nil {
		t.Fatal(err)
	}
	prepares, closes, _, _ := server.counts()
	if prepares == 0 {
		t.Fatal("nothing was prepared; the test exercised nothing")
	}
	if prepares != closes {
		t.Fatalf("prepared %d driver statements and closed %d", prepares, closes)
	}
}

func TestClassify(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want failure
	}{
		{&pgError{state: "0A000", message: "cached plan must not change result type"}, stale},
		{fmt.Errorf("orm: %w", &pgError{state: "0A000", message: "cached plan must not change result type"}), stale},
		{&pgError{state: "0A000", message: "some other feature is not supported"}, unrelated},
		{&pgError{state: "26000", message: `prepared statement "stmt_3" does not exist`}, lost},
		{errors.New("ERROR: prepared statement \"lrupsc_1_0\" does not exist (SQLSTATE 26000)"), lost},
		{errors.New("Error 1615 (HY000): Prepared statement needs to be re-prepared"), stale},
		{errors.New("Error 1243 (HY000): Unknown prepared statement handler (3) given to mysqld_stmt_execute"), lost},
		{errors.New("Error 1461 (42000): Can't create more than max_prepared_stmt_count statements (current value: 16382)"), exhausted},
		{errors.New("database schema has changed"), stale},
		{errors.New("sql: expected 2 arguments, got 1"), argumentCount},
		{&pgError{state: "23505", message: "duplicate key value violates unique constraint"}, unrelated},
		{context.Canceled, unrelated},
	} {
		if got := classify(tc.err); got != tc.want {
			t.Errorf("classify(%v) = %d, want %d", tc.err, got, tc.want)
		}
	}
}
