package orm

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// InsertConflict is what InsertSelect does with a row that collides with
// one already stored. Build it with OnConflictDoNothing or OnConflictUpdate.
type InsertConflict struct {
	columns []string
	update  []string
}

// OnConflictDoNothing skips a row whose conflict columns match a stored
// one. MySQL keys the conflict off any unique index and ignores the columns
// beyond the first, which anchors its no-op assignment.
func OnConflictDoNothing(columns ...string) InsertConflict {
	return InsertConflict{columns: columns}
}

// OnConflictUpdate overwrites the named columns of the stored row with the
// selected row's values.
func OnConflictUpdate(columns []string, update ...string) InsertConflict {
	return InsertConflict{columns: columns, update: update}
}

// InsertSelect copies the rows source selects into target's table:
// INSERT INTO table (columns) SELECT … — in one statement, without reading
// the rows into Go. source must select as many values as columns names, in
// the same order. It generalises CreateIf, whose row is a set of bound values
// rather than a query.
//
//	_, err := orm.InsertSelect(ctx, tx.Model[Archive](), []string{"order_id", "total"},
//	    tx.Model[Order]().Select("id", "total").Where(orm.Lt("created_at", cutoff)),
//	    orm.OnConflictDoNothing("order_id"))
//
// Nothing per row runs in Go: no hooks, no automatic timestamps and no
// change observation. Select a timestamp as a value — SelectExpr(orm.Expr("?",
// time.Now().UTC())) — if the table needs one. Both queries must come from the
// same handle or transaction. A tenant-scoped target takes its rows from a
// source bound to the same tenant, and must name its tenant column.
func InsertSelect[T, S any](ctx context.Context, target *Query[T], columns []string, source *Query[S], conflict ...InsertConflict) (sql.Result, error) {
	return insertSelect(ctx, stateOf(target), columns, stateOf(source), conflict)
}

func insertSelect(ctx context.Context, target *queryState, columns []string, source *queryState, conflict []InsertConflict) (sql.Result, error) {
	if target != nil && source != nil {
		var err error
		if target, err = target.bind(ctx, false); err != nil {
			return nil, err
		}
		if source, err = source.bind(ctx, false); err != nil {
			return nil, err
		}
	}
	query, args, err := insertSelectSQL(target, columns, source, conflict)
	if err != nil {
		return nil, err
	}
	result, err := target.executor.ExecContext(ctx, query, args...)
	if err != nil {
		return nil, target.dialect.ClassifyError(err)
	}
	return result, nil
}

// InsertSelectSQL renders InsertSelect without running it.
func InsertSelectSQL[T, S any](target *Query[T], columns []string, source *Query[S], conflict ...InsertConflict) (string, []any, error) {
	return insertSelectSQL(stateOf(target), columns, stateOf(source), conflict)
}

func insertSelectSQL(target *queryState, columns []string, source *queryState, conflict []InsertConflict) (string, []any, error) {
	switch {
	case target == nil || source == nil:
		return "", nil, errors.New("orm: InsertSelect needs a target and a source query")
	case target.err != nil:
		return "", nil, target.err
	case target.unbound() != nil:
		return "", nil, target.unbound()
	case source.unbound() != nil:
		return "", nil, source.unbound()
	case len(columns) == 0:
		return "", nil, errors.New("orm: InsertSelect needs the columns to fill")
	case len(conflict) > 1:
		return "", nil, errors.New("orm: InsertSelect takes one conflict clause")
	case executorIdentity(target.executor) != executorIdentity(source.executor):
		return "", nil, errors.New("orm: InsertSelect's target and source must come from the same handle or transaction")
	}
	if star, ok := selectedStar(source.columns); ok {
		return "", nil, fmt.Errorf("orm: InsertSelect fills %d columns, and its source's Select(%q) selects every column of a table, however many it has; name them with Select or SelectExpr", len(columns), star)
	}
	if selected := len(source.columns) + len(source.selectExprs); selected != len(columns) {
		return "", nil, fmt.Errorf("orm: InsertSelect fills %d columns and its source selects %d; name them with Select or SelectExpr", len(columns), selected)
	}
	quoted := make([]string, len(columns))
	hasTenant := false
	for i, column := range columns {
		if err := CheckIdentifier(column); err != nil {
			return "", nil, err
		}
		quoted[i] = target.dialect.Quote(column)
		hasTenant = hasTenant || column == target.tenantColumn
	}
	if target.tenantColumn != "" {
		if !hasTenant || source.tenantColumn == "" || !sameTenant(source.tenantValue, target.tenantValue) {
			return "", nil, fmt.Errorf("%w: InsertSelect into %s must name %s and select from a query bound to the same tenant",
				ErrTenantMismatch, target.table, target.tenantColumn)
		}
	}

	_, sqliteFamily := target.dialect.(interface{ isSQLiteFamily() })
	if len(conflict) == 1 && sqliteFamily {
		// SQLite reads ON CONFLICT after a SELECT with no WHERE as part of a
		// join, so the SELECT always gets one.
		source = source.where([]Predicate{RawPredicate("1 = 1")})
	}
	next := 0
	derived := len(conflict) == 1 && mysqlFamily(target.dialect)
	var selectSQL string
	var args []any
	var err error
	if derived {
		// The SELECT may read the table it inserts into, and then every
		// column ON DUPLICATE KEY UPDATE names is ambiguous (error 1052) —
		// even qualified, since both carry the table's name. Read from a
		// derived table, the stored row's columns are the table's alone.
		//
		// A derived table's columns must have distinct names, and an
		// unnamed value is named by its text — so two Expr("?") were both
		// "?" (error 1060, duplicate column name). Each value is named after
		// the column it fills instead.
		projection, projectionArgs, perr := aliasedProjection(source, columns, &next)
		if perr != nil {
			return "", nil, perr
		}
		selectSQL, args, err = source.buildSelectAt(projection, &next)
		args = append(projectionArgs, args...)
		selectSQL = "SELECT * FROM (" + selectSQL + ") AS " + target.dialect.Quote("orm_rows")
	} else {
		selectSQL, args, err = source.buildSelectAt("", &next)
	}
	if err != nil {
		return "", nil, err
	}
	query := "INSERT INTO " + target.dialect.Quote(target.table) + " (" + strings.Join(quoted, ", ") + ") " + selectSQL
	if len(conflict) == 1 {
		clause, err := insertSelectConflict(target.dialect, target.table, conflict[0])
		if err != nil {
			return "", nil, err
		}
		query += " " + clause
	}
	return query, args, nil
}

// trailingAlias matches a value's own name at the end of its SQL — "SUM(x)
// AS total" — which aliasedProjection replaces. CAST(x AS CHAR) ends with its
// parenthesis, so it is not one.
var trailingAlias = regexp.MustCompile("(?is)\\s+AS\\s+(?:`[^`]+`|\"[^\"]+\"|[A-Za-z_][A-Za-z0-9_]*)\\s*$")

// aliasedProjection is source's select list with each value named after the
// column it fills, in the order projection writes them: Select's columns,
// then SelectExpr's expressions. A name a value already had is replaced.
func aliasedProjection(source *queryState, columns []string, next *int) (string, []any, error) {
	dialect := source.dialect
	items := make([]string, 0, len(columns))
	var args []any
	for _, column := range source.columns {
		if fields := strings.Fields(column); len(fields) == 3 && strings.EqualFold(fields[1], "AS") {
			column = fields[0]
		}
		selected, err := selectedColumn(dialect, column)
		if err != nil {
			return "", nil, err
		}
		items = append(items, selected+" AS "+dialect.Quote(columns[len(items)]))
	}
	for _, expression := range source.selectExprs {
		if err := expression.failure(dialect); err != nil {
			return "", nil, err
		}
		expression.alias = ""
		value := trailingAlias.ReplaceAllString(expression.render(dialect, next, false), "")
		items = append(items, value+" AS "+dialect.Quote(columns[len(items)]))
		args = append(args, expression.bound()...)
	}
	return strings.Join(items, ", "), args, nil
}

// insertSelectConflict is the dialect's upsert clause, except on MySQL and
// MariaDB, where the stored row's columns are named with their table, so they
// cannot be read as the derived table's.
func insertSelectConflict(dialect Dialect, table string, conflict InsertConflict) (string, error) {
	if !mysqlFamily(dialect) {
		return dialect.UpsertClause(conflict.columns, conflict.update)
	}
	qualified := func(column string) string { return dialect.Quote(table) + "." + dialect.Quote(column) }
	if len(conflict.update) == 0 {
		if len(conflict.columns) == 0 {
			return "", errors.New("orm: mysql needs a column to anchor a do-nothing upsert")
		}
		anchor := qualified(conflict.columns[0])
		return "ON DUPLICATE KEY UPDATE " + anchor + " = " + anchor, nil
	}
	assignments := make([]string, len(conflict.update))
	for i, column := range conflict.update {
		assignments[i] = qualified(column) + " = VALUES(" + dialect.Quote(column) + ")"
	}
	return "ON DUPLICATE KEY UPDATE " + strings.Join(assignments, ", "), nil
}

func (sqliteDialect) isSQLiteFamily() {}
