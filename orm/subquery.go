package orm

import (
	"errors"
	"fmt"
	"strings"

	"lemmego.org/db/sqlbind"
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

	// bind renders a subquery built from orm.Model[T](), which knows its
	// dialect and its tenant only once the statement it is part of is
	// bound to a connection; nil for one already rendered. Until then err
	// says so, should it ever reach the database unbound.
	bind func(handle) *subquery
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

// stateOf is a query's state, or nil for a nil query.
func stateOf[T any](q *Query[T]) *queryState {
	if q == nil {
		return nil
	}
	return &q.state
}

func newSubquery(q *queryState, projection string) *subquery {
	if q == nil {
		return &subquery{err: errors.New("orm: a subquery needs a query")}
	}
	if q.db == nil && q.err == nil {
		// From orm.Model[T](): rendered when the statement it is part of
		// is bound, with that statement's connection — so it is in the
		// same transaction, and filtered by the same tenant.
		pending := &subquery{tables: subqueryTables(q), limited: q.limit > 0,
			err: fmt.Errorf("%w (a subquery built with orm.Model is rendered when the query it is part of runs)", ErrNoConnection)}
		pending.bind = func(h handle) *subquery {
			bound := q.clone()
			bound.attach(h, true)
			return newSubquery(bound, projection)
		}
		return pending
	}
	inner := q.clone()
	if _, already := inner.dialect.(questionMarks); !already {
		inner.dialect = questionMarks{q.dialect}
	}
	sql, args, err := inner.buildSelect(projection)
	return &subquery{sql: sql, args: args, tables: subqueryTables(q), limited: q.limit > 0, err: err}
}

// subqueryTables lists the tables q reads, its nested subqueries' included.
func subqueryTables(q *queryState) []string {
	tables := []string{q.table}
	for _, join := range q.joins {
		tables = append(tables, join.table)
	}
	if q.from != nil {
		tables = append(tables, q.from.tables...)
	}
	return append(tables, predicateTables(q.preds)...)
}

// singleColumn reports whether a query selects exactly one value, as IN and
// a scalar subquery need.
// A star counts as an unknown number of columns, so it is refused here
// rather than by the database: "*" is one Select argument and every column.
func singleColumn(q *queryState, use string) error {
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
	return subqueryPredicate(column, "IN", stateOf(q))
}

// NotInQuery is InQuery's opposite. Like NOT IN with a list, it matches
// nothing when the subquery returns a NULL.
func NotInQuery[T any](column string, q *Query[T]) Predicate {
	return subqueryPredicate(column, "NOT IN", stateOf(q))
}

// ExistsQuery matches when the query returns any row: EXISTS (SELECT 1 …).
// Correlate it with the outer query through a column comparison:
//
//	orm.ExistsQuery(db.Model[Order]().Where(orm.ColEq("orders.user_id", "users.id")))
func ExistsQuery[T any](q *Query[T]) Predicate {
	return Predicate{kind: predicateSubquery, op: "EXISTS", sub: newSubquery(stateOf(q), "1")}
}

// NotExistsQuery matches when the query returns no row.
func NotExistsQuery[T any](q *Query[T]) Predicate {
	return Predicate{kind: predicateSubquery, op: "NOT EXISTS", sub: newSubquery(stateOf(q), "1")}
}

func subqueryPredicate(column, op string, q *queryState) Predicate {
	sub := newSubquery(q, "")
	if err := singleColumn(q, op+" with a subquery"); err != nil && (sub.err == nil || sub.bind != nil) {
		sub.err, sub.bind = err, nil
	}
	return Predicate{kind: predicateSubquery, col: column, op: op, sub: sub}
}

// Sub is a query as a scalar value, (SELECT …), for SelectExpr and for an
// UpdateAll value. It must select one column and return at most one row:
//
//	db.Model[User]().Select("id").SelectExpr(orm.Sub(
//	    db.Model[Order]().SelectExpr(orm.Expr("COUNT(*)")).Where(orm.ColEq("orders.user_id", "users.id")),
//	).As("orders"))
//
// As an argument of hand-written SQL — Raw and Exec, on the context, a
// connection or a transaction — it is the query's SELECT, whatever it
// selects, written in place of its ?: write the parentheses around the ?
// yourself, as IN (?), JOIN (?) x and FROM (?) t do. It is rendered when the
// statement runs, on the statement's connection or transaction and with its
// tenant, and its arguments are bound where it stands, PostgreSQL's $N
// numbered on through it:
//
//	orm.Raw[Row]("SELECT s.id, COUNT(x.id) AS n FROM surveys s LEFT JOIN (?) x ON x.survey_id = s.id "+
//	    "WHERE s.tenant_id = ? GROUP BY s.id", orm.Sub(submissions), tenantID).All(c)
func Sub[T any](q *Query[T]) SQLExpr { return subExpr(stateOf(q)) }

func subExpr(q *queryState) SQLExpr {
	whole := newSubquery(q, "")
	sub := whole
	if err := singleColumn(q, "Sub"); err != nil && (sub.err == nil || sub.bind != nil) {
		// A scalar needs one column; hand-written SQL, which may join or
		// union it, takes the query as it is (whole).
		checked := *sub
		checked.err, checked.bind = err, nil
		sub = &checked
	}
	return SQLExpr{SQL: "(" + sub.sql + ")", Args: sub.args, sub: sub, whole: whole}
}

// SubProjection is Sub for a query read into a row type of its own
// (Query.As): a scalar (SELECT …) for SelectExpr and UpdateAll, or a
// subquery written into hand-written SQL by Raw and Exec.
//
//	orm.Raw[Day]("SELECT DISTINCT day FROM (?) held", orm.SubProjection(days))
func SubProjection[R any](p *Projection[R]) SQLExpr {
	if p == nil {
		return subExpr(nil)
	}
	return subExpr(&p.state)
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
	switch {
	case e.sub != nil:
		sql = renumber(dialect, sql, next)
	case e.nestsInserted():
		sql = expandNested(dialect, sql, e.Args, next)
	default:
		sql, _ = bindFragment(dialect, sql, e.Args, next)
	}
	if e.alias != "" {
		sql += " AS " + dialect.Quote(e.alias)
	}
	return sql
}

// nestsInserted reports whether one of the expression's arguments is
// orm.Inserted or orm.Added, written in place of its ? rather than bound.
func (e SQLExpr) nestsInserted() bool {
	if e.sub != nil || e.inserted != "" {
		return false
	}
	for _, arg := range e.Args {
		if nested, ok := arg.(SQLExpr); ok && nested.inserted != "" {
			return true
		}
	}
	return false
}

// namesInserted reports whether the expression reads the proposed row
// through orm.Inserted or orm.Added, itself or as one of its arguments.
func (e SQLExpr) namesInserted() bool {
	return e.inserted != "" || e.nestsInserted()
}

// addsInserted reports whether the expression is orm.Added or has one as
// an argument: either reads the stored row.
func (e SQLExpr) addsInserted() bool {
	if e.added {
		return true
	}
	if !e.nestsInserted() {
		return false
	}
	for _, arg := range e.Args {
		if nested, ok := arg.(SQLExpr); ok && nested.added {
			return true
		}
	}
	return false
}

// bound is the arguments the expression binds: its Args, less those
// written in place of their ? — orm.Inserted and orm.Added — and with each
// orm.InList spread into its values.
func (e SQLExpr) bound() []any {
	if !e.nestsInserted() && !hasInList(e.Args) {
		return e.Args
	}
	args := make([]any, 0, len(e.Args)+4)
	for _, arg := range e.Args {
		if nested, ok := arg.(SQLExpr); ok && nested.inserted != "" {
			continue
		}
		if list, ok := arg.(sqlbind.List); ok {
			args = append(args, list.Values()...)
			continue
		}
		args = append(args, arg)
	}
	return args
}

func hasInList(args []any) bool {
	for _, arg := range args {
		if _, ok := arg.(sqlbind.List); ok {
			return true
		}
	}
	return false
}

// expandNested numbers sql's ? markers as a fragment's are, except that one
// standing for orm.Inserted or orm.Added is replaced by the proposed row's
// column — EXCLUDED."col", `orm_new`.`col`, VALUES(`col`) — and takes no
// number. Added is parenthesised, so it stays one operand whatever
// surrounds it.
func expandNested(dialect Dialect, sql string, args []any, next *int) string {
	b := binder(dialect, next)
	b.Inline = func(index int) (string, bool) {
		nested, ok := args[index].(SQLExpr)
		if !ok || nested.inserted == "" {
			return "", false
		}
		written := nested.render(dialect, next, false)
		if nested.added {
			written = "(" + written + ")"
		}
		return written, true
	}
	out, _ := b.Bind(sql, args)
	return out
}

// failure is the error an expression carries from construction — its own,
// or one of its arguments': an expression other than orm.Inserted and
// orm.Added cannot be an argument, since it would be bound as a value.
func (e SQLExpr) failure(dialect Dialect) error {
	if e.err != nil {
		return e.err
	}
	if e.sub != nil {
		return e.sub.err
	}
	if e.inserted == "" {
		if err := fragmentErr(dialect, "orm.Expr", e.SQL, e.Args); err != nil {
			return err
		}
	}
	for _, arg := range e.Args {
		nested, ok := arg.(SQLExpr)
		if !ok {
			continue
		}
		if nested.err != nil {
			return nested.err
		}
		if nested.inserted == "" || nested.alias != "" {
			return errors.New("orm: an expression's argument is bound as a value, and an expression cannot be: " +
				"only orm.Inserted and orm.Added are written in place of their ?; write any other into the SQL")
		}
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
func predicatesErr(dialect Dialect, predicates []Predicate) error {
	if err := columnsErr(predicates); err != nil {
		return err
	}
	for _, predicate := range predicates {
		if predicate.sub != nil && predicate.sub.err != nil {
			return predicate.sub.err
		}
		if expression, ok := comparedExpression(predicate); ok {
			if err := expression.failure(dialect); err != nil {
				return err
			}
		}
		if predicate.kind == predicateRaw {
			if err := fragmentErr(dialect, "orm.RawPredicate", predicate.raw, predicate.args); err != nil {
				return err
			}
		}
		if err := predicatesErr(dialect, predicate.parts); err != nil {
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
	sql := renumber(dialect, p.sub.render(dialect, wrapped), next)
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
	return as[T](q.state.fromSub(alias, newSubquery(stateOf(sub), "")))
}

func (q *queryState) fromSub(alias string, from *subquery) *queryState {
	next := q.clone()
	if err := CheckIdentifier(alias); err != nil {
		next.err = err
		return next
	}
	next.from = from
	next.addLazy(next.from.bind != nil)
	next.table = alias
	next.softDeleteColumn, next.withTrashed, next.onlyTrashed = "", false, false
	return next
}
