package orm

import (
	"fmt"

	"lemmego.org/db/sqlbind"
)

// Hand-written SQL — Raw, Exec, RawPredicate, Expr, SelectExpr, RawOrdering
// — is written with ? placeholders on every database. The rewrite lives in
// lemmego.org/db/sqlbind; this file is where the ORM hands it a dialect.

var (
	// ErrArgumentCount reports hand-written SQL whose ? placeholders and
	// arguments differ in number. It is returned before anything is sent.
	ErrArgumentCount = sqlbind.ErrArgumentCount
	// ErrMixedPlaceholders reports hand-written SQL that mixes ? with the
	// database's own numbered parameters ($1).
	ErrMixedPlaceholders = sqlbind.ErrMixedPlaceholders
	// ErrEmptyNotIn reports an empty InList under NOT IN, which would
	// match no row at all.
	ErrEmptyNotIn = sqlbind.ErrEmptyNotIn
)

// InList is an argument standing for a list of values, for an IN list in
// hand-written SQL: each value is bound on its own, and the ? it fills is
// written once per value.
//
//	orm.Exec(ctx, "UPDATE posts SET published = ? WHERE id IN (?)", false, orm.InList(ids))
//
// An empty list is written NULL, so IN (?) matches no row; under NOT IN,
// where NULL would match no row either, the statement is refused with
// ErrEmptyNotIn. A slice passed without InList is one value, bound as it is
// — on PostgreSQL an array, for = ANY(?).
func InList[T any](values []T) sqlbind.List { return sqlbind.ListOf(values) }

// Verbatim marks a statement for Raw or Exec to send exactly as written:
// nothing is rewritten — ? and ?? included — and nothing is counted.
//
//	orm.Exec(ctx, orm.Verbatim("SELECT data ? 'key' FROM docs WHERE id = $1"), id)
func Verbatim(query string) string { return sqlbind.Verbatim(query) }

// bindFlavor is the grammar the rewrite reads dialect's SQL with.
func bindFlavor(dialect Dialect) sqlbind.Flavor {
	if marks, ok := dialect.(questionMarks); ok {
		dialect = marks.Dialect
	}
	switch dialect.(type) {
	case postgresDialect:
		return sqlbind.Postgres
	case sqliteDialect, libsqlDialect:
		return sqlbind.SQLite
	}
	if mysqlFamily(dialect) {
		return sqlbind.MySQL
	}
	if dialect.Placeholder(1) == "$1" {
		return sqlbind.Postgres
	}
	return sqlbind.SQLite
}

// binder rewrites the fragments of one statement, numbering from next.
func binder(dialect Dialect, next *int) sqlbind.Binder {
	flavor := bindFlavor(dialect)
	style := sqlbind.Positional
	switch {
	case isQuestionMarks(dialect):
		// A subquery: rendered with ?, and ?? kept, for the statement it
		// is part of to rewrite once.
		style = sqlbind.Keep
	case flavor == sqlbind.Postgres:
		style = sqlbind.Numbered
	}
	return sqlbind.Binder{Flavor: flavor, Style: style, Next: next}
}

func isQuestionMarks(dialect Dialect) bool {
	_, ok := dialect.(questionMarks)
	return ok
}

// bindFragment rewrites a hand-written fragment and returns it with its
// arguments to bind, InList values spread.
func bindFragment(dialect Dialect, sql string, args []any, next *int) (string, []any) {
	return binder(dialect, next).Bind(sql, args)
}

// renumber numbers the ? of SQL already rendered with them — a subquery's —
// for the statement it is part of.
func renumber(dialect Dialect, sql string, next *int) string {
	out, _ := binder(dialect, next).Bind(sql, nil)
	return out
}

// rebind rewrites a whole hand-written statement for dialect.
func rebind(dialect Dialect, query string, args []any) (string, []any, error) {
	out, bound, err := sqlbind.Rebind(bindFlavor(dialect), query, args)
	if err != nil {
		return "", nil, fmt.Errorf("orm: %w", err)
	}
	return out, bound, nil
}

// fragmentErr reports a fragment whose placeholders and arguments do not
// agree, naming the constructor it came from.
func fragmentErr(dialect Dialect, constructor, sql string, args []any) error {
	if err := sqlbind.Check(bindFlavor(dialect), sql, args); err != nil {
		return fmt.Errorf("orm: %s(%q): %w", constructor, sql, err)
	}
	return nil
}
