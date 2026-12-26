package orm

import (
	"context"
	"unsafe"
)

// Projection is a query read into R, a row type of the caller's — a report
// row, a join's columns — rather than the model whose table it reads. As
// makes one:
//
//	rows, err := db.Model[Post]().Alias("p").
//	    JoinAs[User]("u", orm.ColEq("u.id", "p.user_id")).
//	    Select("p.id", "p.title", "u.name AS author").
//	    As[PostRow]().
//	    Where(orm.Eq("p.published", true)).
//	    OrderBy(orm.Desc("p.created_at")).
//	    All(ctx)
//
// It keeps everything the query was built with — its table, predicates,
// joins, ordering, lock, tenant and soft-delete filters — and has the
// methods a read goes on to need: the builders that narrow, order, group
// and lock it, and the terminals that read it. A helper that builds one
// returns *orm.Projection[R].
//
// It is not a Query[R] because every method of a generic type is compiled
// again for each type argument, whether it is called or not: a codebase with
// hundreds of report rows compiles hundreds of copies of whatever As
// returns, so As returns a type with these few methods.
type Projection[R any] struct {
	// state is the query's, shared with Query[T]: Projection[R] has its
	// layout, and its methods forward to the state's as Query's do.
	state queryState
}

func projectionOf[R any](q *queryState) *Projection[R] {
	return (*Projection[R])(unsafe.Pointer(q))
}

// Where appends predicates, combined with AND.
func (p *Projection[R]) Where(predicates ...Predicate) *Projection[R] {
	return projectionOf[R](p.state.where(predicates))
}

// Select adds columns to the projection.
func (p *Projection[R]) Select(columns ...string) *Projection[R] {
	return projectionOf[R](p.state.selectColumns(columns))
}

// SelectExpr adds trusted SQL expressions to the projection.
func (p *Projection[R]) SelectExpr(expressions ...SQLExpr) *Projection[R] {
	return projectionOf[R](p.state.selectExpressions(expressions))
}

// OrderBy appends orderings.
func (p *Projection[R]) OrderBy(orderings ...Ordering) *Projection[R] {
	return projectionOf[R](p.state.orderBy(orderings))
}

// Latest orders newest first by created_at, or by the column named; Oldest
// oldest first.
func (p *Projection[R]) Latest(column ...string) *Projection[R] {
	return projectionOf[R](p.state.latest(column, true))
}

func (p *Projection[R]) Oldest(column ...string) *Projection[R] {
	return projectionOf[R](p.state.latest(column, false))
}

// GroupBy groups by columns; Having filters the groups.
func (p *Projection[R]) GroupBy(columns ...string) *Projection[R] {
	return projectionOf[R](p.state.groupBy(columns))
}

func (p *Projection[R]) Having(predicates ...Predicate) *Projection[R] {
	return projectionOf[R](p.state.havingAlso(predicates))
}

// Limit and Offset window the rows read.
func (p *Projection[R]) Limit(limit int) *Projection[R] {
	return projectionOf[R](p.state.withLimit(limit))
}

func (p *Projection[R]) Offset(offset int) *Projection[R] {
	return projectionOf[R](p.state.withOffset(offset))
}

// ForUpdate and ForShare lock the rows read until the transaction ends, as
// Query's do.
func (p *Projection[R]) ForUpdate() *Projection[R] {
	return projectionOf[R](p.state.withLock(LockForUpdate, nil))
}

func (p *Projection[R]) ForShare() *Projection[R] {
	return projectionOf[R](p.state.withLock(LockForShare, nil))
}

// All reads every row.
func (p *Projection[R]) All(ctx context.Context) ([]R, error) { return rowsOf[R](ctx, &p.state) }

// First reads the first row, or returns ErrNotFound.
func (p *Projection[R]) First(ctx context.Context) (*R, error) {
	first, err := p.state.first(ctx)
	return firstOf[R](ctx, first, err)
}

// Paginate reads one page of rows with the total count. Pages are 1-based.
func (p *Projection[R]) Paginate(ctx context.Context, page, perPage int) (*Page[R], error) {
	return pageOf[R](ctx, &p.state, page, perPage)
}

// Count reports how many rows the projection reads, and Exists whether it
// reads any.
func (p *Projection[R]) Count(ctx context.Context) (int64, error) { return p.state.count(ctx) }

func (p *Projection[R]) Exists(ctx context.Context) (bool, error) { return p.state.exists(ctx) }

// SQL renders the SELECT statement and its arguments, as Query's SQL does.
func (p *Projection[R]) SQL() (string, []any) { return p.state.sql() }
