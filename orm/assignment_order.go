package orm

import (
	"fmt"
	"sort"
	"strings"
)

// Which value an UPDATE's expression reads when it names a column the same
// statement assigns.
//
// The SQL standard, PostgreSQL and SQLite evaluate every assignment against
// the row as it was: SET a = a + 1, b = a reads the old a in both. MySQL and
// MariaDB assign left to right, so b reads the a just written. UpdateAll
// writes its columns in a fixed order, and so the same call changed rows
// differently on MySQL than everywhere else.
//
// orderAssignments gives MySQL the standard reading: an assignment that reads
// another column is written before that column is, so it still sees the old
// value. Two assignments that each read the other — a swap — have no such
// order on MySQL and are refused, rather than run with a result that differs
// by database.

// orderAssignments returns columns in the order to write them for dialect:
// sorted on every database, and on MySQL and MariaDB with each assignment
// that reads another assigned column ahead of it.
func orderAssignments(dialect Dialect, table string, values map[string]any) ([]string, error) {
	columns := make([]string, 0, len(values))
	for column := range values {
		columns = append(columns, column)
	}
	sort.Strings(columns)
	if !mysqlFamily(dialect) || len(columns) < 2 {
		return columns, nil
	}

	// reads[c] are the other assigned columns c's value reads: c must be
	// written before each of them.
	assigned := make(map[string]string, len(columns))
	for _, column := range columns {
		assigned[columnName(column)] = column
	}
	reads := make(map[string][]string, len(columns))
	waiting := make(map[string]int, len(columns)) // how many readers must precede a column
	for _, column := range columns {
		expression, ok := values[column].(SQLExpr)
		if !ok {
			continue
		}
		for name := range columnsReadBy(expressionText(expression), table) {
			if read, ok := assigned[name]; ok && read != column {
				reads[column] = append(reads[column], read)
				waiting[read]++
			}
		}
	}

	ordered := make([]string, 0, len(columns))
	ready := make([]string, 0, len(columns))
	for _, column := range columns {
		if waiting[column] == 0 {
			ready = append(ready, column)
		}
	}
	for len(ready) > 0 {
		column := ready[0]
		ready = ready[1:]
		ordered = append(ordered, column)
		for _, read := range reads[column] {
			waiting[read]--
			if waiting[read] == 0 {
				ready = insertSorted(ready, read)
			}
		}
	}
	if len(ordered) < len(columns) {
		var cycle []string
		for _, column := range columns {
			if waiting[column] > 0 {
				cycle = append(cycle, column)
			}
		}
		return nil, fmt.Errorf("orm: %s assign each other's columns (%s) in one UPDATE, and MySQL assigns left to right, "+
			"so one would read the other's new value where PostgreSQL and SQLite read the old; "+
			"split it into two statements, or go through a column that is not assigned",
			strings.Join(cycle, " and "), strings.Join(cycle, ", "))
	}
	return ordered, nil
}

func insertSorted(list []string, value string) []string {
	at := sort.SearchStrings(list, value)
	list = append(list, "")
	copy(list[at+1:], list[at:])
	list[at] = value
	return list
}

// columnName is the column an UpdateAll key names, without its table, in
// lower case: MySQL's column names are not case-sensitive.
func columnName(key string) string {
	if dot := strings.LastIndexByte(key, '.'); dot >= 0 {
		key = key[dot+1:]
	}
	return strings.ToLower(key)
}

// expressionText is the SQL an expression contributes, its subquery's
// included.
func expressionText(expression SQLExpr) string {
	if expression.sub != nil {
		return expression.sub.sql
	}
	return expression.SQL
}

// columnsReadBy are the column names sql mentions, lower-cased: each
// identifier outside a string literal that is not a function's name, and is
// unqualified or qualified by table. It reads names, not meaning, so a
// keyword spelled like an assigned column counts as a read; that only
// changes the order the assignments are written in, which is safe, unless it
// makes a cycle, which is refused with an error that says so.
func columnsReadBy(sql, table string) map[string]bool {
	read := map[string]bool{}
	table = strings.ToLower(table)
	var qualifier string
	for i := 0; i < len(sql); {
		c := sql[i]
		switch {
		case c == '\'':
			// A string literal, with '' as an escaped quote.
			i++
			for i < len(sql) {
				if sql[i] == '\'' {
					if i+1 < len(sql) && sql[i+1] == '\'' {
						i += 2
						continue
					}
					break
				}
				i++
			}
			i++
			qualifier = ""
		case c == '`' || c == '"' || isIdentifierStart(c):
			var name string
			if c == '`' || c == '"' {
				end := strings.IndexByte(sql[i+1:], c)
				if end < 0 {
					return read
				}
				name = sql[i+1 : i+1+end]
				i += end + 2
			} else {
				start := i
				for i < len(sql) && isIdentifierPart(sql[i]) {
					i++
				}
				name = sql[start:i]
			}
			name = strings.ToLower(name)
			rest := strings.TrimLeft(sql[i:], " \t\r\n")
			switch {
			case strings.HasPrefix(rest, "."):
				qualifier = name
				i += len(sql[i:]) - len(rest) + 1
				continue
			case strings.HasPrefix(rest, "(") && c != '`' && c != '"':
				// A function's name.
			case qualifier == "" || qualifier == table:
				read[name] = true
			}
			qualifier = ""
		default:
			i++
			qualifier = ""
		}
	}
	return read
}

func isIdentifierStart(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func isIdentifierPart(c byte) bool {
	return isIdentifierStart(c) || (c >= '0' && c <= '9') || c == '$'
}
