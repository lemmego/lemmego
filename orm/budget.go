package orm

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// ErrStatementTimeout reports a statement stopped because it ran past the
// time MaxExecutionTime gave it. The database's own error is wrapped.
var ErrStatementTimeout = errors.New("orm: the statement ran past its time budget")

// MaxExecutionTime stops the query's statement once it has run for d, on
// the server where the database can:
//
//   - MySQL: a /*+ MAX_EXECUTION_TIME(ms) */ hint, which MySQL applies to a
//     SELECT only — UpdateAll and DeleteAll with a budget are refused there.
//   - MariaDB: SET STATEMENT max_statement_time=s FOR …, on any statement.
//   - PostgreSQL: inside a transaction, statement_timeout set for the one
//     statement and put back after it; outside one, the context's deadline,
//     on which the driver asks the server to cancel the statement.
//   - SQLite and libSQL: the context's deadline, which interrupts it.
//
// It covers the reads — All, First, Find, Pluck, Exists, Paginate, Count and
// the other aggregates — and UpdateAll and DeleteAll. A statement stopped
// for it returns an error that errors.Is reports as ErrStatementTimeout.
func (q *Query[T]) MaxExecutionTime(d time.Duration) *Query[T] {
	return as[T](q.state.withMaxExecution(d))
}

func (q *queryState) withMaxExecution(d time.Duration) *queryState {
	next := q.clone()
	next.maxExecution = d
	return next
}

// MaxExecutionTime gives a raw query a time budget, as Query's does. On MySQL
// it must be a SELECT, the only statement the hint applies to.
func (q *RawQuery[T]) MaxExecutionTime(d time.Duration) *RawQuery[T] {
	next := *q
	next.maxExecution = d
	return &next
}

// budget runs one statement within a time budget.
type budget struct {
	exec    executor
	dialect Dialect
	limit   time.Duration
}

func (q *queryState) budget() budget {
	return budget{exec: q.executor, dialect: q.dialect, limit: q.maxExecution}
}

// read runs a query within the budget and hands its rows to scan.
//
// What scan returns is classified as the query's own error is, because a
// server can stop a statement after its result has begun: MariaDB sends 1969
// that way, and MySQL's 3024, PostgreSQL's 57014 and a cancelled context all
// arrive part-way through a result large enough to be streamed. database/sql
// then reports the stop from rows.Next and rows.Err, not from QueryContext.
// The rows are closed, and the budget's setting put back, before read returns;
// Close's own error is not reported, since by then the rows were read to the
// end — which leaves any error in rows.Err — or scan stopped on its own answer.
func (b budget) read(ctx context.Context, query string, args []any, scan func(*sql.Rows) error) error {
	query, ctx, after, err := b.prepare(ctx, query, true)
	if err != nil {
		return err
	}
	defer after()
	rows, err := b.exec.QueryContext(ctx, query, args...)
	if err != nil {
		return b.classify(ctx, err)
	}
	err = scan(rows)
	rows.Close()
	if err != nil {
		return b.classify(ctx, err)
	}
	return nil
}

// readAll runs a query within the budget and scans every row it returns.
func readAll[V any](ctx context.Context, b budget, query string, args []any, strict bool) ([]V, error) {
	var values []V
	err := b.read(ctx, query, args, func(rows *sql.Rows) (err error) {
		values, err = scanRows[V](rows, strict)
		return err
	})
	if err != nil {
		return nil, err
	}
	return values, nil
}

func (b budget) execute(ctx context.Context, query string, args []any) (sql.Result, error) {
	query, ctx, after, err := b.prepare(ctx, query, false)
	if err != nil {
		return nil, err
	}
	defer after()
	result, err := b.exec.ExecContext(ctx, query, args...)
	if err != nil {
		return nil, b.classify(ctx, err)
	}
	return result, nil
}

// prepare returns the statement to run, the context to run it with, and
// what to do once it has finished.
func (b budget) prepare(ctx context.Context, query string, read bool) (string, context.Context, func(), error) {
	nothing := func() {}
	if b.limit <= 0 {
		return query, ctx, nothing, nil
	}
	millis := max(b.limit.Milliseconds(), 1)

	switch {
	case isMariaDB(b.dialect):
		seconds := strconv.FormatFloat(b.limit.Seconds(), 'f', -1, 64)
		return "SET STATEMENT max_statement_time=" + seconds + " FOR " + query, ctx, nothing, nil

	case mysqlFamily(b.dialect):
		trimmed := strings.TrimLeft(query, " \t\r\n")
		if !read || len(trimmed) < 6 || !strings.EqualFold(trimmed[:6], "SELECT") {
			return "", nil, nil, errors.New("orm: MySQL limits only a SELECT's execution time (MAX_EXECUTION_TIME); " +
				"give the statement a context deadline instead")
		}
		return trimmed[:6] + fmt.Sprintf(" /*+ MAX_EXECUTION_TIME(%d) */", millis) + trimmed[6:], ctx, nothing, nil

	case isPostgres(b.dialect) && inTransaction(b.exec):
		previous, err := b.setting(ctx)
		if err != nil {
			return "", nil, nil, b.dialect.ClassifyError(err)
		}
		if _, err := b.exec.ExecContext(ctx, "SELECT set_config('statement_timeout', $1, true)", fmt.Sprintf("%dms", millis)); err != nil {
			return "", nil, nil, b.dialect.ClassifyError(err)
		}
		restore := func() {
			// Fails only when the statement aborted the transaction, which
			// ends the setting with it.
			_, _ = b.exec.ExecContext(context.WithoutCancel(ctx), "SELECT set_config('statement_timeout', $1, true)", previous)
		}
		return query, ctx, restore, nil
	}

	timed, cancel := context.WithTimeout(ctx, b.limit)
	return query, timed, cancel, nil
}

func (b budget) setting(ctx context.Context) (string, error) {
	rows, err := b.exec.QueryContext(ctx, "SELECT current_setting('statement_timeout')")
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var value string
	if rows.Next() {
		if err := rows.Scan(&value); err != nil {
			return "", err
		}
	}
	return value, rows.Err()
}

// classify maps the database's own timeout error, or the context's, onto
// ErrStatementTimeout.
func (b budget) classify(ctx context.Context, err error) error {
	if b.limit > 0 {
		message := err.Error()
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) ||
			strings.Contains(message, "maximum statement execution time exceeded") || // MySQL 3024
			strings.Contains(message, "max_statement_time") || // MariaDB 1969
			strings.Contains(message, "statement timeout") || // PostgreSQL 57014
			strings.Contains(message, "interrupted") { // SQLite
			return fmt.Errorf("%w: %w", ErrStatementTimeout, err)
		}
	}
	return b.dialect.ClassifyError(err)
}

func isMariaDB(dialect Dialect) bool {
	if marks, ok := dialect.(questionMarks); ok {
		dialect = marks.Dialect
	}
	_, ok := dialect.(mariadbDialect)
	return ok
}

func isPostgres(dialect Dialect) bool {
	_, ok := dialect.(postgresDialect)
	return ok
}
