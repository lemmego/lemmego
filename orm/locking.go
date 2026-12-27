package orm

import (
	"errors"
	"fmt"
	"strings"
)

// LockStrength is the kind of row lock a locking read takes.
type LockStrength int

const (
	// LockNone is a plain read.
	LockNone LockStrength = iota
	// LockForUpdate takes an exclusive lock on every row the read returns:
	// no other transaction can lock, update or delete them until this one
	// ends.
	LockForUpdate
	// LockForShare takes a shared lock: others can read and share-lock the
	// rows, but not update, delete or lock them for update.
	LockForShare
)

// LockWait is what a locking read does about a row another transaction
// already holds.
type LockWait int

const (
	// LockWaitDefault waits for the lock, up to the server's lock timeout.
	LockWaitDefault LockWait = iota
	// LockNoWait fails the statement at once instead of waiting.
	LockNoWait
	// LockSkipLocked leaves rows someone else holds out of the result —
	// what a queue of work items wants, and nothing else does.
	LockSkipLocked
)

// RowLock is the locking clause of a SELECT.
type RowLock struct {
	Strength LockStrength
	Wait     LockWait

	// Of names the tables whose rows are locked, for a query with joins.
	// Empty locks the rows of every table the query reads.
	Of []string

	// OuterJoin reports that the query has a LEFT JOIN. PostgreSQL refuses
	// to lock the nullable side of an outer join, so it needs Of there.
	OuterJoin bool
}

// LockingDialect is the optional interface a dialect implements when the
// database can lock the rows a SELECT reads.
//
// Optional for the reason TenantEnterDialect is: SQLite has no row locks — a
// write locks the whole database — and a stub that rendered nothing would be
// a lock that silently is not one. A dialect without it refuses a locking
// read with ErrUnsupported.
type LockingDialect interface {
	// LockClause renders the clause that follows LIMIT and OFFSET, such as
	// "FOR UPDATE SKIP LOCKED", or an error for a combination the database
	// cannot express.
	LockClause(RowLock) (string, error)
}

// ErrLockOutsideTransaction is returned by a locking read issued on the
// connection rather than inside a transaction. Outside one, every statement
// is its own transaction, so the lock is released the moment the rows are
// returned — before the code that took it can act on them.
var ErrLockOutsideTransaction = errors.New("orm: a locking read must run inside a transaction")

// ForUpdate locks the rows the query reads, exclusively, until the
// transaction ends: SELECT … FOR UPDATE. It works on every terminal that
// reads — All, First, Find, Pluck, Exists, Paginate, and the aggregates, so a
// count can hold the rows it counted — and refuses to run outside a
// transaction. SQLite and libSQL have no row locks and answer
// ErrUnsupported.
func (q *Query[T]) ForUpdate() *Query[T] { return as[T](q.state.withLock(LockForUpdate, nil)) }

// ForShare takes a shared lock on the rows the query reads: other
// transactions can read them, and share-lock them, but cannot change them
// until this one ends. MySQL spells it FOR SHARE, MariaDB LOCK IN SHARE MODE.
func (q *Query[T]) ForShare() *Query[T] { return as[T](q.state.withLock(LockForShare, nil)) }

// ForUpdateOf locks only the rows of the named tables, for a query with
// joins: SELECT … FOR UPDATE OF orders. PostgreSQL requires it when the query
// has a LEFT JOIN, since the nullable side of an outer join cannot be locked.
// MariaDB cannot name tables and answers ErrUnsupported.
func (q *Query[T]) ForUpdateOf(tables ...string) *Query[T] {
	return as[T](q.state.withLock(LockForUpdate, tables))
}

// ForShareOf is ForShare restricted to the named tables.
func (q *Query[T]) ForShareOf(tables ...string) *Query[T] {
	return as[T](q.state.withLock(LockForShare, tables))
}

// SkipLocked leaves out rows another transaction has locked rather than
// waiting for them. It modifies ForUpdate or ForShare, in either order, and a
// query with neither refuses to run.
func (q *Query[T]) SkipLocked() *Query[T] { return as[T](q.state.withWait(LockSkipLocked)) }

// NoWait fails the statement at once when a row it would lock is already
// locked, rather than waiting for it. Like SkipLocked it modifies ForUpdate
// or ForShare.
func (q *Query[T]) NoWait() *Query[T] { return as[T](q.state.withWait(LockNoWait)) }

func (q *queryState) withWait(wait LockWait) *queryState {
	next := q.clone()
	next.lock.Wait = wait
	return next
}

func (q *queryState) withLock(strength LockStrength, of []string) *queryState {
	next := q.clone()
	next.lock.Strength = strength
	next.lock.Of = append([]string(nil), of...)
	return next
}

// lockClause renders the query's locking clause, or "" for a plain read.
func (q *queryState) lockClause() (string, error) {
	lock := q.lock
	if lock.Strength == LockNone {
		if lock.Wait != LockWaitDefault {
			return "", errors.New("orm: SkipLocked and NoWait modify a lock; add ForUpdate or ForShare")
		}
		return "", nil
	}
	locking, ok := q.dialect.(LockingDialect)
	if !ok {
		return "", &UnsupportedFeatureError{Dialect: q.dialect.Name(), Feature: "row locks"}
	}
	for _, table := range lock.Of {
		if err := CheckIdentifier(table); err != nil {
			return "", err
		}
	}
	for _, join := range q.joins {
		if join.kind == "LEFT" {
			lock.OuterJoin = true
		}
	}
	return locking.LockClause(lock)
}

// lockedRead is the check every locking terminal makes before it runs.
func (q *queryState) lockedRead() error {
	if q.lock.Strength == LockNone {
		return nil
	}
	if !inTransaction(q.executor) {
		return ErrLockOutsideTransaction
	}
	return nil
}

// inTransaction reports whether a query's executor is a transaction, seeing
// through the wrappers executorIdentity sees through.
func inTransaction(exec executor) bool {
	switch wrapped := exec.(type) {
	case tenantExecutor:
		return inTransaction(wrapped.executor)
	case *loggingExecutor:
		return inTransaction(wrapped.inner)
	case *guardedTx:
		return true
	case cachedTx:
		return wrapped.tx != nil
	case interface{ Commit() error }:
		// *sql.Tx, and any transaction a caller wraps the same way.
		return true
	}
	return false
}

// lockTables renders the OF list.
func lockTables(dialect Dialect, tables []string) string {
	quoted := make([]string, len(tables))
	for i, table := range tables {
		quoted[i] = dialect.Quote(table)
	}
	return " OF " + strings.Join(quoted, ", ")
}

func lockWait(wait LockWait) string {
	switch wait {
	case LockNoWait:
		return " NOWAIT"
	case LockSkipLocked:
		return " SKIP LOCKED"
	}
	return ""
}

// LockClause is PostgreSQL's: FOR UPDATE or FOR SHARE, an optional OF list,
// then NOWAIT or SKIP LOCKED.
func (d postgresDialect) LockClause(lock RowLock) (string, error) {
	if lock.OuterJoin && len(lock.Of) == 0 {
		return "", errors.New("orm: postgres cannot lock the nullable side of an outer join; " +
			"name the tables to lock with ForUpdateOf or ForShareOf")
	}
	clause := "FOR UPDATE"
	if lock.Strength == LockForShare {
		clause = "FOR SHARE"
	}
	if len(lock.Of) > 0 {
		clause += lockTables(d, lock.Of)
	}
	return clause + lockWait(lock.Wait), nil
}

// LockClause is MySQL 8's, which has PostgreSQL's grammar.
func (d mysqlDialect) LockClause(lock RowLock) (string, error) {
	clause := "FOR UPDATE"
	if lock.Strength == LockForShare {
		clause = "FOR SHARE"
	}
	if len(lock.Of) > 0 {
		clause += lockTables(d, lock.Of)
	}
	return clause + lockWait(lock.Wait), nil
}

// mariadbDialect is MySQL's SQL with MariaDB's locking clause.
//
// Name still reports "mysql": the two share their SQL everywhere else, and
// code that branches on the family — DROP INDEX … ON, say — keeps working
// for a project that names its driver mariadb.
type mariadbDialect struct{ mysqlDialect }

// LockClause is MariaDB's. A shared lock is LOCK IN SHARE MODE — MariaDB has
// no FOR SHARE — and no clause can name tables. NOWAIT needs 10.3 and SKIP
// LOCKED 10.6; an older server refuses them itself.
func (mariadbDialect) LockClause(lock RowLock) (string, error) {
	if len(lock.Of) > 0 {
		return "", &UnsupportedFeatureError{Dialect: "mariadb", Feature: "locking the rows of named tables (FOR UPDATE OF)"}
	}
	clause := "FOR UPDATE"
	if lock.Strength == LockForShare {
		clause = "LOCK IN SHARE MODE"
	}
	return clause + lockWait(lock.Wait), nil
}

var (
	_ LockingDialect = postgresDialect{}
	_ LockingDialect = mysqlDialect{}
	_ LockingDialect = mariadbDialect{}
)

// MariaDB is the dialect for a MariaDB server. It differs from MySQL() only
// in its row-locking clause; the connector picks it for DB_DRIVER=mariadb.
func MariaDB() Dialect { return mariadbDialect{} }

// derivedAggregate takes an aggregate over a query as a derived table:
// SELECT COUNT(*) FROM (SELECT 1 … FOR UPDATE) AS "orm_rows". PostgreSQL
// refuses FOR UPDATE beside an aggregate, and the derived table locks the
// same rows on every database that can lock them; a grouped or Distinct
// query is counted the same way.
func derivedAggregate(dialect Dialect, function, inner string) string {
	return fmt.Sprintf("SELECT %s FROM (%s) AS %s", function, inner, dialect.Quote("orm_rows"))
}
