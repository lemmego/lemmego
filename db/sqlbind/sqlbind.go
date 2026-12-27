// Package sqlbind rewrites the ? placeholders of hand-written SQL for the
// database it will run on, so one statement serves PostgreSQL, MySQL,
// MariaDB and SQLite alike.
//
// The rules, the same for every entry point:
//
//   - A ? is a placeholder. PostgreSQL numbers its own ($1, $2, …); MySQL,
//     MariaDB and SQLite keep ?.
//   - ?? is a literal ? — PostgreSQL's jsonb operators are written ??, ??|
//     and ??&, and reach the server as ?, ?| and ?&.
//   - Nothing inside a string, a quoted identifier or a comment is touched:
//     '…' (with ” inside it), "…", `…` on MySQL and SQLite, […] on SQLite,
//     E'…' and $tag$…$tag$ on PostgreSQL, '…' and "…" with backslash escapes
//     on MySQL, -- and /* */ comments everywhere (nested on PostgreSQL), and
//     # comments on MySQL. MySQL's executable comments, /*! … */, are SQL,
//     and their ? are placeholders.
//   - A statement that numbers its own parameters — $1 on PostgreSQL, ?1 or
//     $1 on SQLite — and has no bare ? is sent as it is written, ?? apart.
//     One that mixes them with ? is refused with ErrMixedPlaceholders.
//   - The placeholders and the arguments must agree in number, or the
//     statement is refused with ErrArgumentCount before it is sent.
//   - An argument made with ListOf stands for a list: IN (?) with three
//     values is written IN (?, ?, ?), each value bound on its own. An empty
//     list is written NULL, so IN (?) matches no row; under NOT IN, where
//     NULL would match no row either, it is refused with ErrEmptyNotIn.
//   - An argument made with FragmentOf stands for SQL of its own, written
//     with ? as well: a subquery. It is written in place of its ?, its ?
//     rewritten with the statement's — PostgreSQL's numbers run on through
//     it — and its arguments bound where it stood.
//
// The scan is one pass over the text with no allocation; a statement it
// leaves as it is costs nothing more than that pass.
package sqlbind

import (
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"unsafe"
)

// Flavor is the lexical grammar of a database's SQL: which quotes, comments
// and parameter spellings the scan must recognise.
type Flavor uint8

const (
	// SQLite: '…', "…", `…` and […]; -- and /* */ comments; ?NNN and $NNN
	// number their own parameters.
	SQLite Flavor = iota
	// MySQL and MariaDB: '…' and "…" strings with backslash escapes, `…`
	// identifiers; "-- " (followed by a space or the end), # and /* */
	// comments, /*! … */ and /*M! … */ read as SQL.
	MySQL
	// PostgreSQL: '…', E'…' with backslash escapes, "…", $tag$…$tag$;
	// -- and nested /* */ comments; $NNN numbers its own parameters.
	Postgres
)

// Style is how a rewrite writes a placeholder.
type Style uint8

const (
	// Positional writes ?, and ?? as ?.
	Positional Style = iota
	// Numbered writes $1, $2, … from the counter, and ?? as ?.
	Numbered
	// Keep writes ?, and ?? as ??: for SQL that will be rewritten again as
	// part of a larger statement, such as a subquery.
	Keep
)

var (
	// ErrArgumentCount reports a statement whose placeholders and
	// arguments differ in number.
	ErrArgumentCount = errors.New("the placeholders and the arguments differ in number")
	// ErrMixedPlaceholders reports a statement that uses both ? and the
	// database's own numbered parameters ($1).
	ErrMixedPlaceholders = errors.New("the statement mixes ? with numbered parameters")
	// ErrEmptyNotIn reports an empty list under NOT IN, which would be
	// written NOT IN (NULL) and match no row at all.
	ErrEmptyNotIn = errors.New("an empty list under NOT IN would match no row")
)

// verbatim prefixes a statement that is sent exactly as written. It starts
// with a NUL byte, which no SQL text does.
const verbatim = "\x00sqlbind:verbatim\x00"

// Verbatim marks query to be sent exactly as written: no placeholder is
// rewritten, ? and ?? included, and nothing is counted.
func Verbatim(query string) string { return verbatim + query }

// CutVerbatim reports whether query was made by Verbatim, and returns the
// statement without the mark.
func CutVerbatim(query string) (string, bool) {
	if len(query) > 0 && query[0] == 0 && strings.HasPrefix(query, verbatim) {
		return query[len(verbatim):], true
	}
	return query, false
}

// List is an argument that stands for a list of values. Make one with
// ListOf.
type List struct{ values []any }

// ListOf makes the argument for an IN list: each value is bound on its own,
// and the ? it stands for is written once per value.
func ListOf[T any](values []T) List {
	list := make([]any, len(values))
	for i, value := range values {
		list[i] = value
	}
	return List{values: list}
}

// Len is the number of values in the list.
func (l List) Len() int { return len(l.values) }

// Values is the list's values.
func (l List) Values() []any { return l.values }

// Fragment is an argument that stands for SQL written in place of its ?,
// with arguments of its own: a subquery rendered by a query builder, spliced
// into hand-written SQL. Make one with FragmentOf.
type Fragment struct {
	sql  string
	args []any
}

// FragmentOf makes an argument that writes sql in place of its ?. sql is
// written with ? placeholders, as the statement is, and with ?? for a
// literal ?; args are its placeholders' values, in order. The ? it fills is
// written as sql, with no parentheses added: write them in the statement,
// as IN (?), JOIN (?) x and FROM (?) t do.
func FragmentOf(sql string, args ...any) Fragment {
	return Fragment{sql: sql, args: append([]any(nil), args...)}
}

// SQL is the fragment's text, as it was made.
func (f Fragment) SQL() string { return f.sql }

// Args is the fragment's arguments.
func (f Fragment) Args() []any { return f.args }

// ErrNumberedFragment reports a Fragment that numbers its own parameters
// ($1): it is part of a statement whose numbering it cannot know.
var ErrNumberedFragment = errors.New("a fragment numbers its own parameters; write them as ?")

// fragmentsErr checks each Fragment among args as Check checks a statement.
func fragmentsErr(flavor Flavor, args []any) error {
	for _, arg := range args {
		fragment, ok := arg.(Fragment)
		if !ok {
			continue
		}
		s := scanner{flavor: flavor, text: fragment.sql}
		for {
			kind, _, _ := s.next()
			if kind == markEnd {
				break
			}
			if kind == markNumbered {
				return ErrNumberedFragment
			}
		}
		if err := Check(flavor, fragment.sql, fragment.args); err != nil {
			return fmt.Errorf("a fragment: %w", err)
		}
	}
	return nil
}

// Rebind rewrites a whole statement for flavor, numbering PostgreSQL's
// parameters from $1, and returns it with the arguments to bind — the same
// slice unless a List was expanded or a Fragment written in. A statement with nothing to rewrite is
// returned as it is, without allocating.
//
// Statements carrying a sql.NamedArg are returned untouched: their
// parameters are named, not positional.
func Rebind(flavor Flavor, query string, args []any) (string, []any, error) {
	if text, ok := CutVerbatim(query); ok {
		return text, args, nil
	}
	if len(args) == 0 && strings.IndexByte(query, '?') < 0 {
		// No ?, so nothing to number, no ?? to unescape, and no count that
		// can disagree with the arguments.
		return query, args, nil
	}
	lists, named := classify(args)
	if named {
		return query, args, nil
	}
	if lists {
		if err := fragmentsErr(flavor, args); err != nil {
			return query, args, err
		}
	}
	memo := &memos[flavor]
	if !lists {
		if entry := memo.lookup(query); entry != nil {
			if err := verdict(flavor, query, args, entry.params, entry.numbered, -1); err != nil {
				return query, args, err
			}
			return entry.out, args, nil
		}
	}
	style := Positional
	if flavor == Postgres {
		style = Numbered
	}
	next := 0
	out, bound, facts := Binder{Flavor: flavor, Style: style, Next: &next}.bind(query, args, lists)
	if err := verdict(flavor, query, args, facts.params, facts.numbered, facts.empty); err != nil {
		return query, args, err
	}
	if !lists && memo.size.Load() < memoLimit {
		memo.size.Add(1)
		entry := &memoEntry{text: query, out: out, params: facts.params, numbered: facts.numbered}
		memo.entries.Store(query, entry)
		memo.recent[recentSlot(query)].Store(entry)
	}
	return out, bound, nil
}

// memoLimit bounds each flavor's memo of rewritten statements. The texts an
// application issues are its own source, so the memo fills once; past the
// limit — SQL built with values in it — a statement is rewritten each time.
const memoLimit = 4096

// memos hold, per flavor, each statement's rewrite and what the scan found,
// keyed by its text: a statement seen before costs one map read.
var memos [3]memo

type memo struct {
	entries sync.Map // string → *memoEntry
	size    atomic.Int32
	// recent sits in front of entries, a slot per place a statement's text
	// can be stored: a statement written as a literal is the same bytes at
	// the same address on every call, so finding it costs an address, a
	// load and a comparison that stops at the address, where entries hashes
	// the whole text. A slot holds the last entry found through it and is
	// trusted only when its text is the statement's.
	recent [recentSlots]atomic.Pointer[memoEntry]
}

const recentSlots = 256

// recentSlot is the slot for query's text, from its address and length.
func recentSlot(query string) uintptr {
	at := uintptr(unsafe.Pointer(unsafe.StringData(query)))
	return (at>>3 ^ at>>11 ^ uintptr(len(query))) % recentSlots
}

// lookup is query's entry, or nil when it has not been rewritten before.
func (m *memo) lookup(query string) *memoEntry {
	slot := &m.recent[recentSlot(query)]
	if entry := slot.Load(); entry != nil && entry.text == query {
		return entry
	}
	hit, ok := m.entries.Load(query)
	if !ok {
		return nil
	}
	entry := hit.(*memoEntry)
	slot.Store(entry)
	return entry
}

type memoEntry struct {
	text     string
	out      string
	params   int
	numbered bool
}

// Binder rewrites SQL fragments that are part of a larger statement, with
// one counter numbering every parameter in it.
type Binder struct {
	Flavor Flavor
	Style  Style
	// Next is the number of the last parameter written, and advances with
	// each one. Required for Numbered.
	Next *int
	// Inline, when set, may write argument i in place of its ? instead of
	// binding it: ok reports it did, and the argument is then not bound.
	Inline func(i int) (sql string, ok bool)
}

// Bind rewrites a fragment and returns it with its arguments to bind. It
// does not check that placeholders and arguments agree — Check does — so a
// statement assembled from fragments is checked once, where it is built.
func (b Binder) Bind(sql string, args []any) (string, []any) {
	if text, ok := CutVerbatim(sql); ok {
		return text, args
	}
	lists, named := classify(args)
	if named {
		return sql, args
	}
	out, bound, _ := b.bind(sql, args, lists)
	return out, bound
}

// Check reports whether sql's placeholders and args agree in number, as
// Rebind would. It writes nothing.
func Check(flavor Flavor, sql string, args []any) error {
	if _, ok := CutVerbatim(sql); ok {
		return nil
	}
	lists, named := classify(args)
	if named {
		return nil
	}
	if lists {
		if err := fragmentsErr(flavor, args); err != nil {
			return err
		}
	}
	s := scanner{flavor: flavor, text: sql}
	params, numbered, empty := 0, false, -1
	for {
		kind, start, _ := s.next()
		if kind == markEnd {
			break
		}
		switch kind {
		case markParam:
			if params < len(args) {
				if list, ok := args[params].(List); ok && len(list.values) == 0 && empty < 0 {
					empty = start
				}
			}
			params++
		case markNumbered:
			numbered = true
		}
	}
	return verdict(flavor, sql, args, params, numbered, empty)
}

func verdict(flavor Flavor, sql string, args []any, params int, numbered bool, empty int) error {
	if numbered {
		if params > 0 {
			return fmt.Errorf("%w; write every parameter as ?", ErrMixedPlaceholders)
		}
		return nil
	}
	if params != len(args) {
		return countError(flavor, sql, params, len(args))
	}
	if empty >= 0 && underNotIn(sql[:empty]) {
		return fmt.Errorf("%w; leave the condition out when the list is empty", ErrEmptyNotIn)
	}
	return nil
}

func countError(flavor Flavor, sql string, params, args int) error {
	err := fmt.Errorf("%w: %d %s, %d %s", ErrArgumentCount,
		params, plural(params, "placeholder", "placeholders"), args, plural(args, "argument", "arguments"))
	if flavor == Postgres && params > args && strings.ContainsRune(sql, '?') {
		// The likeliest cause on PostgreSQL: a jsonb or geometric operator
		// written with one ?, read as a placeholder.
		err = fmt.Errorf("%w (a literal ? — the jsonb operators ?, ?| and ?& — is written ??)", err)
	}
	return err
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// classify reports whether args hold a List or a Fragment — either changes
// the text and the arguments by what it holds — and whether they hold a
// sql.NamedArg.
func classify(args []any) (lists, named bool) {
	for _, arg := range args {
		switch arg.(type) {
		case List, Fragment:
			lists = true
		case sql.NamedArg:
			named = true
		}
	}
	return lists, named
}

// facts is what a scan found: the bare ? it counted, whether the statement
// numbers its own parameters, and where an empty list stands (-1: none).
type facts struct {
	params   int
	numbered bool
	empty    int
}

// bind is the rewrite. The output is built only from the first change on,
// so a statement that needs none is returned as it is.
func (b Binder) bind(text string, args []any, lists bool) (string, []any, facts) {
	w := writer{text: text}
	bound := args
	if lists || b.Inline != nil {
		bound = make([]any, 0, len(args)+4)
	}
	params, numbered, empty := 0, false, -1
	s := scanner{flavor: b.Flavor, text: text}
	for {
		kind, start, end := s.next()
		if kind == markEnd {
			break
		}
		switch kind {
		case markNumbered:
			numbered = true
		case markDoubled:
			if b.Style != Keep {
				w.replace(start, end, 0)
				w.out.WriteByte('?')
			}
		case markParam:
			index := params
			params++
			if index < len(args) && b.Inline != nil {
				if inlined, ok := b.Inline(index); ok {
					w.replace(start, end, len(inlined))
					w.out.WriteString(inlined)
					continue
				}
			}
			var list List
			isList := false
			if index < len(args) {
				if fragment, ok := args[index].(Fragment); ok {
					// Its own ? are numbered on from here, and its
					// arguments bound where it stands.
					inner, innerArgs, _ := b.bind(fragment.sql, fragment.args, true)
					w.replace(start, end, len(inner))
					w.out.WriteString(inner)
					bound = append(bound, innerArgs...)
					continue
				}
				list, isList = args[index].(List)
			}
			switch {
			case isList && len(list.values) == 0:
				if empty < 0 {
					empty = start
				}
				w.replace(start, end, 4)
				w.out.WriteString("NULL")
			case isList:
				w.replace(start, end, 6*len(list.values))
				for i := range list.values {
					if i > 0 {
						w.out.WriteString(", ")
					}
					b.writePlaceholder(&w)
				}
				bound = append(bound, list.values...)
			default:
				if b.Style == Numbered {
					w.replace(start, end, 4)
					b.writePlaceholder(&w)
				} else if b.Next != nil {
					*b.Next++
				}
				if index < len(args) && (lists || b.Inline != nil) {
					bound = append(bound, args[index])
				}
			}
		}
	}
	if (lists || b.Inline != nil) && params < len(args) {
		// Unreached arguments are passed on for the driver to refuse.
		bound = append(bound, args[params:]...)
	}
	return w.done(), bound, facts{params: params, numbered: numbered, empty: empty}
}

// writer copies text into out lazily: until the first replacement nothing
// is allocated, and done returns text itself.
type writer struct {
	text    string
	out     strings.Builder
	copied  int // text[:copied] is in out
	started bool
}

// replace copies the text before start and skips to end; the caller then
// writes the replacement, about grow bytes long.
func (w *writer) replace(start, end, grow int) {
	if !w.started {
		w.started = true
		w.out.Grow(len(w.text) + grow + 16)
	}
	w.out.WriteString(w.text[w.copied:start])
	w.copied = end
}

func (w *writer) done() string {
	if !w.started {
		return w.text
	}
	w.out.WriteString(w.text[w.copied:])
	return w.out.String()
}

func (b Binder) writePlaceholder(w *writer) {
	if b.Next != nil {
		*b.Next++
	}
	if b.Style != Numbered {
		w.out.WriteByte('?')
		return
	}
	var digits [20]byte
	w.out.WriteByte('$')
	w.out.Write(strconv.AppendInt(digits[:0], int64(*b.Next), 10))
}

// underNotIn reports whether before ends with NOT IN ( — the list about to
// be written is a NOT IN list.
func underNotIn(before string) bool {
	before = strings.TrimRight(before, " \t\r\n")
	before, ok := strings.CutSuffix(before, "(")
	if !ok {
		return false
	}
	before = strings.TrimRight(before, " \t\r\n")
	if len(before) < 2 || !strings.EqualFold(before[len(before)-2:], "in") {
		return false
	}
	before = before[:len(before)-2]
	if len(before) > 0 && isIdentByte(before[len(before)-1]) {
		return false
	}
	before = strings.TrimRight(before, " \t\r\n")
	if len(before) < 3 || !strings.EqualFold(before[len(before)-3:], "not") {
		return false
	}
	before = before[:len(before)-3]
	return len(before) == 0 || !isIdentByte(before[len(before)-1])
}
