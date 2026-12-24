package orm

import (
	"reflect"
	"strings"
)

// An upsert's conflict update has two rows in scope: the stored one, named
// by the table, and the proposed one — EXCLUDED on PostgreSQL, MySQL's row
// alias. A bare column in an assignment's expression or the update's WHERE
// therefore names both, and PostgreSQL ("column reference is ambiguous")
// and MySQL beside its row alias (error 1052) refuse it, where SQLite reads
// it as the stored row's. The ORM gives it SQLite's reading everywhere by
// naming the table: consecutive_failures + 1 is written
// "integration_health"."consecutive_failures" + 1. orm.Inserted, EXCLUDED.x
// and anything else already qualified is left as it is.

// qualifyStored rewrites sql, an expression in q's conflict update, so each
// bare reference to one of T's columns names the stored row. Only on
// PostgreSQL and MySQL: SQLite and libSQL read a bare column as the stored
// row's already, and MariaDB has no row alias to collide with, but naming
// the table there is harmless, so it shares MySQL's path.
func (q *Query[T]) qualifyStored(sql string) string {
	kind := upsertQuoting(q.dialect)
	if kind == quotingNone || q.table == "" || sql == "" {
		return sql
	}
	info, err := modelInfoFor(reflect.TypeFor[T]())
	if err != nil {
		return sql
	}
	columns := make(map[string]string, len(info.Fields))
	for _, field := range info.Fields {
		columns[strings.ToLower(field.Column)] = field.Column
	}
	return qualifyColumns(sql, kind, q.dialect.Quote(q.table), func(name string, quoted bool) (string, bool) {
		column, ok := columns[strings.ToLower(name)]
		if !ok || (quoted && column != name) {
			return "", false
		}
		return q.dialect.Quote(column), true
	})
}

type identifierQuoting int

const (
	quotingNone     identifierQuoting = iota
	quotingDouble                     // PostgreSQL: "ident", 'string', $1, $tag$…$tag$
	quotingBacktick                   // MySQL and MariaDB: `ident`, 'string' and "string" with backslash escapes
)

func upsertQuoting(dialect Dialect) identifierQuoting {
	if marks, ok := dialect.(questionMarks); ok {
		dialect = marks.Dialect
	}
	switch dialect.(type) {
	case postgresDialect:
		return quotingDouble
	}
	if mysqlFamily(dialect) {
		return quotingBacktick
	}
	return quotingNone
}

type sqlTokenKind int

const (
	tokenSpace sqlTokenKind = iota
	tokenString
	tokenNumber
	tokenWord
	tokenQuoted
	tokenParam
	tokenPunct
	// tokenVerbatim is a parenthesised SELECT or WITH: a subquery, whose
	// bare names resolve in its own scope first and are not the stored
	// row's to claim.
	tokenVerbatim
)

type sqlToken struct {
	kind sqlTokenKind
	text string
}

// reservedWords are never a column reference written bare, whatever the
// model calls its columns: a column with one of these names has to be
// quoted to be read at all.
var reservedWords = map[string]bool{
	"all": true, "and": true, "any": true, "array": true, "as": true, "between": true,
	"both": true, "by": true, "case": true, "cast": true, "collate": true,
	"current_date": true, "current_time": true, "current_timestamp": true,
	"current_user": true, "default": true, "distinct": true, "div": true, "else": true,
	"end": true, "escape": true, "except": true, "exists": true, "false": true,
	"for": true, "from": true, "group": true, "having": true, "ilike": true, "in": true,
	"intersect": true, "interval": true, "is": true, "leading": true, "like": true,
	"limit": true, "localtime": true, "localtimestamp": true, "mod": true, "not": true,
	"null": true, "offset": true, "on": true, "or": true, "order": true, "regexp": true,
	"rlike": true, "select": true, "session_user": true, "similar": true, "some": true,
	"then": true, "to": true, "trailing": true, "true": true, "union": true,
	"unknown": true, "user": true, "using": true, "when": true, "where": true,
	"with": true, "xor": true,
}

// operandFollows are the words after which an operand — a column — can
// come. After any other word, a literal, a parameter, a closing parenthesis
// or a quoted name, a word is not a column: it is a type (x AS date,
// x::double precision), a field (INTERVAL n DAY, AT TIME ZONE) or not SQL.
var operandFollows = map[string]bool{
	"all": true, "and": true, "any": true, "between": true, "by": true, "case": true,
	"distinct": true, "div": true, "else": true, "escape": true, "exists": true,
	"from": true, "ilike": true, "in": true, "interval": true, "is": true, "like": true,
	"mod": true, "not": true, "on": true, "or": true, "regexp": true, "rlike": true,
	"select": true, "similar": true, "some": true, "then": true, "to": true,
	"when": true, "where": true, "xor": true, "zone": true,
}

// qualifyColumns prefixes table to each bare or quoted name in sql that
// resolve accepts and that reads as a column reference: not next to a dot,
// not a function's name, not inside a subquery or a literal, and in a place
// an operand can stand. resolve returns the quoted column to write.
func qualifyColumns(sql string, kind identifierQuoting, table string, resolve func(name string, quoted bool) (string, bool)) string {
	tokens := tokenizeSQL(sql, kind)
	significant := func(from, step int) int {
		for i := from; i >= 0 && i < len(tokens); i += step {
			if tokens[i].kind != tokenSpace {
				return i
			}
		}
		return -1
	}
	isPunct := func(i int, text string) bool {
		return i >= 0 && tokens[i].kind == tokenPunct && tokens[i].text == text
	}
	isWord := func(i int, words ...string) bool {
		if i < 0 || tokens[i].kind != tokenWord {
			return false
		}
		for _, word := range words {
			if strings.EqualFold(tokens[i].text, word) {
				return true
			}
		}
		return false
	}

	var out strings.Builder
	out.Grow(len(sql) + 32)
	for i, token := range tokens {
		if token.kind != tokenWord && token.kind != tokenQuoted {
			out.WriteString(token.text)
			continue
		}
		name, quoted := token.text, token.kind == tokenQuoted
		if quoted {
			name = unquoteIdentifier(token.text)
		} else if reservedWords[strings.ToLower(name)] {
			out.WriteString(token.text)
			continue
		}
		previous, next := significant(i-1, -1), significant(i+1, 1)
		column, ok := resolve(name, quoted)
		switch {
		case !ok,
			isPunct(previous, "."), isPunct(next, "."), isPunct(previous, "::"),
			!quoted && isPunct(next, "("),
			// EXTRACT(day FROM …) names a field; VALUES(col) is MySQL's
			// proposed row.
			isPunct(previous, "(") && isWord(significant(previous-1, -1), "extract", "values"),
			afterOperand(tokens, previous):
			out.WriteString(token.text)
		default:
			out.WriteString(table + "." + column)
		}
	}
	return out.String()
}

// afterOperand reports whether the token at i ends an operand, so a word
// after it cannot start one.
func afterOperand(tokens []sqlToken, i int) bool {
	if i < 0 {
		return false
	}
	switch tokens[i].kind {
	case tokenString, tokenNumber, tokenParam, tokenQuoted, tokenVerbatim:
		return true
	case tokenWord:
		return !operandFollows[strings.ToLower(tokens[i].text)]
	case tokenPunct:
		return tokens[i].text == ")" || tokens[i].text == "]"
	}
	return false
}

func unquoteIdentifier(text string) string {
	if len(text) < 2 {
		return text
	}
	quote := text[:1]
	return strings.ReplaceAll(text[1:len(text)-1], quote+quote, quote)
}

func tokenizeSQL(sql string, kind identifierQuoting) []sqlToken {
	var tokens []sqlToken
	for i := 0; i < len(sql); {
		token, end := nextSQLToken(sql, i, kind)
		tokens = append(tokens, token)
		i = end
	}
	return tokens
}

// nextSQLToken reads the token starting at i and returns it with the index
// after it. Comments are whitespace here.
func nextSQLToken(sql string, i int, kind identifierQuoting) (sqlToken, int) {
	c := sql[i]
	switch {
	case c == ' ' || c == '\t' || c == '\n' || c == '\r':
		j := i + 1
		for j < len(sql) && (sql[j] == ' ' || sql[j] == '\t' || sql[j] == '\n' || sql[j] == '\r') {
			j++
		}
		return sqlToken{tokenSpace, sql[i:j]}, j
	case strings.HasPrefix(sql[i:], "--"):
		j := strings.IndexByte(sql[i:], '\n')
		if j < 0 {
			return sqlToken{tokenSpace, sql[i:]}, len(sql)
		}
		return sqlToken{tokenSpace, sql[i : i+j+1]}, i + j + 1
	case strings.HasPrefix(sql[i:], "/*"):
		j := strings.Index(sql[i+2:], "*/")
		if j < 0 {
			return sqlToken{tokenSpace, sql[i:]}, len(sql)
		}
		return sqlToken{tokenSpace, sql[i : i+2+j+2]}, i + 2 + j + 2
	case c == '\'':
		end := quotedEnd(sql, i, '\'', kind == quotingBacktick)
		return sqlToken{tokenString, sql[i:end]}, end
	case c == '"':
		if kind == quotingBacktick {
			end := quotedEnd(sql, i, '"', true)
			return sqlToken{tokenString, sql[i:end]}, end
		}
		end := quotedEnd(sql, i, '"', false)
		return sqlToken{tokenQuoted, sql[i:end]}, end
	case c == '`' && kind == quotingBacktick:
		end := quotedEnd(sql, i, '`', false)
		return sqlToken{tokenQuoted, sql[i:end]}, end
	case c == '?':
		return sqlToken{tokenParam, "?"}, i + 1
	case c == '$' && kind == quotingDouble:
		j := i + 1
		for j < len(sql) && sql[j] >= '0' && sql[j] <= '9' {
			j++
		}
		if j > i+1 {
			return sqlToken{tokenParam, sql[i:j]}, j
		}
		for j < len(sql) && isIdentifierByte(sql[j]) {
			j++
		}
		if j < len(sql) && sql[j] == '$' {
			tag := sql[i : j+1]
			if k := strings.Index(sql[j+1:], tag); k >= 0 {
				end := j + 1 + k + len(tag)
				return sqlToken{tokenString, sql[i:end]}, end
			}
			return sqlToken{tokenString, sql[i:]}, len(sql)
		}
		return sqlToken{tokenPunct, "$"}, i + 1
	case c >= '0' && c <= '9':
		j := i + 1
		for j < len(sql) && (isIdentifierByte(sql[j]) || sql[j] == '.') {
			j++
		}
		return sqlToken{tokenNumber, sql[i:j]}, j
	case isIdentifierByte(c):
		j := i + 1
		for j < len(sql) && (isIdentifierByte(sql[j]) || sql[j] == '$') {
			j++
		}
		if kind == quotingDouble && j == i+1 && (c == 'E' || c == 'e') && j < len(sql) && sql[j] == '\'' {
			end := quotedEnd(sql, j, '\'', true)
			return sqlToken{tokenString, sql[i:end]}, end
		}
		return sqlToken{tokenWord, sql[i:j]}, j
	case c == ':' && strings.HasPrefix(sql[i:], "::"):
		return sqlToken{tokenPunct, "::"}, i + 2
	case c == '(':
		if subqueryAhead(sql, i+1, kind) {
			// A nested subquery comes back as one verbatim token, so only
			// the other parentheses are counted.
			depth := 1
			for j := i + 1; j < len(sql); {
				token, end := nextSQLToken(sql, j, kind)
				if token.kind == tokenPunct && token.text == "(" {
					depth++
				}
				if token.kind == tokenPunct && token.text == ")" {
					depth--
				}
				j = end
				if depth == 0 {
					return sqlToken{tokenVerbatim, sql[i:end]}, end
				}
			}
			return sqlToken{tokenVerbatim, sql[i:]}, len(sql)
		}
	}
	return sqlToken{tokenPunct, sql[i : i+1]}, i + 1
}

// subqueryAhead reports whether the parenthesis before i opens a SELECT or
// a WITH.
func subqueryAhead(sql string, i int, kind identifierQuoting) bool {
	for i < len(sql) {
		token, end := nextSQLToken(sql, i, kind)
		if token.kind == tokenSpace {
			i = end
			continue
		}
		return token.kind == tokenWord && (strings.EqualFold(token.text, "select") || strings.EqualFold(token.text, "with"))
	}
	return false
}

// quotedEnd is the index after the literal or quoted name opening at i,
// whose quote is doubled inside it — and, for a string where backslash
// escapes, also escaped by a backslash.
func quotedEnd(sql string, i int, quote byte, backslash bool) int {
	for j := i + 1; j < len(sql); j++ {
		switch {
		case backslash && sql[j] == '\\':
			j++
		case sql[j] == quote:
			if j+1 < len(sql) && sql[j+1] == quote {
				j++
				continue
			}
			return j + 1
		}
	}
	return len(sql)
}

func isIdentifierByte(c byte) bool {
	return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c >= 0x80
}
