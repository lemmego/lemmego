package orm

import "context"

// The methods below give the tests the state's internals on a Query, as
// embedding queryState once did. They exist in the test binary only: a
// method of Query[T] is compiled again for every model, so the package's
// own Query[T] declares none it does not export.

func (q *Query[T]) buildSelect(projection string) (string, []any, error) {
	return q.state.buildSelect(projection)
}

func (q *Query[T]) unordered() *queryState { return q.state.unordered() }

func (q *Query[T]) bind(ctx context.Context, read bool) (*queryState, error) {
	return q.state.bind(ctx, read)
}

func (q *Query[T]) bindOwned(ctx context.Context, read bool) error {
	return q.state.bindOwned(ctx, read)
}

func (q *Query[T]) reference() string { return q.state.reference() }

func (q *Query[T]) qualifyStored(sql string) string { return q.state.qualifyStored(sql) }

func (q *Query[T]) batchConflictClause(conflict []string, assignments map[string]SQLExpr, next *int) (string, []any, error) {
	return q.state.batchConflictClause(conflict, assignments, next)
}

func (p *Projection[R]) buildSelect(projection string) (string, []any, error) {
	return p.state.buildSelect(projection)
}
