package orm

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"
)

// Inserted is the value a row being upserted proposed for column, for an
// UpsertBatch or UpsertExpr assignment: EXCLUDED.column on PostgreSQL and
// SQLite, the row alias's column on MySQL — whose VALUES(column) is
// deprecated from 8.0.20 — and VALUES(column) on MariaDB, which has no row
// alias.
//
//	q.UpsertBatch(ctx, rows, []string{"day", "page"}, map[string]orm.SQLExpr{
//	    "views": orm.Inserted("views"),
//	})
func Inserted(column string) SQLExpr {
	if err := CheckIdentifier(column); err != nil {
		return SQLExpr{err: err}
	}
	return SQLExpr{inserted: column}
}

// insertedReferrer is implemented by a dialect that names the proposed row
// in a conflict update other than as EXCLUDED.
type insertedReferrer interface{ insertedRef(column string) string }

// rowAlias is the name MySQL's INSERT … VALUES … AS gives the proposed row.
const rowAlias = "orm_new"

func (d mysqlDialect) insertedRef(column string) string {
	return d.Quote(rowAlias) + "." + d.Quote(column)
}

func (d mariadbDialect) insertedRef(column string) string {
	return "VALUES(" + d.Quote(column) + ")"
}

func insertedRef(dialect Dialect, column string) string {
	if marks, ok := dialect.(questionMarks); ok {
		dialect = marks.Dialect
	}
	if referrer, ok := dialect.(insertedReferrer); ok {
		return referrer.insertedRef(column)
	}
	return "EXCLUDED." + dialect.Quote(column)
}

// UpsertBatch inserts every entity in one statement, and for a row whose
// conflict columns match a stored one sets the assigned columns instead.
// Assign orm.Inserted("col") to take the proposed row's value, or any
// orm.Expr; with no assignments a conflicting row is left alone.
//
// PostgreSQL refuses one statement that touches a row twice, so entities
// with the same conflict values are collapsed first, the last one winning —
// the result every database would otherwise reach by applying them in turn.
// Hooks and timestamps run as for CreateBatch; generated keys are not
// written back, since a row may have been updated rather than inserted.
func (q *Query[T]) UpsertBatch(ctx context.Context, entities []*T, conflict []string, assignments map[string]SQLExpr) (sql.Result, error) {
	if len(entities) == 0 {
		return nil, nil
	}
	if len(conflict) == 0 {
		return nil, errors.New("orm: UpsertBatch needs at least one conflict column")
	}
	unique, err := lastPerConflict(entities, conflict)
	if err != nil {
		return nil, err
	}
	query, args, next, err := q.prepareBatch(ctx, unique)
	if err != nil {
		return nil, err
	}
	clause, clauseArgs, err := q.batchConflictClause(conflict, assignments, &next)
	if err != nil {
		return nil, err
	}
	result, err := q.executor.ExecContext(ctx, query+clause, append(args, clauseArgs...)...)
	if err != nil {
		return nil, q.dialect.ClassifyError(err)
	}
	for _, entity := range unique {
		if err := runAfterCreate(ctx, entity); err != nil {
			return nil, err
		}
		q.observe(ctx, ChangeCreate, entity)
	}
	return result, nil
}

func (q *Query[T]) batchConflictClause(conflict []string, assignments map[string]SQLExpr, next *int) (string, []any, error) {
	for _, column := range conflict {
		if err := CheckIdentifier(column); err != nil {
			return "", nil, err
		}
	}
	columns := make([]string, 0, len(assignments))
	for column := range assignments {
		if err := CheckIdentifier(column); err != nil {
			return "", nil, err
		}
		columns = append(columns, column)
	}
	sort.Strings(columns)

	if len(columns) == 0 {
		clause, err := q.dialect.UpsertClause(conflict, nil)
		return " " + clause, nil, err
	}
	var args []any
	sets := make([]string, len(columns))
	for i, column := range columns {
		value := assignments[column]
		if err := value.failure(); err != nil {
			return "", nil, err
		}
		sets[i] = q.dialect.Quote(column) + " = " + q.qualifyStored(value.render(q.dialect, next, false))
		args = append(args, value.Args...)
	}
	if mysqlFamily(q.dialect) {
		alias := ""
		if _, mariadb := q.dialect.(mariadbDialect); !mariadb {
			alias = " AS " + q.dialect.Quote(rowAlias)
		}
		return alias + " ON DUPLICATE KEY UPDATE " + strings.Join(sets, ", "), args, nil
	}
	quoted := make([]string, len(conflict))
	for i, column := range conflict {
		quoted[i] = q.dialect.Quote(column)
	}
	return " ON CONFLICT (" + strings.Join(quoted, ", ") + ") DO UPDATE SET " + strings.Join(sets, ", "), args, nil
}

// lastPerConflict keeps one entity per set of conflict values, the last,
// in the position of the first.
func lastPerConflict[T any](entities []*T, conflict []string) ([]*T, error) {
	info, err := modelInfoFor(reflect.TypeFor[T]())
	if err != nil {
		return nil, err
	}
	fields := make([]FieldInfo, len(conflict))
	for i, column := range conflict {
		field, ok := info.ByColumn[column]
		if !ok {
			return nil, fmt.Errorf("orm: %s has no column %q to detect a conflict on", info.Type, column)
		}
		fields[i] = field
	}
	position := make(map[string]int, len(entities))
	unique := make([]*T, 0, len(entities))
	for _, entity := range entities {
		if entity == nil {
			return nil, fmt.Errorf("orm: cannot insert a nil %s", info.Type)
		}
		value := reflect.ValueOf(entity).Elem()
		key := make([]string, len(fields))
		for i, field := range fields {
			fieldValue, err := fieldByIndex(value, field.Index)
			if err != nil {
				return nil, err
			}
			key[i] = fmt.Sprintf("%#v", fieldValue.Interface())
		}
		joined := strings.Join(key, "\x00")
		if at, seen := position[joined]; seen {
			unique[at] = entity
			continue
		}
		position[joined] = len(unique)
		unique = append(unique, entity)
	}
	return unique, nil
}
