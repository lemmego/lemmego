package sqlbind

import "strings"

type mark uint8

const (
	markEnd      mark = iota
	markParam         // ?
	markDoubled       // ??, a literal ?
	markNumbered      // $1 on PostgreSQL; ?1 or $1 on SQLite
)

// special marks, per flavor, the bytes that may begin something the scan
// must look at; every other byte is skipped by one table lookup.
var special = func() (table [3][256]bool) {
	for flavor := range table {
		for _, c := range "?'\"-/" {
			table[flavor][c] = true
		}
	}
	table[SQLite]['`'] = true
	table[SQLite]['['] = true
	table[SQLite]['$'] = true
	table[MySQL]['`'] = true
	table[MySQL]['#'] = true
	table[Postgres]['$'] = true
	table[Postgres]['E'] = true
	table[Postgres]['e'] = true
	return table
}()

// scanner walks SQL text and stops at each placeholder outside quotes and
// comments.
type scanner struct {
	flavor Flavor
	text   string
	i      int
}

// next returns the next mark and the text it spans, or markEnd.
func (s *scanner) next() (mark, int, int) {
	text, table := s.text, &special[s.flavor]
	for s.i < len(text) {
		i := s.i
		for i < len(text) && !table[text[i]] {
			i++
		}
		if i == len(text) {
			break
		}
		s.i = i
		c := text[i]
		switch c {
		case '?':
			if i+1 < len(text) {
				if text[i+1] == '?' {
					s.i = i + 2
					return markDoubled, i, i + 2
				}
				if s.flavor == SQLite && isDigit(text[i+1]) {
					s.i = digitsEnd(text, i+1)
					return markNumbered, i, s.i
				}
			}
			s.i = i + 1
			return markParam, i, i + 1
		case '\'':
			s.i = quotedEnd(text, i, '\'', s.flavor == MySQL)
		case '"':
			s.i = quotedEnd(text, i, '"', s.flavor == MySQL)
		case '`':
			s.i = quotedEnd(text, i, '`', false)
		case '[':
			if end := strings.IndexByte(text[i+1:], ']'); end >= 0 {
				s.i = i + 1 + end + 1
			} else {
				s.i = len(text)
			}
		case '#':
			s.i = lineEnd(text, i)
		case '-':
			if i+1 < len(text) && text[i+1] == '-' &&
				(s.flavor != MySQL || i+2 == len(text) || text[i+2] <= ' ') {
				s.i = lineEnd(text, i)
			} else {
				s.i = i + 1
			}
		case '/':
			if i+1 >= len(text) || text[i+1] != '*' {
				s.i = i + 1
				break
			}
			if s.flavor == MySQL && (strings.HasPrefix(text[i+2:], "!") || strings.HasPrefix(text[i+2:], "M!")) {
				// An executable comment is SQL to MySQL and MariaDB.
				s.i = i + 2
				break
			}
			s.i = blockEnd(text, i, s.flavor == Postgres)
		case '$':
			if i > 0 && isIdentByte(text[i-1]) {
				// Part of a name: PostgreSQL allows $ after the first
				// character.
				s.i = i + 1
				break
			}
			if i+1 < len(text) && isDigit(text[i+1]) {
				s.i = digitsEnd(text, i+1)
				return markNumbered, i, s.i
			}
			if s.flavor == Postgres {
				s.i = dollarEnd(text, i)
			} else {
				s.i = i + 1
			}
		case 'E', 'e':
			// E'…' is PostgreSQL's escape string, where a backslash escapes.
			if i+1 < len(text) && text[i+1] == '\'' && (i == 0 || !isIdentByte(text[i-1])) {
				s.i = quotedEnd(text, i+1, '\'', true)
			} else {
				s.i = i + 1
			}
		default:
			s.i = i + 1
		}
	}
	return markEnd, len(text), len(text)
}

// quotedEnd is the index after the literal or quoted name opening at i. Its
// quote is doubled inside it, or, where backslash is set, may be escaped by
// a backslash. An unterminated one runs to the end.
func quotedEnd(text string, i int, quote byte, backslash bool) int {
	for j := i + 1; j < len(text); j++ {
		switch text[j] {
		case '\\':
			if backslash {
				j++
			}
		case quote:
			if j+1 < len(text) && text[j+1] == quote {
				j++
				continue
			}
			return j + 1
		}
	}
	return len(text)
}

// lineEnd is the index after the comment running from i to the end of its
// line.
func lineEnd(text string, i int) int {
	if end := strings.IndexByte(text[i:], '\n'); end >= 0 {
		return i + end + 1
	}
	return len(text)
}

// blockEnd is the index after the /* */ comment opening at i; PostgreSQL's
// nest.
func blockEnd(text string, i int, nested bool) int {
	depth := 1
	for j := i + 2; j+1 < len(text); j++ {
		switch {
		case text[j] == '*' && text[j+1] == '/':
			depth--
			j++
			if depth == 0 || !nested {
				return j + 1
			}
		case nested && text[j] == '/' && text[j+1] == '*':
			depth++
			j++
		}
	}
	return len(text)
}

// dollarEnd is the index after the dollar-quoted string opening at i —
// $$…$$ or $tag$…$tag$ — or i+1 when the $ opens none.
func dollarEnd(text string, i int) int {
	j := i + 1
	if j < len(text) && text[j] != '$' {
		if !isTagStart(text[j]) {
			return i + 1
		}
		for j < len(text) && isTagByte(text[j]) {
			j++
		}
	}
	if j >= len(text) || text[j] != '$' {
		return i + 1
	}
	tag := text[i : j+1]
	if end := strings.Index(text[j+1:], tag); end >= 0 {
		return j + 1 + end + len(tag)
	}
	return len(text)
}

func digitsEnd(text string, i int) int {
	for i < len(text) && isDigit(text[i]) {
		i++
	}
	return i
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

func isTagStart(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c >= 0x80
}

func isTagByte(c byte) bool { return isTagStart(c) || isDigit(c) }

// isIdentByte reports a byte that continues a name.
func isIdentByte(c byte) bool { return isTagByte(c) || c == '$' }
