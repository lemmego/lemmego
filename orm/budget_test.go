package orm

import (
	"context"
	"database/sql/driver"
	"errors"
	"strings"
	"testing"
	"time"
)

// slowSQLite counts to fifty million in a recursive CTE.
const slowSQLite = `(SELECT COUNT(*) FROM (WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM c WHERE x < 50000000) SELECT x FROM c)) > 0`

func TestMaxExecutionTimeStopsASlowStatementOnSQLite(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	seedUsersWithPosts(t, db, 1, 0, 0)

	started := time.Now()
	_, err := db.Model[User]().Where(RawPredicate(slowSQLite)).MaxExecutionTime(50 * time.Millisecond).All(ctx)
	if !errors.Is(err, ErrStatementTimeout) {
		t.Fatalf("got %v, want ErrStatementTimeout", err)
	}
	if took := time.Since(started); took > 2*time.Second {
		t.Fatalf("the budget of 50ms took %s", took)
	}
	if _, err := db.Raw[int64]("SELECT COUNT(*) FROM users WHERE " + slowSQLite).MaxExecutionTime(50 * time.Millisecond).All(ctx); !errors.Is(err, ErrStatementTimeout) {
		t.Fatalf("raw: got %v, want ErrStatementTimeout", err)
	}
	// A fast statement is untouched by its budget.
	if n, err := db.Model[User]().MaxExecutionTime(time.Second).Count(ctx); err != nil || n != 1 {
		t.Fatalf("count = %d, %v", n, err)
	}
}

func TestMaxExecutionTimeSQLOnMySQLAndMariaDB(t *testing.T) {
	ctx := context.Background()
	b := budget{dialect: MySQL(), limit: 1500 * time.Millisecond}
	query, _, _, err := b.prepare(ctx, `SELECT "id" FROM "users"`, true)
	if err != nil || query != `SELECT /*+ MAX_EXECUTION_TIME(1500) */ "id" FROM "users"` {
		t.Fatalf("mysql select: %s %v", query, err)
	}
	if _, _, _, err := b.prepare(ctx, "UPDATE users SET x = 1", false); err == nil {
		t.Fatal("MySQL took a budget on an UPDATE, which its hint does not apply to")
	}
	if _, _, _, err := b.prepare(ctx, "DELETE FROM users", true); err == nil {
		t.Fatal("MySQL took a budget on a raw DELETE")
	}
	maria := budget{dialect: MariaDB(), limit: 1500 * time.Millisecond}
	query, _, _, err = maria.prepare(ctx, "UPDATE users SET x = 1", false)
	if err != nil || query != "SET STATEMENT max_statement_time=1.5 FOR UPDATE users SET x = 1" {
		t.Fatalf("mariadb: %s %v", query, err)
	}
	if _, err := testDB(MySQL()).Model[User]().Where(Eq("id", 1)).MaxExecutionTime(time.Second).DeleteAll(ctx); err == nil ||
		!strings.Contains(err.Error(), "MAX_EXECUTION_TIME") {
		t.Fatalf("a budgeted MySQL DeleteAll answered %v", err)
	}
}

// serverError is a driver's error, as the server sent it.
type serverError struct{ message string }

func (e *serverError) Error() string { return e.message }

// A server can send its timeout after a result has begun — MariaDB's 1969
// does, and MySQL's 3024 and PostgreSQL's 57014 can on a result large enough
// to be streamed — so database/sql reports it from rows.Err rather than from
// the query. Every budgeted read classifies it there too, keeping the driver's
// error underneath.
func TestMaxExecutionTimeClassifiesATimeoutReportedWhileReadingRows(t *testing.T) {
	timeouts := map[string]struct {
		dialect Dialect
		err     error
	}{
		"mysql":    {MySQL(), &serverError{"Error 3024 (HY000): Query execution was interrupted, maximum statement execution time exceeded"}},
		"mariadb":  {MariaDB(), &serverError{"Error 1969 (70100): Query execution was interrupted (max_statement_time exceeded)"}},
		"postgres": {Postgres(), &serverError{"pq: canceling statement due to statement timeout"}},
	}
	reads := map[string]func(context.Context, *DB) error{
		"All": func(ctx context.Context, db *DB) error {
			_, err := db.Model[User]().MaxExecutionTime(time.Minute).All(ctx)
			return err
		},
		"First": func(ctx context.Context, db *DB) error {
			_, err := db.Model[User]().MaxExecutionTime(time.Minute).First(ctx)
			return err
		},
		"Find": func(ctx context.Context, db *DB) error {
			_, err := db.Model[User]().MaxExecutionTime(time.Minute).Find(ctx, 1)
			return err
		},
		"Pluck": func(ctx context.Context, db *DB) error {
			_, err := db.Model[User]().MaxExecutionTime(time.Minute).Pluck[int64](ctx, "id")
			return err
		},
		"Count": func(ctx context.Context, db *DB) error {
			_, err := db.Model[User]().MaxExecutionTime(time.Minute).Count(ctx)
			return err
		},
		"Sum": func(ctx context.Context, db *DB) error {
			_, err := db.Model[User]().MaxExecutionTime(time.Minute).Sum[int64](ctx, "id")
			return err
		},
		"Max": func(ctx context.Context, db *DB) error {
			_, err := db.Model[User]().MaxExecutionTime(time.Minute).Max[int64](ctx, "id")
			return err
		},
		"Exists": func(ctx context.Context, db *DB) error {
			_, err := db.Model[User]().MaxExecutionTime(time.Minute).Exists(ctx)
			return err
		},
		"Paginate": func(ctx context.Context, db *DB) error {
			_, err := db.Model[User]().MaxExecutionTime(time.Minute).Paginate(ctx, 1, 10)
			return err
		},
		"SimplePaginate": func(ctx context.Context, db *DB) error {
			_, err := db.Model[User]().MaxExecutionTime(time.Minute).SimplePaginate(ctx, 1, 10)
			return err
		},
		"Raw.All": func(ctx context.Context, db *DB) error {
			_, err := db.Raw[int64]("SELECT id FROM users").MaxExecutionTime(time.Minute).All(ctx)
			return err
		},
		"Raw.First": func(ctx context.Context, db *DB) error {
			_, err := db.Raw[int64]("SELECT id FROM users").MaxExecutionTime(time.Minute).First(ctx)
			return err
		},
	}
	ctx := context.Background()
	for name, timeout := range timeouts {
		for read, run := range reads {
			t.Run(name+"/"+read, func(t *testing.T) {
				for _, rows := range [][][]driver.Value{nil, {{int64(1)}}} {
					if read == "Exists" && rows != nil {
						continue // a first row answers it; the rest is never read
					}
					db := openFakeDB(t, timeout.dialect, &fakeConn{columns: []string{"id"}, rows: rows, rowsErr: timeout.err})
					err := run(ctx, db)
					if !errors.Is(err, ErrStatementTimeout) {
						t.Fatalf("after %d rows: got %v, want ErrStatementTimeout", len(rows), err)
					}
					var underneath *serverError
					if !errors.As(err, &underneath) || underneath != timeout.err {
						t.Fatalf("after %d rows: %v does not wrap the driver's error", len(rows), err)
					}
				}
			})
		}
	}

	// Without a budget the same error is the driver's own, unclassified.
	db := openFakeDB(t, MariaDB(), &fakeConn{columns: []string{"id"}, rowsErr: timeouts["mariadb"].err})
	if _, err := db.Model[User]().All(ctx); errors.Is(err, ErrStatementTimeout) || !errors.As(err, new(*serverError)) {
		t.Fatalf("an unbudgeted read: got %v, want the driver's error alone", err)
	}
}
