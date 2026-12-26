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
//
// It is also an argument to orm.Expr, written in place of its ? rather than
// bound, so an assignment can combine the proposed value with the stored
// one, which a bare column names:
//
//	map[string]orm.SQLExpr{
//	    "last_seen": orm.Expr("GREATEST(last_seen, ?)", orm.Inserted("last_seen")),
//	    "message":   orm.Expr("COALESCE(?, message)", orm.Inserted("message")),
//	    "score":     orm.Expr("score + ? * ?", orm.Inserted("score"), weight),
//	}
//
// The other arguments are bound and numbered around it. An expression that
// reads the stored row this way makes UpsertBatch refuse a batch repeating
// a conflict key, as orm.Added does.
func Inserted(column string) SQLExpr {
	if err := CheckIdentifier(column); err != nil {
		return SQLExpr{err: err}
	}
	return SQLExpr{inserted: column}
}

// Added is the stored value of column plus the value the row being upserted
// proposed for it, for an UpsertBatch or UpsertExpr assignment — a counter
// that accumulates rather than being overwritten:
//
//	q.UpsertBatch(ctx, rows, []string{"day", "page"}, map[string]orm.SQLExpr{
//	    "hits": orm.Added("hits"),
//	})
//
// It is written "page_views"."hits" + EXCLUDED."hits" on PostgreSQL,
// `page_views`.`hits` + `orm_new`.`hits` on MySQL, `page_views`.`hits` +
// VALUES(`hits`) on MariaDB and "hits" + EXCLUDED."hits" on SQLite. A
// stored NULL stays NULL, as in SQL; give the column a default of 0.
//
// An assignment that reads the stored row cannot have two rows of one batch
// collapsed into one, so UpsertBatch refuses a batch with repeated conflict
// values when any assignment does: see ErrDuplicateConflictKeys.
func Added(column string) SQLExpr {
	expression := Inserted(column)
	if expression.err == nil {
		expression.added = true
	}
	return expression
}

// ErrDuplicateConflictKeys is UpsertBatch refusing a batch in which two
// rows share their conflict values while an assignment reads the stored row
// — orm.Added, or an expression naming one of the model's columns.
//
// PostgreSQL refuses one statement that touches a row twice, so UpsertBatch
// collapses such rows into the last one. That is the right answer when every
// assignment overwrites — orm.Inserted, a constant — because applying the
// rows in turn would leave the last one's values too. When an assignment
// reads the stored row it is not: hits + EXCLUDED.hits over two rows of 1
// and 2 must add 3, and the collapsed batch adds 2. The ORM cannot combine
// the rows itself, since it cannot know that hits sums where another column
// keeps its last value, so the batch is refused and the caller, who does
// know, combines its rows first.
var ErrDuplicateConflictKeys = errors.New("orm: UpsertBatch: two rows share their conflict values while an assignment reads the stored row")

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
// Assign orm.Inserted("col") to take the proposed row's value,
// orm.Added("col") to add it to the stored one, or any orm.Expr; with no
// assignments a conflicting row is left alone.
//
// PostgreSQL refuses one statement that touches a row twice, so entities
// with the same conflict values are collapsed first, the last one winning —
// the result every database would otherwise reach by applying them in turn.
// When an assignment reads the stored row — orm.Added, or an expression
// naming one of the model's columns — collapsing would lose all but the
// last row's contribution, so such a batch is refused instead, with
// ErrDuplicateConflictKeys: combine the rows before the upsert.
// Hooks and timestamps run as for CreateBatch; generated keys are not
// written back, since a row may have been updated rather than inserted.
func (q *Query[T]) UpsertBatch(ctx context.Context, entities []*T, conflict []string, assignments map[string]SQLExpr) (sql.Result, error) {
	return q.state.upsertBatch(ctx, entityList(reflect.ValueOf(entities)), conflict, assignments)
}

func (q *queryState) upsertBatch(ctx context.Context, entities []any, conflict []string, assignments map[string]SQLExpr) (sql.Result, error) {
	q, err := q.bind(ctx, false)
	if err != nil {
		return nil, err
	}
	assignments = bindAssignments(assignments, q.handle())
	if len(entities) == 0 {
		return nil, nil
	}
	if len(conflict) == 0 {
		return nil, errors.New("orm: UpsertBatch needs at least one conflict column")
	}
	unique, err := lastPerConflict(q.model, entities, conflict, q.readsStoredRow(assignments))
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

func (q *queryState) batchConflictClause(conflict []string, assignments map[string]SQLExpr, next *int) (string, []any, error) {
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
		if err := value.failure(q.dialect); err != nil {
			return "", nil, err
		}
		sets[i] = q.dialect.Quote(column) + " = " + q.qualifyStored(value.render(q.dialect, next, false))
		args = append(args, value.bound()...)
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

// readsStoredRow reports whether an assignment reads the conflicting row's
// stored values: orm.Added, or an expression naming one of T's columns bare
// or qualified with T's table. orm.Inserted and EXCLUDED.col name the
// proposed row, and a subquery's names its own tables.
func (q *queryState) readsStoredRow(assignments map[string]SQLExpr) bool {
	if len(assignments) == 0 {
		return false
	}
	info, err := modelInfoFor(q.model)
	if err != nil {
		return false
	}
	columns := make(map[string]bool, len(info.Fields))
	for _, field := range info.Fields {
		columns[strings.ToLower(field.Column)] = true
	}
	kind := upsertQuoting(q.dialect)
	if kind == quotingNone {
		// SQLite quotes names as PostgreSQL does.
		kind = quotingDouble
	}
	for _, value := range assignments {
		if value.addsInserted() {
			return true
		}
		if value.failure(q.dialect) != nil {
			continue
		}
		next := 0
		sql := value.render(q.dialect, &next, false)
		const marker = "\x00stored"
		qualified := qualifyColumns(sql, kind, marker, func(name string, _ bool) (string, bool) {
			return name, columns[strings.ToLower(name)]
		})
		if qualified != sql || namesTable(sql, kind, q.table) {
			return true
		}
	}
	return false
}

// namesTable reports whether sql qualifies a name with table: table.col.
func namesTable(sql string, kind identifierQuoting, table string) bool {
	if table == "" {
		return false
	}
	tokens := tokenizeSQL(sql, kind)
	for i, token := range tokens {
		name := token.text
		switch token.kind {
		case tokenQuoted:
			name = unquoteIdentifier(name)
		case tokenWord:
		default:
			continue
		}
		if strings.EqualFold(name, table) && i+1 < len(tokens) && tokens[i+1].kind == tokenPunct && tokens[i+1].text == "." {
			return true
		}
	}
	return false
}

// lastPerConflict keeps one entity per set of conflict values, the last,
// in the position of the first — or, when refuse is set because an
// assignment reads the stored row, refuses a repeated set with
// ErrDuplicateConflictKeys.
func lastPerConflict(model reflect.Type, entities []any, conflict []string, refuse bool) ([]any, error) {
	info, err := modelInfoFor(model)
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
	firstIndex := make(map[string]int, len(entities))
	unique := make([]any, 0, len(entities))
	for index, entity := range entities {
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
			if refuse {
				return nil, fmt.Errorf("%w: rows %d and %d have the same %s; combine them into one before the upsert",
					ErrDuplicateConflictKeys, firstIndex[joined], index, strings.Join(conflict, ", "))
			}
			unique[at] = entity
			continue
		}
		position[joined] = len(unique)
		firstIndex[joined] = index
		unique = append(unique, entity)
	}
	return unique, nil
}
