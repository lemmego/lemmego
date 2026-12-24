package orm

import (
	"errors"
	"fmt"
	"strings"
)

// subquery is a query rendered for use inside another: its SELECT with ?
// placeholders, which the enclosing statement renumbers as it compiles, so
// one counter numbers every argument under PostgreSQL's $N.
type subquery struct {
	sql  string
	args []any
	// tables are the tables it reads, nested subqueries included, for
	// MySQL's error 1093 — a subquery cannot read the table its UPDATE or
	// DELETE changes.
	tables  []string
	limited bool
	err     error
}

// questionMarks renders a query with ? placeholders and is otherwise its
// dialect.
type questionMarks struct{ Dialect }

func (questionMarks) Placeholder(int) string { return "?" }

func (d questionMarks) LockClause(lock RowLock) (string, error) {
	if locking, ok := d.Dialect.(LockingDialect); ok {
		return locking.LockClause(lock)
	}
	return "", &UnsupportedFeatureError{Dialect: d.Dialect.Name(), Feature: "row locks"}
}

func newSubquery[T any](q *Query[T], projection string) *subquery {
	if q == nil {
		return &subquery{err: errors.New("orm: a subquery needs a query")}
	}
	inner := q.clone()
	if _, already := inner.dialect.(questionMarks); !already {
		inner.dialect = questionMarks{q.dialect}
	}
	sql, args, err := inner.buildSelect(projection)
	tables := []string{q.table}
	for _, join := range q.joins {
		tables = append(tables, join.table)
	}
	if q.from != nil {
		tables = append(tables, q.from.tables...)
	}
	tables = append(tables, predicateTables(q.preds)...)
	return &subquery{sql: sql, args: args, tables: tables, limited: q.limit > 0, err: err}
}

// singleColumn reports whether a query selects exactly one value, as IN and
// a scalar subquery need.
// A star counts as an unknown number of columns, so it is refused here
// rather than by the database: "*" is one Select argument and every column.
func singleColumn[T any](q *Query[T], use string) error {
	if q == nil {
		return nil
	}
	if star, ok := selectedStar(q.columns); ok {
		return fmt.Errorf("orm: %s needs a query that selects one column, and Select(%q) selects every column of a table; name the one column with Select or SelectExpr", use, star)
	}
	if len(q.columns)+len(q.selectExprs) != 1 {
		return fmt.Errorf("orm: %s needs a query that selects one column; name it with Select or SelectExpr", use)
	}
	return nil
}

// selectedStar is the first Select argument that is "*" or "table.*": a
// projection whose number of columns the builder cannot know.
func selectedStar(columns []string) (string, bool) {
	for _, column := range columns {
		if column == "*" || strings.HasSuffix(column, ".*") {
			return column, true
		}
	}
	return "", false
}

// render writes the subquery in parentheses. wrapped puts it in a derived
// table, SELECT * FROM (…) AS orm_sub, which is how MySQL reads a subquery
// with a LIMIT inside IN (error 1235 otherwise) and one that reads the table
// its UPDATE or DELETE changes (error 1093 otherwise): the derived table is
// materialised before the statement touches the table.
func (s *subquery) render(dialect Dialect, wrapped bool) string {
	if wrapped {
		return "(SELECT * FROM (" + s.sql + ") AS " + dialect.Quote("orm_sub") + ")"
	}
	return "(" + s.sql + ")"
}

func (s *subquery) reads(table string) bool {
	for _, read := range s.tables {
		if strings.EqualFold(read, table) {
			return true
		}
	}
	return false
}

// mysqlFamily reports MySQL and MariaDB, whose restrictions on subqueries
// the renderers work around.
func mysqlFamily(dialect Dialect) bool {
	if marks, ok := dialect.(questionMarks); ok {
		dialect = marks.Dialect
	}
	_, ok := dialect.(nativeMutationLimiter)
	return ok
}

// InQuery matches column against the values a query selects:
// column IN (SELECT …). The query must select one column.
//
//	db.Model[User]().Where(orm.InQuery("id",
//	    db.Model[Order]().Select("user_id").Where(orm.Eq("paid", true))))
func InQuery[T any](column string, q *Query[T]) Predicate {
	return subqueryPredicate(column, "IN", q)
}

// NotInQuery is InQuery's opposite. Like NOT IN with a list, it matches
// nothing when the subquery returns a NULL.
func NotInQuery[T any](column string, q *Query[T]) Predicate {
	return subqueryPredicate(column, "NOT IN", q)
}

// ExistsQuery matches when the query returns any row: EXISTS (SELECT 1 …).
// Correlate it with the outer query through a column comparison:
//
//	orm.ExistsQuery(db.Model[Order]().Where(orm.ColEq("orders.user_id", "users.id")))
func ExistsQuery[T any](q *Query[T]) Predicate {
	return Predicate{kind: predicateSubquery, op: "EXISTS", sub: newSubquery(q, "1")}
}

// NotExistsQuery matches when the query returns no row.
func NotExistsQuery[T any](q *Query[T]) Predicate {
	return Predicate{kind: predicateSubquery, op: "NOT EXISTS", sub: newSubquery(q, "1")}
}

func subqueryPredicate[T any](column, op string, q *Query[T]) Predicate {
	sub := newSubquery(q, "")
	if err := singleColumn(q, op+" with a subquery"); err != nil && sub.err == nil {
		sub.err = err
	}
	return Predicate{kind: predicateSubquery, col: column, op: op, sub: sub}
}

// Sub is a query as a scalar value, (SELECT …), for SelectExpr and for an
// UpdateAll value. It must select one column and return at most one row:
//
//	db.Model[User]().Select("id").SelectExpr(orm.Sub(
//	    db.Model[Order]().SelectExpr(orm.Expr("COUNT(*)")).Where(orm.ColEq("orders.user_id", "users.id")),
//	).As("orders"))
func Sub[T any](q *Query[T]) SQLExpr {
	sub := newSubquery(q, "")
	if err := singleColumn(q, "Sub"); err != nil && sub.err == nil {
		sub.err = err
	}
	return SQLExpr{SQL: "(" + sub.sql + ")", Args: sub.args, sub: sub}
}

// As names an expression in a projection: Sub(q).As("total") renders
// (SELECT …) AS "total".
func (e SQLExpr) As(alias string) SQLExpr {
	if err := CheckIdentifier(alias); err != nil {
		e.err = err
		return e
	}
	e.alias = alias
	return e
}

// render writes the expression for dialect, renumbering its placeholders.
func (e SQLExpr) render(dialect Dialect, next *int, wrapped bool) string {
	sql := e.SQL
	if e.inserted != "" {
		sql = insertedRef(dialect, e.inserted)
		if e.added {
			// The stored row's column, bare: qualifyStored names its
			// table where a bare name would be ambiguous.
			sql = dialect.Quote(e.inserted) + " + " + sql
		}
	}
	if e.sub != nil {
		sql = e.sub.render(dialect, wrapped)
	}
	sql = expandPlaceholders(dialect, sql, next)
	if e.alias != "" {
		sql += " AS " + dialect.Quote(e.alias)
	}
	return sql
}

// failure is the error an expression carries from construction.
func (e SQLExpr) failure() error {
	if e.err != nil {
		return e.err
	}
	if e.sub != nil {
		return e.sub.err
	}
	return nil
}

// predicateTables lists the tables the subqueries in predicates read.
func predicateTables(predicates []Predicate) []string {
	var tables []string
	for _, predicate := range predicates {
		if predicate.sub != nil {
			tables = append(tables, predicate.sub.tables...)
		}
		if expression, ok := comparedExpression(predicate); ok && expression.sub != nil {
			tables = append(tables, expression.sub.tables...)
		}
		tables = append(tables, predicateTables(predicate.parts)...)
	}
	return tables
}

// predicatesErr is the first construction error in predicates, such as a
// subquery whose query could not be built or a name that is not a column.
func predicatesErr(predicates []Predicate) error {
	if err := columnsErr(predicates); err != nil {
		return err
	}
	for _, predicate := range predicates {
		if predicate.sub != nil && predicate.sub.err != nil {
			return predicate.sub.err
		}
		if expression, ok := comparedExpression(predicate); ok {
			if err := expression.failure(); err != nil {
				return err
			}
		}
		if err := predicatesErr(predicate.parts); err != nil {
			return err
		}
	}
	return nil
}

// forMutationOf prepares predicates for an UPDATE or DELETE of table. On
// MySQL and MariaDB a subquery that reads the table is error 1093; one under
// IN is wrapped in a derived table, which they materialise first, and one
// under EXISTS — which a derived table cannot keep correlated — is refused.
func forMutationOf(dialect Dialect, table string, predicates []Predicate) ([]Predicate, error) {
	if !mysqlFamily(dialect) {
		return predicates, nil
	}
	out := make([]Predicate, len(predicates))
	for i, predicate := range predicates {
		if expression, ok := comparedExpression(predicate); ok && expression.sub != nil && expression.sub.reads(table) {
			// A scalar subquery, read from a derived table like one under IN.
			predicate.wrapped = true
		}
		if predicate.sub != nil && predicate.sub.reads(table) {
			if strings.HasSuffix(predicate.op, "EXISTS") {
				return nil, fmt.Errorf("orm: MySQL cannot read %s in an EXISTS subquery of an UPDATE or DELETE of it (error 1093); "+
					"use InQuery on its key instead", table)
			}
			predicate.wrapped = true
		}
		if len(predicate.parts) > 0 {
			parts, err := forMutationOf(dialect, table, predicate.parts)
			if err != nil {
				return nil, err
			}
			predicate.parts = parts
		}
		out[i] = predicate
	}
	return out, nil
}

func (p Predicate) compileSubquery(dialect Dialect, next *int) (string, []any) {
	// MySQL refuses LIMIT inside IN (error 1235) but reads it from a derived
	// table.
	wrapped := p.wrapped || (mysqlFamily(dialect) && p.sub.limited && p.col != "")
	sql := expandPlaceholders(dialect, p.sub.render(dialect, wrapped), next)
	args := append([]any(nil), p.sub.args...)
	if p.col == "" {
		return p.op + " " + sql, args
	}
	return quoteColumn(dialect, p.col) + " " + p.op + " " + sql, args
}

// FromSub reads from a derived table: SELECT … FROM (SELECT …) AS alias. The
// query's columns, predicates and orderings name the alias's columns, and T
// is the shape of its rows.
//
// T is not a model here, so a DeletedAt on it is a column like any other:
// which rows the derived table holds, trashed or not, is the subquery's to
// say — with its own model's filter, or WithTrashed — and the outer query
// adds no deleted_at IS NULL of its own, nor takes WithTrashed or
// OnlyTrashed.
//
//	totals := db.Model[Order]().Select("user_id").SelectExpr(orm.Expr("SUM(cents) AS cents")).GroupBy("user_id")
//	big, err := db.Model[UserTotal]().FromSub("totals", totals).Where(orm.Gt("cents", 10000)).All(ctx)
func (q *Query[T]) FromSub[S any](alias string, sub *Query[S]) *Query[T] {
	next := q.clone()
	if err := CheckIdentifier(alias); err != nil {
		next.err = err
		return next
	}
	next.from = newSubquery(sub, "")
	next.table = alias
	next.softDeleteColumn, next.withTrashed, next.onlyTrashed = "", false, false
	return next
}
