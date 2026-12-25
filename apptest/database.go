package apptest

import (
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"

	"lemmego.org/db"
	"lemmego.org/orm"
)

// NotNull matches a column holding any value, in a database assertion's
// conditions; nil matches a column holding NULL.
//
//	a.AssertDatabaseHas("posts", map[string]any{"published_at": apptest.NotNull})
var NotNull = notNull{}

type notNull struct{}

// AssertDatabaseHas fails the test unless table has a row whose columns hold
// every value in where — nil for NULL, NotNull for anything else:
//
//	a.AssertDatabaseHas("users", map[string]any{"email": "ada@example.com", "deleted_at": nil})
//
// It reads the application's own database — the scratch database of
// WithScratchDB and its kin — through the ORM, whichever connector the
// application uses, on its connection: it sees what requests and factories
// have committed, not what an open transaction has yet to.
func (a *App) AssertDatabaseHas(table string, where map[string]any) {
	a.t.Helper()
	if n := a.countRows("AssertDatabaseHas", table, where); n == 0 {
		a.t.Fatalf("apptest: AssertDatabaseHas: no row in %s %s%s", table, describe(where), a.peek(table, where))
	}
}

// AssertDatabaseMissing fails the test if table has a row whose columns hold
// every value in where.
func (a *App) AssertDatabaseMissing(table string, where map[string]any) {
	a.t.Helper()
	if n := a.countRows("AssertDatabaseMissing", table, where); n != 0 {
		a.t.Fatalf("apptest: AssertDatabaseMissing: %d row(s) in %s %s, want none", n, table, describe(where))
	}
}

// AssertDatabaseCount fails the test unless table has exactly want rows whose
// columns hold every value in where; a nil where counts the whole table.
func (a *App) AssertDatabaseCount(table string, want int, where map[string]any) {
	a.t.Helper()
	if n := a.countRows("AssertDatabaseCount", table, where); n != int64(want) {
		a.t.Fatalf("apptest: AssertDatabaseCount: %d row(s) in %s %s, want %d", n, table, describe(where), want)
	}
}

// AssertSoftDeleted fails the test unless table has a row matching where
// whose deleted_at is set: soft-deleted, not removed. A model whose
// soft-delete column has another name is asserted with AssertDatabaseHas and
// NotNull.
func (a *App) AssertSoftDeleted(table string, where map[string]any) {
	a.t.Helper()
	a.AssertDatabaseHas(table, withColumn(where, "deleted_at", NotNull))
}

// AssertNotSoftDeleted fails the test unless table has a row matching where
// whose deleted_at is NULL.
func (a *App) AssertNotSoftDeleted(table string, where map[string]any) {
	a.t.Helper()
	a.AssertDatabaseHas(table, withColumn(where, "deleted_at", nil))
}

func withColumn(where map[string]any, column string, value any) map[string]any {
	out := make(map[string]any, len(where)+1)
	for k, v := range where {
		out[k] = v
	}
	out[column] = value
	return out
}

// countRows counts table's rows matching where, failing the test when the
// query cannot run.
func (a *App) countRows(assertion, table string, where map[string]any) int64 {
	a.t.Helper()
	query := orm.Model[struct{}]().Table(table)
	for _, column := range sortedColumns(where) {
		switch value := where[column]; value.(type) {
		case nil:
			query = query.Where(orm.IsNull(column))
		case notNull:
			query = query.Where(orm.IsNotNull(column))
		default:
			query = query.Where(orm.Eq(column, value))
		}
	}
	n, err := query.Count(a.Ctx())
	if errors.Is(err, orm.ErrNoConnection) {
		// The App's context carries no ORM connection: the application's
		// connector is GORM's or Bun's. Count on the same pool instead.
		n, err = query.Count(orm.WithConnection(a.Ctx(), a.poolDB(assertion)))
	}
	if err != nil {
		a.t.Fatalf("apptest: %s(%q): %v", assertion, table, err)
	}
	return n
}

// poolDB is an ORM handle over the application's own pool, opened once, for
// an application whose contexts carry no ORM connection.
func (a *App) poolDB(assertion string) *orm.DB {
	a.t.Helper()
	if a.assertDB == nil {
		conn, ok := db.Resolve(a.engine)
		if !ok {
			a.t.Fatalf("apptest: %s needs a database, and the application registered no db.Connection", assertion)
		}
		a.assertDB = orm.Open(conn.SQLDB(), ormDialect(conn.Dialect()))
	}
	return a.assertDB
}

func ormDialect(d db.Dialect) orm.Dialect {
	switch d {
	case db.Postgres:
		return orm.Postgres()
	case db.MySQL:
		return orm.MySQL()
	}
	return orm.SQLite()
}

func sortedColumns(where map[string]any) []string {
	columns := make([]string, 0, len(where))
	for column := range where {
		columns = append(columns, column)
	}
	sort.Strings(columns)
	return columns
}

// describe renders conditions for a failure message, in column order.
func describe(where map[string]any) string {
	if len(where) == 0 {
		return "(any row)"
	}
	parts := make([]string, 0, len(where))
	for _, column := range sortedColumns(where) {
		switch value := where[column]; value.(type) {
		case nil:
			parts = append(parts, column+" IS NULL")
		case notNull:
			parts = append(parts, column+" IS NOT NULL")
		default:
			parts = append(parts, fmt.Sprintf("%s = %#v", column, value))
		}
	}
	return "where " + strings.Join(parts, " and ")
}

// peek shows what the table does hold in the asserted columns — up to five
// rows — so a failure says how close the data came.
func (a *App) peek(table string, where map[string]any) string {
	conn, ok := db.Resolve(a.engine)
	if !ok || len(where) == 0 {
		return ""
	}
	quote := func(identifier string) string {
		if conn.Dialect() == db.MySQL {
			return "`" + strings.ReplaceAll(identifier, "`", "``") + "`"
		}
		return `"` + strings.ReplaceAll(identifier, `"`, `""`) + `"`
	}
	columns := sortedColumns(where)
	quoted := make([]string, len(columns))
	for i, column := range columns {
		quoted[i] = quote(column)
	}
	rows, err := conn.SQLDB().QueryContext(a.Ctx(), "SELECT "+strings.Join(quoted, ", ")+" FROM "+quote(table)+" LIMIT 5")
	if err != nil {
		return ""
	}
	defer rows.Close()
	var lines []string
	for rows.Next() {
		values := make([]any, len(columns))
		pointers := make([]any, len(columns))
		for i := range values {
			pointers[i] = &values[i]
		}
		if rows.Scan(pointers...) != nil {
			return ""
		}
		cells := make([]string, len(columns))
		for i, column := range columns {
			cells[i] = column + "=" + cell(values[i])
		}
		lines = append(lines, "  "+strings.Join(cells, " "))
	}
	if len(lines) == 0 {
		return "; the table is empty"
	}
	return "; the first rows it holds:\n" + strings.Join(lines, "\n")
}

func cell(v any) string {
	switch v := v.(type) {
	case nil:
		return "NULL"
	case []byte:
		return fmt.Sprintf("%q", v)
	case string:
		return fmt.Sprintf("%q", v)
	case sql.RawBytes:
		return fmt.Sprintf("%q", []byte(v))
	}
	return fmt.Sprint(v)
}
