package stmtcache

import (
	"errors"
	"strings"
)

// failure is what a cached statement's error says about the cache.
type failure uint8

const (
	// unrelated is an error the statement would have met unprepared too.
	unrelated failure = iota
	// stale: the schema changed under a prepared statement. Dropping the
	// statement and preparing again fixes it.
	stale
	// lost: the server no longer has a statement this connection prepared,
	// which is what a transaction-mode pooler that does not track prepared
	// statements looks like. Preparing again does not fix it.
	lost
	// exhausted: the server has no room for another prepared statement.
	exhausted
	// argumentCount: database/sql refused the arguments against the
	// statement's parameter count before sending anything. Unprepared, the
	// driver reports the mismatch in its own words.
	argumentCount
)

// sqlStater is the SQLSTATE accessor lib/pq's *pq.Error and pgx's
// *pgconn.PgError both have, so neither driver is imported.
type sqlStater interface{ SQLState() string }

// classify reads err for the failures the cache causes. Drivers are matched
// by SQLSTATE where they expose one and by the server's message otherwise —
// the message is the server's, not the driver's, so it is the same whichever
// driver relays it.
func classify(err error) failure {
	if err == nil {
		return unrelated
	}
	message := err.Error()
	var coded sqlStater
	state := ""
	if errors.As(err, &coded) {
		state = coded.SQLState()
	}
	switch {
	// Postgres, after ALTER TABLE changed a column a statement returns.
	case strings.Contains(message, "cached plan must not change result type"),
		// MySQL ER_NEED_REPREPARE (1615), normally retried by the server.
		strings.Contains(message, "needs to be re-prepared"),
		// SQLite SQLITE_SCHEMA, normally retried by the library.
		strings.Contains(message, "database schema has changed"):
		return stale
	// Postgres invalid_sql_statement_name: prepared statement "x" does not
	// exist. MySQL ER_UNKNOWN_STMT_HANDLER (1243).
	case state == "26000",
		strings.Contains(message, "prepared statement \"") && strings.Contains(message, "\" does not exist"),
		strings.Contains(message, "Unknown prepared statement handler"):
		return lost
	// MySQL ER_MAX_PREPARED_STMT_COUNT_REACHED (1461).
	case strings.Contains(message, "max_prepared_stmt_count"):
		return exhausted
	case isArgumentCount(err):
		return argumentCount
	}
	return unrelated
}

// IsStale reports whether err is a server refusing a prepared statement
// because the schema changed under it — Postgres's "cached plan must not
// change result type", MySQL's error 1615, SQLite's SQLITE_SCHEMA. Nothing
// has executed when a statement fails this way, so it is safe to run again.
func IsStale(err error) bool { return classify(err) == stale }

// isArgumentCount reports database/sql's own "sql: expected N arguments, got
// M", which it raises for a prepared statement before the driver sees it.
func isArgumentCount(err error) bool {
	message := err.Error()
	return strings.HasPrefix(message, "sql: expected ") && strings.Contains(message, " arguments, got ")
}
