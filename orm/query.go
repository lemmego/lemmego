package orm

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"time"
	"unsafe"
)

// Numeric constrains the aggregate helpers that only make sense over numbers.
type Numeric interface {
	~int | ~int8 | ~int16 | ~int32 | ~int64 |
		~uint | ~uint8 | ~uint16 | ~uint32 | ~uint64 |
		~float32 | ~float64
}

type joinClause struct {
	kind  string
	table string
	alias string
	on    Predicate
}

// Query is an immutable, chainable query over T. Every builder method returns
// a copy, so a partially built query can be shared and branched safely.
//
// Its state names no T, so it lives in queryState, and what works on the
// state alone is a method there: compiled once, not once per model (see
// ARCHITECTURE.md on compile cost).
type Query[T any] struct {
	// state is a named field, not an embedded one: an embedded struct's
	// methods would be promoted to Query[T], and each promoted method is
	// compiled again — a shaped copy and a wrapper — for every model.
	state queryState
}

// queryState is everything a Query holds. None of it depends on T.
type queryState struct {
	// model is T, recorded once so that what needs only its reflect.Type
	// is a method of the state rather than of every Query[T].
	model reflect.Type

	db       *DB
	executor executor
	dialect  Dialect
	table    string

	columns     []string
	selectExprs []SQLExpr
	preds       []Predicate
	joins       []joinClause
	groups      []string
	groupExprs  []SQLExpr
	having      []Predicate
	orders      []Ordering
	withs       []string
	limit       int
	offset      int

	// lock is the row-locking clause, if any. See locking.go.
	lock RowLock

	// from is a derived table read in place of table, set by FromSub.
	from *subquery

	// maxExecution is the statement's time budget. See budget.go.
	maxExecution time.Duration

	// alias names table in the statement: FROM "table" AS "alias". See
	// Alias.
	alias string

	// tenantColumn and tenantValue are resolved once from T and the handle's
	// binding, then carried through clone() and As[R] — so a reprojection or
	// a filtered query cannot accidentally read another tenant's rows. An
	// empty tenantColumn means T is not tenant-scoped.
	tenantColumn string
	tenantValue  any

	// softDeleteColumn is resolved once from T and then carried through
	// As[R], so a projection cannot accidentally read soft-deleted rows. It
	// is the column of the model whose table the query reads, and of no
	// other type: As[R] keeps the source model's and never takes R's, and
	// FromSub clears it, its T being the shape of a derived table's rows
	// rather than a model of a table. How a row is scanned never consults
	// it, so a DeletedAt on a projection always receives its column.
	softDeleteColumn string

	// changeSink is where a successful write announces itself, or nil when
	// nothing is listening. Carried by clone() and As[R] along with
	// everything else, so a filtered or reprojected query is observed too.
	//
	// It is a field rather than something recovered from executor because
	// executor is the standard library's *sql.DB or *sql.Tx — satisfied by
	// those types and not by orm.Tx — so there is nothing on a query to
	// reach the owning transaction through. See DB.Observe.
	changeSink changeSink

	// err defers a construction failure (an unmappable model, say) to the
	// point of execution, so the builder chain stays free of error returns.
	err error

	// The flags sit together so they share one word: every builder method
	// copies this struct, and its size decides the allocation's size class.
	distinct    bool
	withTrashed bool // see softDeleteColumn
	onlyTrashed bool
	// lazy says a subquery built from orm.Model[T]() sits in the query's
	// predicates, expressions or derived table, waiting for the connection
	// the query runs on to render it. Set by the builder method that added
	// it, cleared by attach. See ambient.go.
	lazy bool
}

func newQuery[T any](db *DB, exec executor, sink changeSink) *Query[T] {
	query := newUnboundQuery[T]()
	query.state.connect(db, exec, sink)
	return query
}

// connect is newQuery's body, which needs no T: the query bound to db, if
// there is one, and announcing its writes to sink.
func (q *queryState) connect(db *DB, exec executor, sink changeSink) {
	switch {
	case db == nil:
		// orm.Relation's handle, bound to nothing yet: the query binds
		// when it runs.
	case q.err == nil:
		// Fail closed at construction, so that every terminal method — All,
		// First, Count, Create, Paginate — reports a missing tenant rather
		// than one of them quietly returning everything.
		q.attach(handle{db: db, exec: exec}, false)
	default:
		q.db, q.executor, q.dialect = db, exec, db.dialect
	}
	q.changeSink = sink
}

// newQueryForTable builds a query against an already-resolved table, for
// relation loading where the model is known but the entry point is not.
func newQueryForTable[T any](db *DB, exec executor, table string, sink changeSink) *Query[T] {
	query := newQuery[T](db, exec, sink)
	query.state.table = table
	return query
}

// as views a query state as the Query[T] it belongs to. Query[T] is
// queryState and nothing else, so the two share one layout: a builder
// method of Query[T] is a forwarder to the state's, compiled once, with
// this conversion — which costs nothing — around its result. Every method
// of Query[T] is compiled again for each model, so the less each does, the
// less a model costs to compile (see ARCHITECTURE.md on compile cost).
func as[T any](q *queryState) *Query[T] {
	return (*Query[T])(unsafe.Pointer(q))
}

func (q *queryState) clone() *queryState {
	next := *q
	next.columns = append([]string(nil), q.columns...)
	next.selectExprs = append([]SQLExpr(nil), q.selectExprs...)
	next.preds = append([]Predicate(nil), q.preds...)
	next.joins = append([]joinClause(nil), q.joins...)
	next.groups = append([]string(nil), q.groups...)
	next.groupExprs = append([]SQLExpr(nil), q.groupExprs...)
	next.having = append([]Predicate(nil), q.having...)
	next.orders = append([]Ordering(nil), q.orders...)
	next.withs = append([]string(nil), q.withs...)
	next.lock.Of = append([]string(nil), q.lock.Of...)
	return &next
}

// Table overrides the table this query targets, for every terminal: what
// reads — All, First, Find, Count, Exists, Pluck, the aggregates, Paginate
// and locking reads — and what writes — Create, CreateBatch, CreateIf, the
// upserts, InsertIgnore, Update, Delete, Restore, UpdateAll, DeleteAll and an
// InsertSelect's target — so one model can stand for several tables of the
// same shape. Relations loaded with With come from each related model's own
// table: Table names this query's rows and nothing it relates to.
func (q *Query[T]) Table(name string) *Query[T] { return as[T](q.state.withTable(name)) }

func (q *queryState) withTable(name string) *queryState {
	next := q.clone()
	next.table = name
	return next
}

// Where appends predicates, combined with AND.
func (q *Query[T]) Where(predicates ...Predicate) *Query[T] { return as[T](q.state.where(predicates)) }

func (q *queryState) where(predicates []Predicate) *queryState {
	next := q.clone()
	for _, predicate := range predicates {
		if !predicate.IsZero() {
			next.preds = append(next.preds, predicate)
		}
	}
	next.addLazy(predicatesNeedBinding(predicates))
	return next
}

// Select restricts the projection to the named columns.
func (q *Query[T]) Select(columns ...string) *Query[T] { return as[T](q.state.selectColumns(columns)) }

func (q *queryState) selectColumns(columns []string) *queryState {
	next := q.clone()
	next.columns = append(next.columns, columns...)
	return next
}

// SelectExpr appends trusted SQL expressions to the projection. Values must
// be bound as expression arguments rather than interpolated into SQL.
func (q *Query[T]) SelectExpr(expressions ...SQLExpr) *Query[T] {
	return as[T](q.state.selectExpressions(expressions))
}

func (q *queryState) selectExpressions(expressions []SQLExpr) *queryState {
	next := q.clone()
	next.selectExprs = append(next.selectExprs, expressions...)
	next.addLazy(exprsNeedBinding(expressions))
	return next
}

func (q *Query[T]) Distinct() *Query[T] { return as[T](q.state.setDistinct()) }

func (q *queryState) setDistinct() *queryState {
	next := q.clone()
	next.distinct = true
	return next
}

func (q *Query[T]) OrderBy(orderings ...Ordering) *Query[T] { return as[T](q.state.orderBy(orderings)) }

func (q *queryState) orderBy(orderings []Ordering) *queryState {
	next := q.clone()
	next.orders = append(next.orders, orderings...)
	return next
}

func (q *Query[T]) GroupBy(columns ...string) *Query[T] { return as[T](q.state.groupBy(columns)) }

func (q *queryState) groupBy(columns []string) *queryState {
	next := q.clone()
	next.groups = append(next.groups, columns...)
	return next
}

// GroupByExpr groups by expressions — orm.Expr("date(created_at)") — where
// GroupBy takes column names only.
func (q *Query[T]) GroupByExpr(expressions ...SQLExpr) *Query[T] {
	return as[T](q.state.groupByExpressions(expressions))
}

func (q *queryState) groupByExpressions(expressions []SQLExpr) *queryState {
	next := q.clone()
	next.groupExprs = append(next.groupExprs, expressions...)
	next.addLazy(exprsNeedBinding(expressions))
	return next
}

func (q *Query[T]) Having(predicates ...Predicate) *Query[T] {
	return as[T](q.state.havingAlso(predicates))
}

func (q *queryState) havingAlso(predicates []Predicate) *queryState {
	next := q.clone()
	for _, predicate := range predicates {
		if !predicate.IsZero() {
			next.having = append(next.having, predicate)
		}
	}
	next.addLazy(predicatesNeedBinding(predicates))
	return next
}

func (q *Query[T]) Limit(limit int) *Query[T] { return as[T](q.state.withLimit(limit)) }

func (q *queryState) withLimit(limit int) *queryState {
	next := q.clone()
	next.limit = limit
	return next
}

func (q *Query[T]) Offset(offset int) *Query[T] { return as[T](q.state.withOffset(offset)) }

func (q *queryState) withOffset(offset int) *queryState {
	next := q.clone()
	next.offset = offset
	return next
}

// With eager-loads relations, including nested paths such as "Posts.Comments".
func (q *Query[T]) With(paths ...string) *Query[T] { return as[T](q.state.withRelations(paths)) }

func (q *queryState) withRelations(paths []string) *queryState {
	next := q.clone()
	next.withs = append(next.withs, paths...)
	return next
}

// Join adds an INNER JOIN against the table of U. LeftJoin adds a LEFT JOIN.
// The type parameter supplies the joined table name, so the join stays in
// sync with the model rather than a hand-written string.
//
// When U is soft-deletable, its soft-deleted rows do not match: the join's
// ON clause carries U's deleted_at IS NULL, qualified by its table or alias.
// It is in the ON clause rather than the WHERE so that a LeftJoin stays a
// left join — a row whose joined row is deleted is kept, with NULLs for U's
// columns, as a row with no joined row is. JoinWithTrashed and
// LeftJoinWithTrashed match deleted rows too, the join's counterpart of
// WithTrashed, which is the query's own model's and leaves joins alone.
func (q *Query[T]) Join[U any](on Predicate) *Query[T] {
	return as[T](q.state.addModelJoin(reflect.TypeFor[U](), "INNER", "", on, false))
}

func (q *Query[T]) LeftJoin[U any](on Predicate) *Query[T] {
	return as[T](q.state.addModelJoin(reflect.TypeFor[U](), "LEFT", "", on, false))
}

// JoinWithTrashed and LeftJoinWithTrashed are Join and LeftJoin matching U's
// soft-deleted rows as well — for a comment shown with the name of an author
// whose account was deleted since.
func (q *Query[T]) JoinWithTrashed[U any](on Predicate) *Query[T] {
	return as[T](q.state.addModelJoin(reflect.TypeFor[U](), "INNER", "", on, true))
}

func (q *Query[T]) LeftJoinWithTrashed[U any](on Predicate) *Query[T] {
	return as[T](q.state.addModelJoin(reflect.TypeFor[U](), "LEFT", "", on, true))
}

// JoinTable and LeftJoinTable join a table by name, for the cases where the
// joined side has no model to infer it from — a lookup table, or a caller such
// as the GPA adapter that receives the table as a runtime string.
func (q *Query[T]) JoinTable(table string, on Predicate) *Query[T] {
	return as[T](q.state.withJoin("INNER", table, "", on))
}

func (q *Query[T]) LeftJoinTable(table string, on Predicate) *Query[T] {
	return as[T](q.state.withJoin("LEFT", table, "", on))
}

// addModelJoin joins target's table. Unless withTrashed, a soft-deletable
// target's filter joins the ON condition, which every rendering of a join —
// a read's, and each database's joined UPDATE and DELETE — already carries.
func (q *queryState) addModelJoin(target reflect.Type, kind, alias string, on Predicate, withTrashed bool) *queryState {
	info, err := modelInfoFor(target)
	if err != nil {
		next := q.clone()
		next.err = err
		return next
	}
	if info.SoftDelete != nil && !withTrashed {
		reference := info.Table
		if alias != "" {
			reference = alias
		}
		on = And(on, IsNull(reference+"."+info.SoftDelete.Column))
	}
	return q.withJoin(kind, info.Table, alias, on)
}

func (q *queryState) withJoin(kind, table, alias string, on Predicate) *queryState {
	next := q.clone()
	if alias != "" {
		if err := CheckIdentifier(alias); err != nil {
			next.err = err
			return next
		}
	}
	next.joins = append(next.joins, joinClause{kind: kind, table: table, alias: alias, on: on})
	next.addLazy(predicatesNeedBinding([]Predicate{on}))
	return next
}

// Alias names the query's table in the statement — FROM "categories" AS
// "c" — so a self-join can tell its two sides apart. Columns, predicates and
// orderings then qualify it by the alias, and so do the implicit tenant and
// soft-delete filters. Alias is for reads; UpdateAll and DeleteAll refuse it.
//
//	db.Model[Category]().Alias("c").
//	    LeftJoinAs[Category]("parent", orm.ColEq("parent.id", "c.parent_id")).
//	    Select("c.id", "c.name", "parent.name AS parent_name")
func (q *Query[T]) Alias(alias string) *Query[T] { return as[T](q.state.withAlias(alias)) }

func (q *queryState) withAlias(alias string) *queryState {
	next := q.clone()
	if err := CheckIdentifier(alias); err != nil {
		next.err = err
		return next
	}
	next.alias = alias
	return next
}

// JoinAs and LeftJoinAs join U's table under an alias, which the on
// predicate and the query's columns then use: a table joined twice, or to
// itself, needs one. A soft-deletable U's filter names the alias.
func (q *Query[T]) JoinAs[U any](alias string, on Predicate) *Query[T] {
	return as[T](q.state.addModelJoin(reflect.TypeFor[U](), "INNER", alias, on, false))
}

func (q *Query[T]) LeftJoinAs[U any](alias string, on Predicate) *Query[T] {
	return as[T](q.state.addModelJoin(reflect.TypeFor[U](), "LEFT", alias, on, false))
}

// JoinAsWithTrashed and LeftJoinAsWithTrashed are JoinAs and LeftJoinAs
// matching U's soft-deleted rows as well.
func (q *Query[T]) JoinAsWithTrashed[U any](alias string, on Predicate) *Query[T] {
	return as[T](q.state.addModelJoin(reflect.TypeFor[U](), "INNER", alias, on, true))
}

func (q *Query[T]) LeftJoinAsWithTrashed[U any](alias string, on Predicate) *Query[T] {
	return as[T](q.state.addModelJoin(reflect.TypeFor[U](), "LEFT", alias, on, true))
}

// JoinTableAs and LeftJoinTableAs join a table by name under an alias.
func (q *Query[T]) JoinTableAs(table, alias string, on Predicate) *Query[T] {
	return as[T](q.state.withJoin("INNER", table, alias, on))
}

func (q *Query[T]) LeftJoinTableAs(table, alias string, on Predicate) *Query[T] {
	return as[T](q.state.withJoin("LEFT", table, alias, on))
}

// reference is how the statement names the query's table: its alias, or the
// table itself.
func (q *queryState) reference() string {
	if q.alias != "" {
		return q.alias
	}
	return q.table
}

// As reprojects the query into a different result type while keeping the
// source table, predicates, joins and ordering. This is what makes joins and
// report DTOs usable without dropping to raw SQL: Query[T] would otherwise be
// permanently locked to returning []T.
//
// The result is a Projection[R], which has the methods a read goes on to
// need rather than all of Query's: every method of a generic type is
// compiled again for each type it is used with, so a projection costs a
// fraction of what a model costs to compile.
func (q *Query[T]) As[R any]() *Projection[R] {
	return projectionOf[R](q.state.project(reflect.TypeFor[R]()))
}

// project is the state of a reprojection into model: As's body.
func (q *queryState) project(model reflect.Type) *queryState {
	return &queryState{
		model:            model,
		db:               q.db,
		executor:         q.executor,
		dialect:          q.dialect,
		table:            q.table,
		columns:          append([]string(nil), q.columns...),
		selectExprs:      append([]SQLExpr(nil), q.selectExprs...),
		preds:            append([]Predicate(nil), q.preds...),
		joins:            append([]joinClause(nil), q.joins...),
		groups:           append([]string(nil), q.groups...),
		groupExprs:       append([]SQLExpr(nil), q.groupExprs...),
		having:           append([]Predicate(nil), q.having...),
		orders:           append([]Ordering(nil), q.orders...),
		limit:            q.limit,
		offset:           q.offset,
		distinct:         q.distinct,
		lock:             RowLock{Strength: q.lock.Strength, Wait: q.lock.Wait, Of: append([]string(nil), q.lock.Of...)},
		from:             q.from,
		maxExecution:     q.maxExecution,
		alias:            q.alias,
		tenantColumn:     q.tenantColumn,
		tenantValue:      q.tenantValue,
		softDeleteColumn: q.softDeleteColumn,
		withTrashed:      q.withTrashed,
		onlyTrashed:      q.onlyTrashed,
		changeSink:       q.changeSink,
		lazy:             q.lazy,
		err:              q.err,
	}
}

// WithTrashed includes soft-deleted rows. OnlyTrashed returns just those.
// Both are about the query's own model; a joined model's deleted rows are
// matched by JoinWithTrashed and its siblings.
func (q *Query[T]) WithTrashed() *Query[T] { return as[T](q.state.trashed(true, false)) }

func (q *Query[T]) OnlyTrashed() *Query[T] { return as[T](q.state.trashed(false, true)) }

func (q *queryState) trashed(with, only bool) *queryState {
	next := q.clone()
	next.withTrashed = with
	next.onlyTrashed = only
	return next
}

// Scope applies reusable query modifiers, so common filters can be named once
// and composed.
func (q *Query[T]) Scope(scopes ...Scope[T]) *Query[T] {
	next := q
	for _, scope := range scopes {
		if scope != nil {
			next = scope(next)
		}
	}
	return next
}

// Scope is a reusable query modifier.
type Scope[T any] func(*Query[T]) *Query[T]

// scopedPredicates returns the user predicates plus the implicit tenant and
// soft-delete filters.
//
// The implicit ones are kept apart from q.preds because the bulk-mutation
// guard must only count predicates the caller actually wrote: a tenant filter
// is not consent to rewrite a whole table, and neither is a soft-delete one.
func (q *queryState) scopedPredicates() []Predicate {
	implicit := make([]Predicate, 0, 2)

	if q.tenantColumn != "" {
		// Table-qualified, because a join brings in another table that may
		// carry a column of the same name — and an ambiguous reference in a
		// tenant filter is a query that either fails or filters the wrong
		// table. newQueryForTable is called with an empty table in one
		// relation path, where there is nothing to qualify with.
		column := q.tenantColumn
		if q.table != "" {
			column = q.reference() + "." + column
		}
		implicit = append(implicit, Eq(column, q.tenantValue))
	}

	if q.softDeleteColumn != "" && !q.withTrashed {
		// Qualified beside a join, like the tenant column, so a joined table
		// with its own deleted_at does not make the filter ambiguous.
		column := q.softDeleteColumn
		if len(q.joins) > 0 && q.table != "" {
			column = q.reference() + "." + column
		}
		filter := IsNull(column)
		if q.onlyTrashed {
			filter = IsNotNull(column)
		}
		implicit = append(implicit, filter)
	}

	if len(implicit) == 0 {
		return q.preds
	}
	return append(append([]Predicate(nil), q.preds...), implicit...)
}

// SQL renders the SELECT statement and its arguments. A query built with
// orm.Model renders nothing until it is bound: its dialect decides the SQL.
// Bind it with .On(conn) to see it.
func (q *Query[T]) SQL() (string, []any) { return q.state.sql() }

func (q *queryState) sql() (string, []any) {
	query, args, err := q.buildSelect("")
	if err != nil {
		return "", nil
	}
	return query, args
}

// buildSelect compiles the statement. Clauses are emitted in execution order
// so that a single placeholder counter numbers every argument correctly under
// $N dialects.
func (q *queryState) buildSelect(projection string) (string, []any, error) {
	next := 0
	return q.buildSelectAt(projection, &next)
}

func (q *queryState) buildSelectAt(projection string, next *int) (string, []any, error) {
	if q.err != nil {
		return "", nil, q.err
	}
	if err := q.unbound(); err != nil {
		return "", nil, err
	}
	if q.table == "" {
		return "", nil, fmt.Errorf("orm: no table for %s", q.model)
	}
	if err := q.constructionErr(); err != nil {
		return "", nil, err
	}

	var builder strings.Builder
	args := make([]any, 0, 8)

	builder.WriteString("SELECT ")
	if q.distinct {
		builder.WriteString("DISTINCT ")
	}
	if projection != "" {
		builder.WriteString(projection)
	} else {
		list, projectionArgs, err := q.projection(next)
		if err != nil {
			return "", nil, err
		}
		builder.WriteString(list)
		args = append(args, projectionArgs...)
	}
	if q.from != nil {
		builder.WriteString(" FROM " + renumber(q.dialect, q.from.render(q.dialect, false), next) +
			" AS " + q.dialect.Quote(q.table))
		args = append(args, q.from.args...)
	} else {
		builder.WriteString(" FROM " + q.dialect.Quote(q.table))
		if q.alias != "" {
			builder.WriteString(" AS " + q.dialect.Quote(q.alias))
		}
	}

	joins, joinArgs := q.joinSQL(next)
	builder.WriteString(joins)
	args = append(args, joinArgs...)

	if clause, clauseArgs := compileConjunction(q.scopedPredicates(), q.dialect, next); clause != "" {
		builder.WriteString(" WHERE " + clause)
		args = append(args, clauseArgs...)
	}

	if len(q.groups)+len(q.groupExprs) > 0 {
		grouped := make([]string, 0, len(q.groups)+len(q.groupExprs))
		for _, column := range q.groups {
			grouped = append(grouped, quoteColumn(q.dialect, column))
		}
		for _, expression := range q.groupExprs {
			grouped = append(grouped, expression.render(q.dialect, next, false))
			args = append(args, expression.bound()...)
		}
		builder.WriteString(" GROUP BY " + strings.Join(grouped, ", "))
	}

	if clause, clauseArgs := compileConjunction(q.having, q.dialect, next); clause != "" {
		builder.WriteString(" HAVING " + clause)
		args = append(args, clauseArgs...)
	}

	order, orderArgs := q.orderByClause(next)
	builder.WriteString(order)
	args = append(args, orderArgs...)

	if q.limit > 0 {
		builder.WriteString(" LIMIT " + nextPlaceholder(q.dialect, next))
		args = append(args, q.limit)
	}
	if q.offset > 0 {
		builder.WriteString(" OFFSET " + nextPlaceholder(q.dialect, next))
		args = append(args, q.offset)
	}

	// The locking clause comes last, after LIMIT and OFFSET, on every
	// database that has one.
	lock, err := q.lockClause()
	if err != nil {
		return "", nil, err
	}
	if lock != "" {
		builder.WriteString(" " + lock)
	}
	return builder.String(), args, nil
}

// constructionErr is the first error a subquery, an expression or a derived
// table carried from construction into this query.
func (q *queryState) constructionErr() error {
	if q.from != nil && q.from.err != nil {
		return q.from.err
	}
	for _, column := range q.columns {
		if _, err := selectedColumn(q.dialect, column); err != nil {
			return err
		}
	}
	for _, column := range q.groups {
		if err := checkColumn(column, "GroupBy"); err != nil {
			return err
		}
	}
	for _, expression := range q.groupExprs {
		if err := expression.failure(q.dialect); err != nil {
			return err
		}
	}
	for _, ordering := range q.orders {
		if ordering.raw != "" {
			if err := fragmentErr(q.dialect, "orm.RawOrdering", ordering.raw, ordering.args); err != nil {
				return err
			}
		}
		if ordering.raw == "" && ordering.column != "" {
			use := "Asc"
			if ordering.direction == "DESC" {
				use = "Desc"
			}
			if err := checkColumn(ordering.column, use); err != nil {
				return err
			}
		}
	}
	for _, expression := range q.selectExprs {
		if err := expression.failure(q.dialect); err != nil {
			return err
		}
	}
	joins := make([]Predicate, len(q.joins))
	for i, join := range q.joins {
		joins[i] = join.on
	}
	for _, predicates := range [][]Predicate{q.preds, q.having, joins} {
		if err := predicatesErr(q.dialect, predicates); err != nil {
			return err
		}
	}
	return nil
}

// projection builds the explicit column list.
//
// The previous implementation emitted SELECT *, which fails against a mapper
// that rejects unknown columns: any column present in the table but absent
// from the struct broke every read. Naming the columns removes the failure
// mode entirely.
func (q *queryState) projection(next *int) (string, []any, error) {
	if len(q.columns) > 0 || len(q.selectExprs) > 0 {
		quoted := make([]string, 0, len(q.columns)+len(q.selectExprs))
		args := make([]any, 0)
		for _, column := range q.columns {
			selected, err := selectedColumn(q.dialect, column)
			if err != nil {
				return "", nil, err
			}
			quoted = append(quoted, selected)
		}
		for _, expression := range q.selectExprs {
			quoted = append(quoted, expression.render(q.dialect, next, false))
			args = append(args, expression.bound()...)
		}
		return strings.Join(quoted, ", "), args, nil
	}

	info, err := modelInfoFor(q.model)
	if err != nil {
		return "", nil, err
	}
	qualify := len(q.joins) > 0
	quoted := make([]string, len(info.Fields))
	for i, field := range info.Fields {
		if qualify {
			quoted[i] = q.dialect.Quote(q.reference()) + "." + q.dialect.Quote(field.Column)
			continue
		}
		quoted[i] = q.dialect.Quote(field.Column)
	}
	return strings.Join(quoted, ", "), nil, nil
}

func compileConjunction(predicates []Predicate, dialect Dialect, next *int) (string, []any) {
	compiled := make([]string, 0, len(predicates))
	args := make([]any, 0, len(predicates))
	for _, predicate := range predicates {
		sqlText, predicateArgs := predicate.compile(dialect, next)
		if sqlText == "" {
			continue
		}
		// A composite needs bracketing only when it sits beside another
		// predicate; on its own it already spans the whole clause.
		if predicate.kind == predicateComposite && len(predicates) > 1 {
			sqlText = "(" + sqlText + ")"
		}
		compiled = append(compiled, sqlText)
		args = append(args, predicateArgs...)
	}
	return strings.Join(compiled, " AND "), args
}

// All executes the query and eager-loads any requested relations.
func (q *Query[T]) All(ctx context.Context) ([]T, error) { return rowsOf[T](ctx, &q.state) }

// rowsOf is All's body, shared by Query and Projection: a function rather
// than a method, so that a Projection[R] reads its rows without making R a
// Query[R], whose every method would be compiled for it.
func rowsOf[T any](ctx context.Context, q *queryState) ([]T, error) {
	state, query, args, err := q.selectAll(ctx)
	if err != nil {
		return nil, err
	}
	values, err := readAll[T](ctx, state.budget(), query, args, true)
	if err != nil {
		return nil, err
	}
	if len(state.withs) > 0 && len(values) > 0 {
		// Slice elements are addressable through reflection, which is what
		// lets the loader assign into each parent in place.
		if err := state.loadRelations(ctx, reflect.ValueOf(values)); err != nil {
			return nil, err
		}
	}
	return values, nil
}

// selectAll is All up to reading the rows: the query bound, its lock
// checked and its statement rendered.
func (q *queryState) selectAll(ctx context.Context) (*queryState, string, []any, error) {
	q, err := q.bind(ctx, true)
	if err != nil {
		return nil, "", nil, err
	}
	if err := q.lockedRead(); err != nil {
		return nil, "", nil, err
	}
	query, args, err := q.buildSelect("")
	if err != nil {
		return nil, "", nil, err
	}
	return q, query, args, nil
}

// Page is one page of results plus the totals needed to render a pager.
// Encoded as JSON its keys are snake_case: items, page, per_page, total and
// total_pages.
type Page[T any] struct {
	Items      []T   `json:"items"`
	Page       int   `json:"page"`
	PerPage    int   `json:"per_page"`
	Total      int64 `json:"total"`
	TotalPages int   `json:"total_pages"`
}

// HasNext and HasPrev report whether neighbouring pages exist.
func (p *Page[T]) HasNext() bool { return p.Page < p.TotalPages }
func (p *Page[T]) HasPrev() bool { return p.Page > 1 }

// Paginate returns one page of results together with the total row count.
// Pages are 1-based.
func (q *Query[T]) Paginate(ctx context.Context, page, perPage int) (*Page[T], error) {
	return pageOf[T](ctx, &q.state, page, perPage)
}

func pageOf[T any](ctx context.Context, q *queryState, page, perPage int) (*Page[T], error) {
	window, page, perPage, total, err := q.paginate(ctx, page, perPage)
	if err != nil {
		return nil, err
	}
	items, err := rowsOf[T](ctx, window)
	if err != nil {
		return nil, err
	}
	return &Page[T]{Items: items, Page: page, PerPage: perPage, Total: total, TotalPages: totalPages(total, perPage)}, nil
}

// paginate is Paginate's work that needs no T: the query bound, the page
// and its size clamped to at least 1, the total counted, and the page's
// window of the query.
func (q *queryState) paginate(ctx context.Context, page, perPage int) (*queryState, int, int, int64, error) {
	q, err := q.bind(ctx, true)
	if err != nil {
		return nil, 0, 0, 0, err
	}
	page, perPage = max(page, 1), max(perPage, 1)

	// The count deliberately drops any limit or offset already on the query,
	// so Total reflects the whole result set rather than the page.
	total, err := q.withLimit(0).withOffset(0).count(ctx)
	if err != nil {
		return nil, 0, 0, 0, err
	}
	return q.withLimit(perPage).withOffset((page - 1) * perPage), page, perPage, total, nil
}

func totalPages(total int64, perPage int) int {
	return int((total + int64(perPage) - 1) / int64(perPage))
}

// SimplePage is one page of results without a total: whether there is a
// next page is known, and how many pages there are is not.
type SimplePage[T any] struct {
	Items   []T  `json:"items"`
	Page    int  `json:"page"`
	PerPage int  `json:"per_page"`
	HasMore bool `json:"has_more"`
}

// HasNext and HasPrev report whether neighbouring pages exist.
func (p *SimplePage[T]) HasNext() bool { return p.HasMore }
func (p *SimplePage[T]) HasPrev() bool { return p.Page > 1 }

// SimplePaginate returns one page of results and whether another follows,
// without counting the whole result set: it reads perPage+1 rows and keeps
// perPage. On a large table a COUNT can cost more than the page itself, and a
// "next" link needs only to know there is one. Pages are 1-based.
func (q *Query[T]) SimplePaginate(ctx context.Context, page, perPage int) (*SimplePage[T], error) {
	window, page, perPage, err := q.state.simplePaginate(ctx, page, perPage)
	if err != nil {
		return nil, err
	}
	items, err := rowsOf[T](ctx, window)
	if err != nil {
		return nil, err
	}
	more := len(items) > perPage
	if more {
		items = items[:perPage]
	}
	return &SimplePage[T]{Items: items, Page: page, PerPage: perPage, HasMore: more}, nil
}

func (q *queryState) simplePaginate(ctx context.Context, page, perPage int) (*queryState, int, int, error) {
	q, err := q.bind(ctx, true)
	if err != nil {
		return nil, 0, 0, err
	}
	page, perPage = max(page, 1), max(perPage, 1)
	return q.withLimit(perPage + 1).withOffset((page - 1) * perPage), page, perPage, nil
}

// First returns the first matching row, or ErrNotFound.
func (q *Query[T]) First(ctx context.Context) (*T, error) {
	first, err := q.state.first(ctx)
	return firstOf[T](ctx, first, err)
}

// firstOf reads the first row of q, a query First or Find prepared — or
// reports the error preparing it failed with.
func firstOf[T any](ctx context.Context, q *queryState, err error) (*T, error) {
	if err != nil {
		return nil, err
	}
	values, err := rowsOf[T](ctx, q)
	if err != nil {
		return nil, err
	}
	if len(values) == 0 {
		return nil, ErrNotFound
	}
	return &values[0], nil
}

// first is the query First reads: limited to one row and bound, in one
// copy.
func (q *queryState) first(ctx context.Context) (*queryState, error) {
	next := q.withLimit(1)
	if err := next.bindOwned(ctx, true); err != nil {
		return nil, err
	}
	return next, nil
}

// Find looks a row up by primary key. A composite key takes one value per
// column, in declaration order.
func (q *Query[T]) Find(ctx context.Context, keys ...any) (*T, error) {
	found, err := q.state.find(ctx, keys)
	return firstOf[T](ctx, found, err)
}

// find is the query Find reads: one clone for the key, whatever its width,
// limited and bound in place.
func (q *queryState) find(ctx context.Context, keys []any) (*queryState, error) {
	info, err := modelInfoFor(q.model)
	if err != nil {
		return nil, err
	}
	if len(info.PrimaryKeys) == 0 {
		return nil, fmt.Errorf("orm: model %s has no primary key", info.Type)
	}
	if len(keys) != len(info.PrimaryKeys) {
		return nil, fmt.Errorf("orm: %s is keyed on %d columns, got %d key values",
			info.Type, len(info.PrimaryKeys), len(keys))
	}
	var buffer [4]Predicate
	predicates := buffer[:0]
	for i, key := range info.PrimaryKeys {
		predicates = append(predicates, Eq(key.Column, keys[i]))
	}
	query := q.where(predicates)
	query.limit = 1
	if err := query.bindOwned(ctx, true); err != nil {
		return nil, err
	}
	return query, nil
}

// Pluck reads a single column across all matching rows.
func (q *Query[T]) Pluck[V any](ctx context.Context, column string) ([]V, error) {
	state, query, args, err := q.state.pluck(ctx, column)
	if err != nil {
		return nil, err
	}
	return readAll[V](ctx, state.budget(), query, args, false)
}

func (q *queryState) pluck(ctx context.Context, column string) (*queryState, string, []any, error) {
	q, err := q.bind(ctx, true)
	if err != nil {
		return nil, "", nil, err
	}
	if err := q.lockedRead(); err != nil {
		return nil, "", nil, err
	}
	if err := checkColumn(column, "Pluck"); err != nil {
		return nil, "", nil, err
	}
	query, args, err := q.buildSelect(quoteColumn(q.dialect, column))
	if err != nil {
		return nil, "", nil, err
	}
	return q, query, args, nil
}

// Sum, Avg, Min and Max evaluate an aggregate over the current predicates.
func (q *Query[T]) Sum[V Numeric](ctx context.Context, column string) (V, error) {
	return aggregate[V](ctx, &q.state, "SUM", column)
}

func (q *Query[T]) Avg[V Numeric](ctx context.Context, column string) (V, error) {
	return aggregate[V](ctx, &q.state, "AVG", column)
}

func (q *Query[T]) Min[V any](ctx context.Context, column string) (V, error) {
	return aggregate[V](ctx, &q.state, "MIN", column)
}

func (q *Query[T]) Max[V any](ctx context.Context, column string) (V, error) {
	return aggregate[V](ctx, &q.state, "MAX", column)
}

// aggregate reads one aggregate of the query. It is generic in the value
// read and not in the model, so Count's int64 is compiled once, not once
// per model.
func aggregate[V any](ctx context.Context, q *queryState, function, column string) (V, error) {
	var zero V
	q, err := q.bind(ctx, true)
	if err != nil {
		return zero, err
	}
	if err := q.lockedRead(); err != nil {
		return zero, err
	}
	query, args, err := q.aggregateSQL(function, column)
	if err != nil {
		return zero, err
	}
	values, err := readAll[V](ctx, q.budget(), query, args, false)
	if err != nil {
		return zero, err
	}
	if len(values) == 0 {
		return zero, nil
	}
	return values[0], nil
}

// aggregateSQL renders one aggregate over the query.
//
// A plain query is SELECT SUM(col) …. Three shapes are taken over a derived
// table instead, because the plain form answers something else for them:
//
//   - Grouped: SELECT SUM(col) … GROUP BY g answers one sum per group, and the
//     first group's was returned. Sum, Min and Max are taken over the groups
//     the query keeps — the SUM of each group's SUM, the MIN of each group's
//     MIN — which is the total, least or greatest over those groups' rows.
//     Avg is refused: the average of the groups' averages is not the average
//     of their rows, and no single number is the obvious answer.
//   - Distinct: SELECT DISTINCT SUM(col) applies DISTINCT to the one result
//     row. Sum and Avg add each distinct value of the column once; Min and
//     Max are the same with or without DISTINCT.
//   - Locked: PostgreSQL refuses FOR UPDATE beside an aggregate.
func (q *queryState) aggregateSQL(function, column string) (string, []any, error) {
	if column != "*" || function != "COUNT" {
		use := strings.ToUpper(function[:1]) + strings.ToLower(function[1:])
		if err := checkColumn(column, use); err != nil {
			return "", nil, err
		}
	}
	plain := q.unordered()
	value := q.dialect.Quote("orm_value")
	outer := function + "(" + value + ")"
	switch {
	case len(q.groups) > 0:
		if function == "AVG" {
			return "", nil, errors.New("orm: Avg of a grouped query has no single answer — the average of " +
				"the groups' averages is not the average of their rows; select AVG per group with SelectExpr " +
				"and As, or divide a Sum by a Count")
		}
		inner, args, err := plain.buildSelect(function + "(" + quoteColumn(q.dialect, column) + ") AS " + value)
		return derivedAggregate(q.dialect, outer, inner), args, err
	case q.distinct && (function == "MIN" || function == "MAX"):
		plain = plain.clone()
		plain.distinct = false
		if q.lock.Strength == LockNone {
			query, args, err := plain.buildSelect(function + "(" + quoteColumn(q.dialect, column) + ")")
			return query, args, err
		}
		fallthrough
	case q.distinct, q.lock.Strength != LockNone:
		inner, args, err := plain.buildSelect(quoteColumn(q.dialect, column) + " AS " + value)
		return derivedAggregate(q.dialect, outer, inner), args, err
	}
	return plain.buildSelect(function + "(" + quoteColumn(q.dialect, column) + ")")
}

// unordered drops ORDER BY, which is meaningless for an aggregate and which
// Postgres rejects when the select list is an aggregate with no GROUP BY:
// "column must appear in the GROUP BY clause or be used in an aggregate
// function". Paginate hits this, since it counts the query it is about to
// page over.
func (q *queryState) unordered() *queryState {
	if len(q.orders) == 0 {
		return q
	}
	next := q.clone()
	next.orders = nil
	return next
}

// Count reports how many rows the query returns. quoteColumn leaves "*"
// alone, so a plain query renders as COUNT(*).
//
// A grouped or Distinct query is counted as a derived table, because COUNT(*)
// beside GROUP BY counts each group's rows — and Count read the first
// group's — while SELECT DISTINCT COUNT(*) counts every row. So
// GroupBy("user_id").Count is the number of users, and Distinct().Count the
// number of distinct rows, which is what Paginate's Total needs too.
func (q *Query[T]) Count(ctx context.Context) (int64, error) { return q.state.count(ctx) }

func (q *queryState) count(ctx context.Context) (int64, error) {
	q, err := q.bind(ctx, true)
	if err != nil {
		return 0, err
	}
	switch {
	case q.distinct:
		return countDerived(ctx, q, "")
	case len(q.groups) > 0, q.lock.Strength != LockNone:
		return countDerived(ctx, q, "1")
	}
	return aggregate[int64](ctx, q, "COUNT", "*")
}

// countDerived counts the rows of the query as a derived table:
// SELECT COUNT(*) FROM (SELECT <projection> …) AS "orm_rows". An empty
// projection is the query's own, which a Distinct query needs.
func countDerived(ctx context.Context, q *queryState, projection string) (int64, error) {
	if err := q.lockedRead(); err != nil {
		return 0, err
	}
	inner, args, err := q.unordered().buildSelect(projection)
	if err != nil {
		return 0, err
	}
	values, err := readAll[int64](ctx, q.budget(), derivedAggregate(q.dialect, "COUNT(*)", inner), args, false)
	if err != nil {
		return 0, err
	}
	if len(values) == 0 {
		return 0, nil
	}
	return values[0], nil
}

func (q *Query[T]) Exists(ctx context.Context) (bool, error) { return q.state.exists(ctx) }

func (q *queryState) exists(ctx context.Context) (bool, error) {
	q, err := q.bind(ctx, true)
	if err != nil {
		return false, err
	}
	if err := q.lockedRead(); err != nil {
		return false, err
	}
	query, args, err := q.withLimit(1).buildSelect("1")
	if err != nil {
		return false, err
	}
	var found bool
	err = q.budget().read(ctx, query, args, func(rows *sql.Rows) error {
		found = rows.Next()
		return rows.Err()
	})
	return found, err
}

// Create inserts one entity and writes any generated key back onto it.
func (q *Query[T]) Create(ctx context.Context, entity *T) (sql.Result, error) {
	return q.state.createEntity(ctx, entity)
}

func (q *queryState) createEntity(ctx context.Context, entity any) (sql.Result, error) {
	q, err := q.bind(ctx, false)
	if err != nil {
		return nil, err
	}
	return q.create(ctx, entity)
}

// create inserts entity, a pointer to the query's model, on the handle the
// query is bound to: Create's body, and orm.Create's, which names no T.
func (q *queryState) create(ctx context.Context, entity any) (sql.Result, error) {
	if err := runBeforeCreate(ctx, entity); err != nil {
		return nil, err
	}
	info, err := modelInfoFor(q.model)
	if err != nil {
		return nil, err
	}
	// Timestamps are stamped after the hook so a hook that sets them
	// explicitly keeps the value it chose.
	if err := applyCreateTimestamps(q.db, info, entity); err != nil {
		return nil, err
	}
	query, args, err := q.insertSQL(entity)
	if err != nil {
		return nil, err
	}

	result, err := q.insert(ctx, query, args, info, entity)
	if err != nil {
		return nil, err
	}
	if err := runAfterCreate(ctx, entity); err != nil {
		return nil, err
	}
	q.observe(ctx, ChangeCreate, entity)
	return result, nil
}

// insert runs the statement and populates a generated primary key, using
// RETURNING where the dialect has it and LastInsertId where it does not.
func (q *queryState) insert(ctx context.Context, query string, args []any, info *ModelInfo, entity any) (sql.Result, error) {
	key := generatedKey(info, entity)

	if key.IsValid() && q.dialect.SupportsReturning() {
		query += " RETURNING " + q.dialect.Quote(info.PrimaryKey.Column)
		destination, finish := scanDestination(key)

		rows, done, err := queryRows(ctx, q.executor, query, args...)
		if err != nil {
			return nil, q.dialect.ClassifyError(err)
		}
		defer done()

		if !rows.Next() {
			if rowsErr := rows.Err(); rowsErr != nil {
				return nil, q.dialect.ClassifyError(rowsErr)
			}
			return nil, ErrNoRowsAffected
		}
		if err := rows.Scan(destination); err != nil {
			return nil, q.dialect.ClassifyError(err)
		}
		if finish != nil {
			finish()
		}
		return returningResult{}, nil
	}

	result, err := q.executor.ExecContext(ctx, query, args...)
	if err != nil {
		return nil, q.dialect.ClassifyError(err)
	}
	if key.IsValid() {
		if id, idErr := result.LastInsertId(); idErr == nil && id != 0 {
			setIntegerKey(key, id)
		}
	}
	return result, nil
}

// generatedKey returns the settable primary-key field when it is an
// auto-increment column still holding its zero value.
func generatedKey(info *ModelInfo, entity any) reflect.Value {
	if info.PrimaryKey == nil || (!info.PrimaryKey.AutoIncrement && !info.PrimaryKey.Default) {
		return reflect.Value{}
	}
	field, err := fieldByIndex(reflect.ValueOf(entity).Elem(), info.PrimaryKey.Index)
	if err != nil || !field.IsZero() {
		return reflect.Value{}
	}
	return field
}

func setIntegerKey(field reflect.Value, id int64) {
	switch field.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		field.SetInt(id)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		if id >= 0 {
			field.SetUint(uint64(id))
		}
	}
}

// returningResult stands in for sql.Result on the RETURNING path, where the
// driver gives us a row rather than a result.
type returningResult struct{}

func (returningResult) LastInsertId() (int64, error) {
	return 0, errors.New("orm: LastInsertId is unavailable on a RETURNING insert")
}
func (returningResult) RowsAffected() (int64, error) { return 1, nil }

// stampTenant fills a tenant-scoped entity's tenant column from the handle's
// binding, or refuses the write when the entity already names a different
// tenant.
//
// Filling it rather than requiring the caller to is the point: no handler
// writes the tenant column, so no handler can forget to, and a struct built
// from a decoded request body cannot smuggle one in. Refusing a mismatch
// rather than overwriting it is also deliberate — an entity that arrives
// carrying another tenant is a bug somewhere upstream, and silently
// rewriting it would hide the bug and move the row.
//
// Types must match exactly. A silent conversion between int and uint64 is how
// a zero ends up in a tenant column.
func (q *queryState) stampTenant(info *ModelInfo, value reflect.Value) error {
	if info.TenantKey == nil {
		return nil
	}
	if q.tenantColumn == "" {
		return fmt.Errorf("%w: %s", ErrNoTenant, info.Table)
	}

	field, err := fieldByIndex(value, info.TenantKey.Index)
	if err != nil {
		return err
	}

	if !field.IsZero() {
		if !sameTenant(field.Interface(), q.tenantValue) {
			return fmt.Errorf("%w: %s.%s is %v, handle is bound to %v",
				ErrTenantMismatch, info.Table, info.TenantKey.Column,
				field.Interface(), q.tenantValue)
		}
		return nil
	}

	bound := reflect.ValueOf(q.tenantValue)
	if !bound.IsValid() || bound.Type() != field.Type() {
		return fmt.Errorf("%w: cannot write tenant %T into %s.%s of type %s",
			ErrTenantMismatch, q.tenantValue, info.Table,
			info.TenantKey.Column, field.Type())
	}
	if !field.CanSet() {
		return fmt.Errorf("orm: tenant key %s.%s is not settable", info.Table, info.TenantKey.Column)
	}
	field.Set(bound)
	return nil
}

func (q *Query[T]) InsertSQL(entity *T) (string, []any, error) { return q.state.insertSQL(entity) }

func (q *queryState) insertSQL(entity any) (string, []any, error) {
	if err := q.unbound(); err != nil {
		return "", nil, err
	}
	table, err := q.writeTable("an insert")
	if err != nil {
		return "", nil, err
	}
	_, columns, placeholders, args, err := q.insertParts(entity)
	if err != nil {
		return "", nil, err
	}
	query := "INSERT INTO " + q.dialect.Quote(table) +
		" (" + strings.Join(columns, ", ") + ") VALUES (" + strings.Join(placeholders, ", ") + ")"
	return query, args, nil
}

func (q *queryState) insertParts(entity any) (*ModelInfo, []string, []string, []any, error) {
	info, err := modelInfoFor(q.model)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	value := reflect.ValueOf(entity)
	if !value.IsValid() || value.Kind() != reflect.Pointer || value.IsNil() {
		return nil, nil, nil, nil, fmt.Errorf("orm: cannot insert a nil %s", info.Type)
	}
	value = value.Elem()
	if err := q.stampTenant(info, value); err != nil {
		return nil, nil, nil, nil, err
	}

	columns := make([]string, 0, len(info.Fields))
	placeholders := make([]string, 0, len(info.Fields))
	args := make([]any, 0, len(info.Fields))
	next := 0
	for _, field := range info.Fields {
		fieldValue, err := fieldByIndex(value, field.Index)
		if err != nil {
			return nil, nil, nil, nil, err
		}
		if (field.AutoIncrement || field.Default) && fieldValue.IsZero() {
			continue
		}
		columns = append(columns, q.dialect.Quote(field.Column))
		placeholders = append(placeholders, nextPlaceholder(q.dialect, &next))
		args = append(args, fieldValue.Interface())
	}
	if len(columns) == 0 {
		return nil, nil, nil, nil, fmt.Errorf("orm: cannot insert %s without fields", info.Type)
	}
	return info, columns, placeholders, args, nil
}

// CreateIf inserts entity only when guard matches at statement time. Both
// queries must use the same transaction. This keeps authorization predicates
// and the insert atomic without embedding the statement in a raw SQL string.
func CreateIf[T, G any](ctx context.Context, target *Query[T], entity *T, guard *Query[G]) (sql.Result, error) {
	return createIf(ctx, stateOf(target), entity, stateOf(guard))
}

func createIf(ctx context.Context, target *queryState, entity any, guard *queryState) (sql.Result, error) {
	if target != nil && guard != nil {
		var err error
		if target, err = target.bind(ctx, false); err != nil {
			return nil, err
		}
		if guard, err = guard.bind(ctx, false); err != nil {
			return nil, err
		}
	}
	if target == nil || guard == nil {
		return nil, fmt.Errorf("orm: CreateIf needs both target and guard queries")
	}
	if executorIdentity(target.executor) == 0 || executorIdentity(target.executor) != executorIdentity(guard.executor) {
		return nil, fmt.Errorf("orm: CreateIf target and guard must share the same database transaction")
	}
	if err := runBeforeCreate(ctx, entity); err != nil {
		return nil, err
	}
	info, err := modelInfoFor(target.model)
	if err != nil {
		return nil, err
	}
	if err := applyCreateTimestamps(target.db, info, entity); err != nil {
		return nil, err
	}
	table, err := target.writeTable("CreateIf")
	if err != nil {
		return nil, err
	}
	_, columns, placeholders, args, err := target.insertParts(entity)
	if err != nil {
		return nil, err
	}
	next := len(args)
	guardSQL, guardArgs, err := guard.buildSelectAt("1", &next)
	if err != nil {
		return nil, err
	}
	query := "INSERT INTO " + target.dialect.Quote(table) +
		" (" + strings.Join(columns, ", ") + ") SELECT " + strings.Join(placeholders, ", ") +
		" WHERE EXISTS (" + guardSQL + ")"
	args = append(args, guardArgs...)
	result, err := target.insert(ctx, query, args, info, entity)
	if err != nil {
		return nil, err
	}
	if err := runAfterCreate(ctx, entity); err != nil {
		return nil, err
	}
	target.observe(ctx, ChangeCreate, entity)
	return result, nil
}

func executorIdentity(exec executor) uintptr {
	switch wrapped := exec.(type) {
	case tenantExecutor:
		return executorIdentity(wrapped.executor)
	case *loggingExecutor:
		return executorIdentity(wrapped.inner)
	case cachedPool:
		return executorIdentity(wrapped.pool)
	case pool:
		return executorIdentity(wrapped.db)
	case cachedTx:
		return executorIdentity(wrapped.tx)
	case *guardedTx:
		return executorIdentity(wrapped.inner)
	}
	value := reflect.ValueOf(exec)
	if !value.IsValid() || value.Kind() != reflect.Pointer || value.IsNil() {
		return 0
	}
	return value.Pointer()
}

// Upsert inserts the entity, or updates the named columns when a row with the
// same conflict columns already exists.
//
// With no update columns, every mapped column except the conflict columns and
// the auto-increment key is overwritten. Use InsertIgnore to insert only.
//
// A generated key is not written back: the statement may update an existing
// row rather than insert, so there is no new key to report.
func (q *Query[T]) Upsert(ctx context.Context, entity *T, conflict []string, update ...string) (sql.Result, error) {
	return q.state.upsertEntity(ctx, entity, conflict, update)
}

func (q *queryState) upsertEntity(ctx context.Context, entity any, conflict []string, update []string) (sql.Result, error) {
	q, err := q.bind(ctx, false)
	if err != nil {
		return nil, err
	}
	if len(conflict) == 0 {
		return nil, fmt.Errorf("orm: Upsert needs at least one conflict column")
	}
	info, err := modelInfoFor(q.model)
	if err != nil {
		return nil, err
	}
	if len(update) == 0 {
		update = updatableColumns(info, conflict)
		if len(update) == 0 {
			return nil, fmt.Errorf("orm: %s has no columns left to update on conflict", info.Type)
		}
	}
	return q.upsert(ctx, entity, info, conflict, update)
}

// UpsertExpr inserts or updates using trusted SQL expressions for the conflict
// assignments. Expressions keep their bind values separate and placeholders
// are numbered after the inserted values.
func (q *Query[T]) UpsertExpr(ctx context.Context, entity *T, conflict []string, assignments map[string]SQLExpr) (sql.Result, error) {
	return q.state.upsertExprWhere(ctx, entity, conflict, assignments, Predicate{})
}

// UpsertExprWhere adds a predicate to the conflict-update branch. The
// predicate is evaluated by the database against the conflicting row and the
// proposed excluded row, preserving monotonic/idempotent writes under races.
func (q *Query[T]) UpsertExprWhere(ctx context.Context, entity *T, conflict []string, assignments map[string]SQLExpr, where Predicate) (sql.Result, error) {
	return q.state.upsertExprWhere(ctx, entity, conflict, assignments, where)
}

func (q *queryState) upsertExprWhere(ctx context.Context, entity any, conflict []string, assignments map[string]SQLExpr, where Predicate) (sql.Result, error) {
	q, err := q.bind(ctx, false)
	if err != nil {
		return nil, err
	}
	assignments = bindAssignments(assignments, q.handle())
	where = bindPredicate(where, q.handle())
	if len(conflict) == 0 {
		return nil, fmt.Errorf("orm: UpsertExprWhere needs at least one conflict column")
	}
	info, err := modelInfoFor(q.model)
	if err != nil {
		return nil, err
	}
	if err := runBeforeCreate(ctx, entity); err != nil {
		return nil, err
	}
	if err := applyCreateTimestamps(q.db, info, entity); err != nil {
		return nil, err
	}
	query, args, err := q.insertSQL(entity)
	if err != nil {
		return nil, err
	}
	upserter, ok := q.dialect.(expressionUpserter)
	if !ok {
		return nil, fmt.Errorf("orm: %s does not support expression upserts", q.dialect.Name())
	}
	next := len(args)
	compiled := make(map[string]string, len(assignments))
	columns := make([]string, 0, len(assignments))
	for column := range assignments {
		columns = append(columns, column)
	}
	sort.Strings(columns)
	for _, column := range columns {
		expression := assignments[column]
		if err := expression.failure(q.dialect); err != nil {
			return nil, err
		}
		compiled[column] = q.qualifyStored(expression.render(q.dialect, &next, false))
		args = append(args, expression.bound()...)
	}
	whereSQL := ""
	if !where.IsZero() {
		var whereArgs []any
		whereSQL, whereArgs = where.compile(q.dialect, &next)
		whereSQL = q.qualifyStored(whereSQL)
		args = append(args, whereArgs...)
	}
	clause, err := upserter.UpsertExpressionClause(conflict, compiled, whereSQL)
	if err != nil {
		return nil, err
	}
	if _, mariadb := q.dialect.(mariadbDialect); mysqlFamily(q.dialect) && !mariadb {
		for _, expression := range assignments {
			if expression.namesInserted() {
				// orm.Inserted names MySQL's row alias, as an assignment
				// or inside one.
				query += " AS " + q.dialect.Quote(rowAlias)
				break
			}
		}
	}
	result, err := q.executor.ExecContext(ctx, query+" "+clause, args...)
	if err != nil {
		return nil, q.dialect.ClassifyError(err)
	}
	if err := runAfterCreate(ctx, entity); err != nil {
		return nil, err
	}
	q.observe(ctx, ChangeCreate, entity)
	return result, nil
}

// InsertIgnore inserts the entity, doing nothing if it already exists.
func (q *Query[T]) InsertIgnore(ctx context.Context, entity *T, conflict ...string) (sql.Result, error) {
	return q.state.insertIgnore(ctx, entity, conflict)
}

func (q *queryState) insertIgnore(ctx context.Context, entity any, conflict []string) (sql.Result, error) {
	q, err := q.bind(ctx, false)
	if err != nil {
		return nil, err
	}
	if len(conflict) == 0 {
		return nil, fmt.Errorf("orm: InsertIgnore needs at least one conflict column")
	}
	info, err := modelInfoFor(q.model)
	if err != nil {
		return nil, err
	}
	return q.upsert(ctx, entity, info, conflict, nil)
}

// InsertIgnoreReturning returns inserted=false when the conflict target already
// existed. It uses RETURNING rather than RowsAffected because callers such as
// one-time token redemption need an explicit inserted/no-row answer.
func (q *Query[T]) InsertIgnoreReturning(ctx context.Context, entity *T, conflict ...string) (bool, error) {
	return q.state.insertIgnoreReturning(ctx, entity, conflict)
}

func (q *queryState) insertIgnoreReturning(ctx context.Context, entity any, conflict []string) (bool, error) {
	q, err := q.bind(ctx, false)
	if err != nil {
		return false, err
	}
	if len(conflict) == 0 {
		return false, fmt.Errorf("orm: InsertIgnoreReturning needs at least one conflict column")
	}
	if !q.dialect.SupportsReturning() {
		return false, fmt.Errorf("orm: %s does not support InsertIgnoreReturning", q.dialect.Name())
	}
	info, err := modelInfoFor(q.model)
	if err != nil {
		return false, err
	}
	if err := runBeforeCreate(ctx, entity); err != nil {
		return false, err
	}
	if err := applyCreateTimestamps(q.db, info, entity); err != nil {
		return false, err
	}
	query, args, err := q.insertSQL(entity)
	if err != nil {
		return false, err
	}
	clause, err := q.dialect.UpsertClause(conflict, nil)
	if err != nil {
		return false, err
	}
	rows, done, err := queryRows(ctx, q.executor, query+" "+clause+" RETURNING "+q.dialect.Quote(conflict[0]), args...)
	if err != nil {
		return false, q.dialect.ClassifyError(err)
	}
	defer done()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return false, q.dialect.ClassifyError(err)
		}
		return false, nil
	}
	var returned any
	if err := rows.Scan(&returned); err != nil {
		return false, q.dialect.ClassifyError(err)
	}
	if err := runAfterCreate(ctx, entity); err != nil {
		return false, err
	}
	q.observe(ctx, ChangeCreate, entity)
	return true, nil
}

func (q *queryState) upsert(ctx context.Context, entity any, info *ModelInfo, conflict, update []string) (sql.Result, error) {
	if err := runBeforeCreate(ctx, entity); err != nil {
		return nil, err
	}
	if err := applyCreateTimestamps(q.db, info, entity); err != nil {
		return nil, err
	}

	query, args, err := q.insertSQL(entity)
	if err != nil {
		return nil, err
	}
	clause, err := q.dialect.UpsertClause(conflict, update)
	if err != nil {
		return nil, err
	}

	result, err := q.executor.ExecContext(ctx, query+" "+clause, args...)
	if err != nil {
		return nil, q.dialect.ClassifyError(err)
	}
	if err := runAfterCreate(ctx, entity); err != nil {
		return nil, err
	}
	// ChangeCreate for an upsert that may have updated, because the statement
	// does not say which it did: on Postgres DO NOTHING reports zero rows
	// affected and DO UPDATE reports one, which is undocumented and differs
	// on MySQL. An observer writing a whole document either way does not
	// care, and one that needed to tell them apart could not be served
	// honestly from here.
	q.observe(ctx, ChangeCreate, entity)
	return result, nil
}

// updatableColumns lists the columns an upsert should overwrite by default:
// everything mapped, minus the conflict columns and the generated key.
func updatableColumns(info *ModelInfo, conflict []string) []string {
	excluded := make(map[string]bool, len(conflict))
	for _, column := range conflict {
		excluded[column] = true
	}

	columns := make([]string, 0, len(info.Fields))
	for _, field := range info.Fields {
		if excluded[field.Column] || field.AutoIncrement {
			continue
		}
		columns = append(columns, field.Column)
	}
	return columns
}

// CreateBatch inserts many entities in a single multi-row statement.
func (q *Query[T]) CreateBatch(ctx context.Context, entities []*T) (sql.Result, error) {
	return q.state.createBatch(ctx, entityList(reflect.ValueOf(entities)))
}

func (q *queryState) createBatch(ctx context.Context, entities []any) (sql.Result, error) {
	q, err := q.bind(ctx, false)
	if err != nil {
		return nil, err
	}
	if len(entities) == 0 {
		return nil, nil
	}
	query, args, _, err := q.prepareBatch(ctx, entities)
	if err != nil {
		return nil, err
	}
	result, err := q.executor.ExecContext(ctx, query, args...)
	if err != nil {
		return nil, q.dialect.ClassifyError(err)
	}
	for _, entity := range entities {
		if err := runAfterCreate(ctx, entity); err != nil {
			return nil, err
		}
		q.observe(ctx, ChangeCreate, entity)
	}
	return result, nil
}

// entityList is a []*T as the []any the batch writes take, a nil pointer
// as a nil entity: what needs no T is compiled once.
func entityList(entities reflect.Value) []any {
	list := make([]any, entities.Len())
	for i := range list {
		if entity := entities.Index(i); !entity.IsNil() {
			list[i] = entity.Interface()
		}
	}
	return list
}

// prepareBatch runs each entity's BeforeCreate hook, stamps its timestamps
// and tenant, and renders one multi-row INSERT. It reports how many
// placeholders the statement used, for a clause appended after it.
func (q *queryState) prepareBatch(ctx context.Context, entities []any) (string, []any, int, error) {
	table, err := q.writeTable("a batch insert")
	if err != nil {
		return "", nil, 0, err
	}
	info, err := modelInfoFor(q.model)
	if err != nil {
		return "", nil, 0, err
	}
	for _, entity := range entities {
		if entity == nil {
			return "", nil, 0, fmt.Errorf("orm: cannot insert a nil %s", info.Type)
		}
		if err := runBeforeCreate(ctx, entity); err != nil {
			return "", nil, 0, err
		}
		if err := applyCreateTimestamps(q.db, info, entity); err != nil {
			return "", nil, 0, err
		}
	}

	// Auto-increment keys are omitted so the database assigns them; every row
	// must therefore share one column list.
	columns := make([]string, 0, len(info.Fields))
	fields := make([]FieldInfo, 0, len(info.Fields))
	for _, field := range info.Fields {
		if field.AutoIncrement {
			continue
		}
		columns = append(columns, q.dialect.Quote(field.Column))
		fields = append(fields, field)
	}
	if len(columns) == 0 {
		return "", nil, 0, fmt.Errorf("orm: cannot batch insert %s without fields", info.Type)
	}

	args := make([]any, 0, len(entities)*len(fields))
	tuples := make([]string, 0, len(entities))
	next := 0
	for _, entity := range entities {
		value := reflect.ValueOf(entity).Elem()
		if err := q.stampTenant(info, value); err != nil {
			return "", nil, 0, err
		}
		placeholders := make([]string, len(fields))
		for i, field := range fields {
			fieldValue, err := fieldByIndex(value, field.Index)
			if err != nil {
				return "", nil, 0, err
			}
			placeholders[i] = nextPlaceholder(q.dialect, &next)
			args = append(args, fieldValue.Interface())
		}
		tuples = append(tuples, "("+strings.Join(placeholders, ", ")+")")
	}

	query := "INSERT INTO " + q.dialect.Quote(table) +
		" (" + strings.Join(columns, ", ") + ") VALUES " + strings.Join(tuples, ", ")
	return query, args, next, nil
}

func (q *Query[T]) Update(ctx context.Context, entity *T) (sql.Result, error) {
	return q.state.updateEntity(ctx, entity)
}

func (q *queryState) updateEntity(ctx context.Context, entity any) (sql.Result, error) {
	q, err := q.bind(ctx, false)
	if err != nil {
		return nil, err
	}
	if err := runBeforeUpdate(ctx, entity); err != nil {
		return nil, err
	}
	info, err := modelInfoFor(q.model)
	if err != nil {
		return nil, err
	}
	if err := applyUpdateTimestamp(q.db, info, entity); err != nil {
		return nil, err
	}
	query, args, err := q.updateSQL(entity, nil)
	if err != nil {
		return nil, err
	}
	result, err := q.executor.ExecContext(ctx, query, args...)
	if err != nil {
		return nil, q.dialect.ClassifyError(err)
	}
	if err := runAfterUpdate(ctx, entity); err != nil {
		return nil, err
	}
	q.observe(ctx, ChangeUpdate, entity)
	return result, nil
}

// UpdateSQL writes every non-key column, or only the named ones.
func (q *Query[T]) UpdateSQL(entity *T, columns ...string) (string, []any, error) {
	return q.state.updateSQL(entity, columns)
}

func (q *queryState) updateSQL(entity any, columns []string) (string, []any, error) {
	if err := q.unbound(); err != nil {
		return "", nil, err
	}
	table, err := q.writeTable("an update")
	if err != nil {
		return "", nil, err
	}
	info, value, primaryKeys, err := q.entityKey(entity)
	if err != nil {
		return "", nil, err
	}
	only := make(map[string]bool, len(columns))
	for _, column := range columns {
		only[column] = true
	}
	isKey := make(map[string]bool, len(primaryKeys))
	for _, key := range primaryKeys {
		isKey[key.Column] = true
	}

	sets := make([]string, 0, len(info.Fields))
	args := make([]any, 0, len(info.Fields)+len(primaryKeys))
	next := 0
	for _, field := range info.Fields {
		if isKey[field.Column] {
			continue
		}
		if len(only) > 0 && !only[field.Column] {
			continue
		}
		fieldValue, fieldErr := fieldByIndex(value, field.Index)
		if fieldErr != nil {
			return "", nil, fieldErr
		}
		sets = append(sets, q.dialect.Quote(field.Column)+" = "+nextPlaceholder(q.dialect, &next))
		args = append(args, fieldValue.Interface())
	}
	if len(sets) == 0 {
		return "", nil, fmt.Errorf("orm: no columns to update on %s", info.Type)
	}

	where, err := q.keyPredicateSQL(value, primaryKeys, &args, &next)
	if err != nil {
		return "", nil, err
	}
	query := "UPDATE " + q.dialect.Quote(table) + " SET " + strings.Join(sets, ", ") +
		" WHERE " + where
	return query, args, nil
}

// Delete removes the entity. When the model declares a soft-delete column the
// row is marked rather than removed; ForceDelete always removes it.
func (q *Query[T]) Delete(ctx context.Context, entity *T) (sql.Result, error) {
	return q.state.deleteEntity(ctx, entity)
}

func (q *queryState) deleteEntity(ctx context.Context, entity any) (sql.Result, error) {
	q, err := q.bind(ctx, false)
	if err != nil {
		return nil, err
	}
	info, err := modelInfoFor(q.model)
	if err != nil {
		return nil, err
	}
	if info.SoftDelete != nil {
		return q.softDelete(ctx, info, entity)
	}
	return q.forceDelete(ctx, entity)
}

// ForceDelete issues a real DELETE even for a soft-deletable model.
func (q *Query[T]) ForceDelete(ctx context.Context, entity *T) (sql.Result, error) {
	return q.state.forceDeleteEntity(ctx, entity)
}

func (q *queryState) forceDeleteEntity(ctx context.Context, entity any) (sql.Result, error) {
	q, err := q.bind(ctx, false)
	if err != nil {
		return nil, err
	}
	return q.forceDelete(ctx, entity)
}

func (q *queryState) forceDelete(ctx context.Context, entity any) (sql.Result, error) {
	if err := runBeforeDelete(ctx, entity); err != nil {
		return nil, err
	}
	query, args, err := q.deleteSQL(entity)
	if err != nil {
		return nil, err
	}
	result, err := q.executor.ExecContext(ctx, query, args...)
	if err != nil {
		return nil, q.dialect.ClassifyError(err)
	}
	if err := runAfterDelete(ctx, entity); err != nil {
		return nil, err
	}
	q.observe(ctx, ChangeDelete, entity)
	return result, nil
}

func (q *queryState) softDelete(ctx context.Context, info *ModelInfo, entity any) (sql.Result, error) {
	if err := runBeforeDelete(ctx, entity); err != nil {
		return nil, err
	}
	field, err := fieldByIndex(reflect.ValueOf(entity).Elem(), info.SoftDelete.Index)
	if err != nil {
		return nil, err
	}
	if err := setTime(field, q.db.now()); err != nil {
		return nil, err
	}

	query, args, err := q.updateSQL(entity, []string{info.SoftDelete.Column})
	if err != nil {
		return nil, err
	}
	result, err := q.executor.ExecContext(ctx, query, args...)
	if err != nil {
		return nil, q.dialect.ClassifyError(err)
	}
	if err := runAfterDelete(ctx, entity); err != nil {
		return nil, err
	}
	// ChangeDelete and not ChangeUpdate, although the statement is an UPDATE. What a
	// soft delete means to everything downstream is that the row is gone,
	// and an observer told "updated" would reindex a row it should remove.
	q.observe(ctx, ChangeDelete, entity)
	return result, nil
}

// Restore clears the soft-delete marker on an entity.
func (q *Query[T]) Restore(ctx context.Context, entity *T) (sql.Result, error) {
	return q.state.restore(ctx, entity)
}

func (q *queryState) restore(ctx context.Context, entity any) (sql.Result, error) {
	q, err := q.bind(ctx, false)
	if err != nil {
		return nil, err
	}
	info, err := modelInfoFor(q.model)
	if err != nil {
		return nil, err
	}
	if info.SoftDelete == nil {
		return nil, fmt.Errorf("orm: model %s is not soft-deletable", info.Type)
	}
	field, err := fieldByIndex(reflect.ValueOf(entity).Elem(), info.SoftDelete.Index)
	if err != nil {
		return nil, err
	}
	field.SetZero()

	query, args, err := q.updateSQL(entity, []string{info.SoftDelete.Column})
	if err != nil {
		return nil, err
	}
	result, err := q.executor.ExecContext(ctx, query, args...)
	if err != nil {
		return nil, q.dialect.ClassifyError(err)
	}
	// Observed although Restore runs no AfterUpdate entity hook, which is a
	// pre-existing asymmetry and not one to fix by staying silent here: a
	// restored row that nothing announces stays missing from every index
	// that removed it on the delete, and the only way back is a reimport.
	q.observe(ctx, ChangeUpdate, entity)
	return result, nil
}

func (q *Query[T]) DeleteSQL(entity *T) (string, []any, error) { return q.state.deleteSQL(entity) }

func (q *queryState) deleteSQL(entity any) (string, []any, error) {
	if err := q.unbound(); err != nil {
		return "", nil, err
	}
	table, err := q.writeTable("a delete")
	if err != nil {
		return "", nil, err
	}
	_, value, primaryKeys, err := q.entityKey(entity)
	if err != nil {
		return "", nil, err
	}
	args := make([]any, 0, len(primaryKeys))
	next := 0
	where, err := q.keyPredicateSQL(value, primaryKeys, &args, &next)
	if err != nil {
		return "", nil, err
	}
	return "DELETE FROM " + q.dialect.Quote(table) + " WHERE " + where, args, nil
}

// orderByClause renders " ORDER BY …", or "" for an unordered query, and
// the arguments a RawOrdering binds, numbered from next.
func (q *queryState) orderByClause(next *int) (string, []any) {
	ordered := make([]string, 0, len(q.orders))
	var args []any
	for _, ordering := range q.orders {
		if compiled, orderingArgs := ordering.compile(q.dialect, next); compiled != "" {
			ordered = append(ordered, compiled)
			args = append(args, orderingArgs...)
		}
	}
	if len(ordered) == 0 {
		return "", nil
	}
	return " ORDER BY " + strings.Join(ordered, ", "), args
}

// nativeMutationLimiter is implemented by a dialect whose UPDATE and DELETE
// take ORDER BY and LIMIT themselves: MySQL and MariaDB. The others limit a
// mutation through its primary key instead.
type nativeMutationLimiter interface{ nativeMutationLimit() }

func (mysqlDialect) nativeMutationLimit() {}

// mutationScope renders what follows the SET list of an UPDATE, or the table
// of a DELETE: the WHERE clause, and the limit and order where there is one.
//
// A Limit used to be dropped here, so Limit(5000).DeleteAll deleted every
// matching row. It is applied: natively on MySQL and MariaDB, and on
// PostgreSQL, SQLite and libSQL as WHERE key IN (SELECT key … ORDER BY …
// LIMIT n), which needs no compile-time option and works on each. What a
// mutation cannot apply — a join, a GROUP BY, an offset — is refused rather
// than dropped.
func (q *queryState) mutationScope(operation string, next *int) (string, []any, error) {
	switch {
	case len(q.groups) > 0 || len(q.having) > 0:
		return "", nil, fmt.Errorf("orm: %s cannot apply GroupBy or Having", operation)
	case q.offset > 0:
		return "", nil, fmt.Errorf("orm: %s cannot skip rows; Offset is not applied to a mutation", operation)
	case q.from != nil:
		return "", nil, fmt.Errorf("orm: %s cannot change a derived table; FromSub is for reads", operation)
	case q.alias != "":
		return "", nil, fmt.Errorf("orm: %s does not take an Alias; name the table itself", operation)
	}
	if err := q.constructionErr(); err != nil {
		return "", nil, err
	}
	predicates, err := forMutationOf(q.dialect, q.table, q.scopedPredicates())
	if err != nil {
		return "", nil, err
	}

	where, args := compileConjunction(predicates, q.dialect, next)
	_, native := q.dialect.(nativeMutationLimiter)

	if native {
		// MySQL applies the order even without a limit: it is the order the
		// rows are changed in, which a unique column being shifted needs.
		order, orderArgs := q.orderByClause(next)
		clause := " WHERE " + where + order
		args = append(args, orderArgs...)
		if q.limit > 0 {
			clause += " LIMIT " + nextPlaceholder(q.dialect, next)
			args = append(args, q.limit)
		}
		return clause, args, nil
	}
	if q.limit <= 0 {
		// Without a limit the order changes nothing about which rows match,
		// and neither PostgreSQL nor SQLite takes it on a mutation.
		return " WHERE " + where, args, nil
	}

	keys, err := q.limitKeys(operation)
	if err != nil {
		return "", nil, err
	}
	list := strings.Join(keys, ", ")
	target := list
	if len(keys) > 1 {
		target = "(" + list + ")"
	}
	order, orderArgs := q.orderByClause(next)
	inner := "SELECT " + list + " FROM " + q.dialect.Quote(q.table) + " WHERE " + where +
		order + " LIMIT " + nextPlaceholder(q.dialect, next)
	args = append(append(args, orderArgs...), q.limit)
	return " WHERE " + target + " IN (" + inner + ")", args, nil
}

// limitKeys are the columns a limited UPDATE or DELETE on PostgreSQL, SQLite
// or libSQL addresses its rows by: the model's primary key, or — for a
// table-only query, whose struct names no key — the row's own address.
func (q *queryState) limitKeys(operation string) ([]string, error) {
	info, err := modelInfoFor(q.model)
	if errors.Is(err, errNoMappableFields) {
		if address, ok := rowAddress(q.dialect); ok {
			return address, nil
		}
		return nil, fmt.Errorf("orm: a Limit on %s of a table-only query addresses rows by their physical "+
			"address, which %s has none of; give the model its primary key", operation, q.dialect.Name())
	}
	if err != nil {
		return nil, err
	}
	if len(info.PrimaryKeys) == 0 {
		return nil, fmt.Errorf("orm: a Limit on %s addresses rows by primary key, and %s has none", operation, info.Type)
	}
	keys := make([]string, len(info.PrimaryKeys))
	for i, key := range info.PrimaryKeys {
		keys[i] = q.dialect.Quote(key.Column)
	}
	return keys, nil
}

// rowAddress is how a dialect names one row without a key: PostgreSQL's
// ctid, with the tableoid beside it because a ctid is unique only within one
// table and a partitioned or inherited table spans several, and SQLite's
// rowid. Within one statement the address is stable, and PostgreSQL
// answers ctid = … with a TID scan, so the batch costs what a key would.
func rowAddress(dialect Dialect) ([]string, bool) {
	if marks, ok := dialect.(questionMarks); ok {
		dialect = marks.Dialect
	}
	switch dialect.(type) {
	case postgresDialect:
		return []string{"tableoid", "ctid"}, true
	case sqliteDialect, libsqlDialect:
		return []string{"rowid"}, true
	}
	return nil, false
}

// UpdateAll applies a column/value map to every matching row — or, with a
// Limit, to the first that many in the query's order.
//
// A predicate is mandatory: an unfiltered UPDATE is almost always a mistake,
// and ErrUnsafeMutation makes it an explicit opt-in rather than a silent
// table rewrite. A column can be set from an expression, which is how an
// atomic increment is written:
//
//	q.UpdateAll(ctx, map[string]any{"views": orm.Expr("views + ?", 1)})
func (q *Query[T]) UpdateAll(ctx context.Context, values map[string]any) (sql.Result, error) {
	return q.state.updateAll(ctx, values)
}

func (q *queryState) updateAll(ctx context.Context, values map[string]any) (sql.Result, error) {
	q, err := q.bind(ctx, false)
	if err != nil {
		return nil, err
	}
	values = bindValues(values, q.handle())
	query, args, err := q.updateAllSQL(values)
	if err != nil {
		return nil, err
	}
	return q.budget().execute(ctx, query, args)
}

// UpdateAllSQL renders UpdateAll without executing it. It refuses an unfiltered
// mutation for the same reason UpdateAll does.
func (q *Query[T]) UpdateAllSQL(values map[string]any) (string, []any, error) {
	return q.state.updateAllSQL(values)
}

func (q *queryState) updateAllSQL(values map[string]any) (string, []any, error) {
	if err := q.targetErr(); err != nil {
		return "", nil, err
	}
	if len(q.preds) == 0 {
		return "", nil, ErrUnsafeMutation
	}
	if len(values) == 0 {
		return "", nil, fmt.Errorf("orm: UpdateAll requires at least one column")
	}

	if len(q.joins) > 0 {
		return q.joinedUpdateSQL(values)
	}
	next := 0
	sets, args, err := q.setClause(values, &next, false)
	if err != nil {
		return "", nil, err
	}

	clause, clauseArgs, err := q.mutationScope("UpdateAll", &next)
	if err != nil {
		return "", nil, err
	}
	query := "UPDATE " + q.dialect.Quote(q.table) + " SET " + sets + clause
	args = append(args, clauseArgs...)

	return query, args, nil
}

// setClause renders an UPDATE's assignments, columns sorted so the
// statement is the same on every run. qualify names every column with the
// target table, which MySQL needs beside a join.
func (q *queryState) setClause(values map[string]any, next *int, qualify bool) (string, []any, error) {
	columns, err := orderAssignments(q.dialect, q.table, values)
	if err != nil {
		return "", nil, err
	}

	sets := make([]string, len(columns))
	args := make([]any, 0, len(columns))
	for i, column := range columns {
		if err := checkColumn(column, "UpdateAll"); err != nil {
			return "", nil, err
		}
		target := quoteColumn(q.dialect, column)
		if qualify && !strings.Contains(column, ".") {
			target = q.dialect.Quote(q.table) + "." + target
		}
		sets[i] = target + " = "
		switch value := values[column].(type) {
		case SQLExpr:
			if err := value.failure(q.dialect); err != nil {
				return "", nil, err
			}
			// MySQL reads the table it updates only from a derived table
			// (error 1093 otherwise).
			wrapped := value.sub != nil && mysqlFamily(q.dialect) && value.sub.reads(q.table)
			sets[i] += value.render(q.dialect, next, wrapped)
			args = append(args, value.bound()...)
		default:
			sets[i] += nextPlaceholder(q.dialect, next)
			args = append(args, value)
		}
	}
	return strings.Join(sets, ", "), args, nil
}

// DeleteAll removes every matching row — or, with a Limit, the first that
// many in the query's order. Like UpdateAll it refuses to run without a
// predicate.
func (q *Query[T]) DeleteAll(ctx context.Context) (sql.Result, error) { return q.state.deleteAll(ctx) }

func (q *queryState) deleteAll(ctx context.Context) (sql.Result, error) {
	q, err := q.bind(ctx, false)
	if err != nil {
		return nil, err
	}
	if q.err != nil {
		return nil, q.err
	}
	if len(q.preds) == 0 {
		return nil, ErrUnsafeMutation
	}
	if q.softDeleteColumn != "" && !q.withTrashed {
		return q.updateAll(ctx, map[string]any{q.softDeleteColumn: q.db.now()})
	}
	return q.forceDeleteAll(ctx)
}

// ForceDeleteAll removes matching rows outright, even for a soft-deletable
// model. It carries the same predicate requirement as DeleteAll.
func (q *Query[T]) ForceDeleteAll(ctx context.Context) (sql.Result, error) {
	return q.state.forceDeleteAllChecked(ctx)
}

func (q *queryState) forceDeleteAllChecked(ctx context.Context) (sql.Result, error) {
	q, err := q.bind(ctx, false)
	if err != nil {
		return nil, err
	}
	if q.err != nil {
		return nil, q.err
	}
	if len(q.preds) == 0 {
		return nil, ErrUnsafeMutation
	}
	return q.forceDeleteAll(ctx)
}

func (q *queryState) forceDeleteAll(ctx context.Context) (sql.Result, error) {
	query, args, err := q.deleteAllSQL()
	if err != nil {
		return nil, err
	}
	return q.budget().execute(ctx, query, args)
}

// DeleteAllSQL renders the DELETE that ForceDeleteAll runs, and that DeleteAll
// runs for a model without soft deletes. It refuses an unfiltered delete.
func (q *Query[T]) DeleteAllSQL() (string, []any, error) { return q.state.deleteAllSQL() }

func (q *queryState) deleteAllSQL() (string, []any, error) {
	if err := q.targetErr(); err != nil {
		return "", nil, err
	}
	if len(q.preds) == 0 {
		return "", nil, ErrUnsafeMutation
	}
	if len(q.joins) > 0 {
		return q.joinedDeleteSQL()
	}
	next := 0
	clause, args, err := q.mutationScope("DeleteAll", &next)
	if err != nil {
		return "", nil, err
	}
	return "DELETE FROM " + q.dialect.Quote(q.table) + clause, args, nil
}

// writeTable is the table an entity's INSERT, UPDATE or DELETE names: the
// query's own, after any Table override, as a read's and a bulk write's
// are. It reports the error the query was built with — an unbound handle
// on a tenant-scoped model, say — before anything is written, and refuses
// a derived table, which FromSub reads and nothing can write.
func (q *queryState) writeTable(operation string) (string, error) {
	if q.err != nil {
		return "", q.err
	}
	if q.from != nil {
		return "", fmt.Errorf("orm: %s cannot write to a derived table; FromSub is for reads", operation)
	}
	return q.table, nil
}

// targetErr is why a bulk mutation has nothing to change: the error the
// query was built with, or no table — a table-only query on an unnamed
// struct that was never given one with Table.
func (q *queryState) targetErr() error {
	if q.err != nil {
		return q.err
	}
	if err := q.unbound(); err != nil {
		return err
	}
	if q.table == "" {
		return fmt.Errorf("orm: no table for %s; name it with Table", q.model)
	}
	return nil
}

// DeleteInBatches deletes the matching rows size at a time, in the query's
// order, until a batch deletes fewer than size. Each batch is a statement of
// its own, so on the connection each commits as it goes and no lock is held
// across the whole delete; inside a transaction they are all part of it.
// It stops between batches when ctx is done, and reports how many rows it
// deleted either way.
//
// A soft-deletable model is soft-deleted, as DeleteAll does, and the rows it
// marks leave the query, so the loop ends. A Limit already on the query is
// replaced by size.
func (q *Query[T]) DeleteInBatches(ctx context.Context, size int) (int64, error) {
	return q.state.deleteInBatches(ctx, size)
}

func (q *queryState) deleteInBatches(ctx context.Context, size int) (int64, error) {
	q, err := q.bind(ctx, false)
	if err != nil {
		return 0, err
	}
	if size < 1 {
		return 0, fmt.Errorf("orm: DeleteInBatches needs a batch size of at least 1, got %d", size)
	}
	batch := q.withLimit(size)
	var total int64
	for {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		result, err := batch.deleteAll(ctx)
		if err != nil {
			return total, err
		}
		deleted, err := result.RowsAffected()
		if err != nil {
			return total, err
		}
		total += deleted
		if deleted < int64(size) {
			return total, nil
		}
	}
}

// applyCreateTimestamps fills CreatedAt and UpdatedAt when they are still
// unset, leaving any value the caller or a hook chose in place.
//
// Stamps are taken in UTC. A naive column (Postgres TIMESTAMP, MySQL DATETIME)
// keeps no offset, so writing local time and reading it back yields a value
// shifted by the machine's zone offset. Normalising to UTC makes the round
// trip exact whether or not the column is timezone-aware.
func applyCreateTimestamps(db *DB, info *ModelInfo, entity any) error {
	if info.CreatedAt == nil && info.UpdatedAt == nil {
		return nil
	}
	now := db.now()
	value := reflect.ValueOf(entity).Elem()
	for _, column := range []*FieldInfo{info.CreatedAt, info.UpdatedAt} {
		if column == nil {
			continue
		}
		field, err := fieldByIndex(value, column.Index)
		if err != nil {
			return err
		}
		if timeIsSet(field) {
			continue
		}
		if err := setTime(field, now); err != nil {
			return err
		}
	}
	return nil
}

// applyUpdateTimestamp always refreshes UpdatedAt, which is the point of it.
func applyUpdateTimestamp(db *DB, info *ModelInfo, entity any) error {
	if info.UpdatedAt == nil {
		return nil
	}
	field, err := fieldByIndex(reflect.ValueOf(entity).Elem(), info.UpdatedAt.Index)
	if err != nil {
		return err
	}
	return setTime(field, db.now())
}

func (q *queryState) entityKey(entity any) (*ModelInfo, reflect.Value, []FieldInfo, error) {
	info, err := modelInfoFor(q.model)
	if err != nil {
		return nil, reflect.Value{}, nil, err
	}
	value := reflect.ValueOf(entity)
	if value.IsNil() {
		return nil, reflect.Value{}, nil, fmt.Errorf("orm: cannot mutate a nil %s", info.Type)
	}
	if len(info.PrimaryKeys) == 0 {
		return nil, reflect.Value{}, nil, fmt.Errorf("orm: model %s has no primary key", info.Type)
	}

	// An entity that names a different tenant is refused here, loudly, rather
	// than left to the WHERE clause.
	//
	// The predicate alone would make the statement affect zero rows, which is
	// safe but silent — and a caller who sees a successful Update that changed
	// nothing will not go looking for the reason. Handing a row from another
	// tenant to a write is a bug somewhere above this call, and it should read
	// like one. A zero value is fine: the predicate still scopes the
	// statement, so an entity that simply never carried a tenant is updated
	// within the bound one or not at all.
	if info.TenantKey != nil && q.tenantColumn != "" {
		field, err := fieldByIndex(value.Elem(), info.TenantKey.Index)
		if err != nil {
			return nil, reflect.Value{}, nil, err
		}
		if !field.IsZero() && !sameTenant(field.Interface(), q.tenantValue) {
			return nil, reflect.Value{}, nil, fmt.Errorf(
				"%w: %s.%s is %v, handle is bound to %v",
				ErrTenantMismatch, info.Table, info.TenantKey.Column,
				field.Interface(), q.tenantValue)
		}
	}

	return info, value.Elem(), info.PrimaryKeys, nil
}

// keyPredicateSQL renders the WHERE clause addressing one row by its primary
// key, which is one column for most models and several for a composite key.
func (q *queryState) keyPredicateSQL(value reflect.Value, keys []FieldInfo, args *[]any, next *int) (string, error) {
	clauses := make([]string, 0, len(keys)+1)
	for _, key := range keys {
		keyValue, err := fieldByIndex(value, key.Index)
		if err != nil {
			return "", err
		}
		*args = append(*args, keyValue.Interface())
		clauses = append(clauses, q.dialect.Quote(key.Column)+" = "+nextPlaceholder(q.dialect, next))
	}

	// The tenant filter belongs here and not in scopedPredicates, because
	// none of the statements that address a single row by its key go through
	// that function: UpdateSQL, DeleteSQL, softDelete, forceDelete and
	// Restore all build their WHERE from this one. Without this line, an
	// entity loaded somewhere else and handed to Update would be written
	// across tenants — row-level security would refuse it, but this package
	// should not be the layer that tried.
	if q.tenantColumn != "" {
		*args = append(*args, q.tenantValue)
		clauses = append(clauses, q.dialect.Quote(q.tenantColumn)+" = "+nextPlaceholder(q.dialect, next))
	}

	return strings.Join(clauses, " AND "), nil
}

// RawQuery is a typed handle over hand-written SQL.
//
// The SQL is written with ? placeholders on every database. When it runs:
//
//   - each ? outside a string, a quoted name and a comment becomes the
//     dialect's placeholder — $1, $2, … on PostgreSQL, ? elsewhere;
//   - ?? becomes a literal ?, for PostgreSQL's jsonb operators (??, ??|, ??&);
//   - an orm.InList argument fills its ? with one placeholder per value;
//   - a statement written with $1… and no bare ? is sent as it is, and one
//     mixing the two fails with ErrMixedPlaceholders;
//   - placeholders and arguments that differ in number fail with
//     ErrArgumentCount, before anything is sent;
//   - orm.Verbatim(sql) is sent exactly as written;
//   - an orm.Sub(q) or orm.SubProjection(p) argument writes the query's
//     SELECT in place of its ?, rendered on the connection or transaction
//     the statement runs on, its arguments bound where it stands.
//
// SQL returns the statement as it was written.
type RawQuery[T any] struct {
	err          error
	executor     executor
	dialect      Dialect
	db           *DB // what a subquery argument is rendered for; nil for orm.Raw until it runs
	query        string
	args         []any
	maxExecution time.Duration
}

func (q *RawQuery[T]) SQL() (string, []any) { return q.query, q.args }

// All scans the result set. Columns the destination does not declare are
// discarded rather than treated as an error, since raw SQL routinely returns
// more than the struct models.
func (q *RawQuery[T]) All(ctx context.Context) ([]T, error) {
	if q.err != nil {
		return nil, q.err
	}
	exec, dialect := q.executor, q.dialect
	h := handle{db: q.db, exec: exec}
	if exec == nil {
		// orm.Raw: the context's transaction or connection. Never its
		// replica — a hand-written statement may write.
		var err error
		if h, err = resolve(ctx, false); err != nil {
			return nil, err
		}
		exec, dialect = h.exec, h.db.dialect
	}
	args, err := spliced(h, q.args)
	if err != nil {
		return nil, err
	}
	query, args, err := rebind(dialect, q.query, args)
	if err != nil {
		return nil, err
	}
	return readAll[T](ctx, budget{exec: exec, dialect: dialect, limit: q.maxExecution}, query, args, false)
}

// On runs the raw query on conn rather than the context's connection — a
// replica, for a hand-written read that may lag.
func (q *RawQuery[T]) On(conn *DB) *RawQuery[T] {
	next := *q
	if conn == nil {
		next.err = errors.New("orm: On needs a connection")
		return &next
	}
	next.executor, next.dialect, next.db = conn.executor(), conn.dialect, conn
	return &next
}

func (q *RawQuery[T]) First(ctx context.Context) (*T, error) {
	values, err := q.All(ctx)
	if err != nil {
		return nil, err
	}
	if len(values) == 0 {
		return nil, ErrNotFound
	}
	return &values[0], nil
}
