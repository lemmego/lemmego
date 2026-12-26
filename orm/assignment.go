package orm

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"unsafe"
)

// Assignment is one column set by a typed bulk update: built by a field
// descriptor's Set or SetExpr, so the value's type is the column's and the
// column belongs to the model being updated.
//
//	db.Model[User]().Where(UserFields.LastSeen.Lt(cutoff)).
//	    UpdateSet(ctx, UserFields.Active.Set(false), UserFields.Logins.SetExpr(orm.Expr("logins + ?", 1)))
type Assignment[Model any] struct {
	column string
	value  any
}

// Set assigns value to the field's column.
func (f Field[Model, Value]) Set(value Value) Assignment[Model] {
	return Assignment[Model]{column: f.column, value: value}
}

// SetExpr assigns an expression to the field's column — orm.Expr, orm.Sub
// or orm.Inserted — for a value computed by the database.
func (f Field[Model, Value]) SetExpr(expression SQLExpr) Assignment[Model] {
	return Assignment[Model]{column: f.column, value: expression}
}

// UpdateSet is UpdateAll with typed assignments in place of a map, under the
// same rules: a predicate is required, and Limit, OrderBy and joins apply.
func (q *Query[T]) UpdateSet(ctx context.Context, assignments ...Assignment[T]) (sql.Result, error) {
	values, err := assignmentValues(untyped(assignments))
	if err != nil {
		return nil, err
	}
	return q.state.updateAll(ctx, values)
}

// UpdateSetSQL renders UpdateSet without running it.
func (q *Query[T]) UpdateSetSQL(assignments ...Assignment[T]) (string, []any, error) {
	values, err := assignmentValues(untyped(assignments))
	if err != nil {
		return "", nil, err
	}
	return q.state.updateAllSQL(values)
}

// untyped is assignments with the model they belong to forgotten. An
// Assignment's model is a type parameter its fields never use, so every
// Assignment[T] has Assignment[struct{}]'s layout, and the conversion is a
// view of the same slice: what reads the assignments is compiled once, not
// once per model.
func untyped[T any](assignments []Assignment[T]) []Assignment[struct{}] {
	return unsafe.Slice((*Assignment[struct{}])(unsafe.Pointer(unsafe.SliceData(assignments))), len(assignments))
}

func assignmentValues(assignments []Assignment[struct{}]) (map[string]any, error) {
	if len(assignments) == 0 {
		return nil, errors.New("orm: UpdateSet requires at least one assignment")
	}
	values := make(map[string]any, len(assignments))
	for _, assignment := range assignments {
		if assignment.column == "" {
			return nil, errors.New("orm: an assignment from a zero field descriptor names no column")
		}
		if _, twice := values[assignment.column]; twice {
			return nil, fmt.Errorf("orm: UpdateSet assigns %s twice", assignment.column)
		}
		values[assignment.column] = assignment.value
	}
	return values, nil
}
