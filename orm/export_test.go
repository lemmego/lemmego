package orm

import "context"

// ResolvesToForTest reports whether q, run with ctx, would run on want.
func ResolvesToForTest[T any](q *Query[T], ctx context.Context, read bool, want *DB) bool {
	bound, err := q.bind(ctx, read)
	return err == nil && bound.db == want
}
