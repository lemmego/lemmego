package sqlbind_test

import (
	"database/sql"
	"errors"
	"reflect"
	"strings"
	"testing"

	"lemmego.org/db/sqlbind"
)

type rebindCase struct {
	name  string
	query string
	args  []any
	want  string
	bound []any // nil: args unchanged
	err   error
}

func runRebind(t *testing.T, flavor sqlbind.Flavor, cases []rebindCase) {
	t.Helper()
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, bound, err := sqlbind.Rebind(flavor, c.query, c.args)
			if c.err != nil {
				if !errors.Is(err, c.err) {
					t.Fatalf("err = %v, want %v", err, c.err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != c.want {
				t.Fatalf("sql\n got: %q\nwant: %q", got, c.want)
			}
			want := c.bound
			if want == nil {
				want = c.args
			}
			if !reflect.DeepEqual(bound, want) {
				t.Fatalf("args = %#v, want %#v", bound, want)
			}
		})
	}
}

func TestRebindPostgres(t *testing.T) {
	runRebind(t, sqlbind.Postgres, []rebindCase{
		{name: "numbers each ?", query: "SELECT * FROM t WHERE a = ? AND b = ?", args: []any{1, 2},
			want: "SELECT * FROM t WHERE a = $1 AND b = $2"},
		{name: "no placeholders", query: "SELECT 1", want: "SELECT 1"},
		{name: "? in a string", query: "SELECT 'what?', ? FROM t", args: []any{1},
			want: "SELECT 'what?', $1 FROM t"},
		{name: "doubled quote in a string", query: "SELECT 'it''s ?', ?", args: []any{1},
			want: "SELECT 'it''s ?', $1"},
		{name: "backslash is literal in a standard string", query: `SELECT 'a\', ?`, args: []any{1},
			want: `SELECT 'a\', $1`},
		{name: "E string escapes with backslash", query: `SELECT E'a\'?', ?`, args: []any{1},
			want: `SELECT E'a\'?', $1`},
		{name: "e string lower case", query: `SELECT e'\'?', ?`, args: []any{1},
			want: `SELECT e'\'?', $1`},
		{name: "a name ending in e is not an escape string", query: `SELECT name'\?' , ?`, args: []any{1},
			want: `SELECT name'\?' , $1`},
		{name: "quoted identifier", query: `SELECT "odd?col" FROM t WHERE a = ?`, args: []any{1},
			want: `SELECT "odd?col" FROM t WHERE a = $1`},
		{name: "dollar quote", query: "SELECT $$is it?$$, ?", args: []any{1},
			want: "SELECT $$is it?$$, $1"},
		{name: "tagged dollar quote", query: "DO $fn$ BEGIN PERFORM '?'; END $fn$; SELECT ?", args: []any{1},
			want: "DO $fn$ BEGIN PERFORM '?'; END $fn$; SELECT $1"},
		{name: "dollar quote holding another tag", query: "SELECT $a$ $b$ ? $b$ $a$, ?", args: []any{1},
			want: "SELECT $a$ $b$ ? $b$ $a$, $1"},
		{name: "$ inside a name", query: "SELECT a$b FROM t WHERE c = ?", args: []any{1},
			want: "SELECT a$b FROM t WHERE c = $1"},
		{name: "line comment", query: "SELECT ? -- why?\nFROM t", args: []any{1},
			want: "SELECT $1 -- why?\nFROM t"},
		{name: "block comment", query: "SELECT /* ? */ ?", args: []any{1},
			want: "SELECT /* ? */ $1"},
		{name: "nested block comment", query: "SELECT /* a /* ? */ ? */ ?", args: []any{1},
			want: "SELECT /* a /* ? */ ? */ $1"},
		{name: "jsonb ?? is a literal ?", query: "SELECT id FROM docs WHERE data ?? 'key' AND id > ?", args: []any{5},
			want: "SELECT id FROM docs WHERE data ? 'key' AND id > $1"},
		{name: "jsonb ??| and ??&", query: "SELECT data ??| ARRAY['a'], data ??& ARRAY[?]", args: []any{"b"},
			want: "SELECT data ?| ARRAY['a'], data ?& ARRAY[$1]"},
		{name: "$n only passes through", query: "SELECT * FROM t WHERE a = $1 AND b = $2", args: []any{1, 2},
			want: "SELECT * FROM t WHERE a = $1 AND b = $2"},
		{name: "$n with ?? rewrites only ??", query: "SELECT data ?? $1", args: []any{"k"},
			want: "SELECT data ? $1"},
		{name: "mixing ? and $n", query: "SELECT ? , $1", args: []any{1}, err: sqlbind.ErrMixedPlaceholders},
		{name: "jsonb ? written once", query: "SELECT data ? 'k' FROM t WHERE id = $1", args: []any{1},
			err: sqlbind.ErrMixedPlaceholders},
		{name: "too few arguments", query: "SELECT ?, ?", args: []any{1}, err: sqlbind.ErrArgumentCount},
		{name: "too many arguments", query: "SELECT ?", args: []any{1, 2}, err: sqlbind.ErrArgumentCount},
		{name: "list", query: "SELECT * FROM t WHERE a = ? AND id IN (?) AND b = ?",
			args:  []any{"x", sqlbind.ListOf([]int{7, 8, 9}), true},
			want:  "SELECT * FROM t WHERE a = $1 AND id IN ($2, $3, $4) AND b = $5",
			bound: []any{"x", 7, 8, 9, true}},
		{name: "empty list", query: "SELECT * FROM t WHERE id IN (?)", args: []any{sqlbind.ListOf([]int{})},
			want: "SELECT * FROM t WHERE id IN (NULL)", bound: []any{}},
		{name: "empty list under NOT IN", query: "SELECT * FROM t WHERE id NOT IN (?)",
			args: []any{sqlbind.ListOf([]int{})}, err: sqlbind.ErrEmptyNotIn},
		{name: "empty list under not  in, lower case", query: "SELECT * FROM t WHERE id not\n in ( ?)",
			args: []any{sqlbind.ListOf([]string(nil))}, err: sqlbind.ErrEmptyNotIn},
		{name: "verbatim", query: sqlbind.Verbatim("SELECT data ? 'k', $1"), args: []any{1},
			want: "SELECT data ? 'k', $1"},
		{name: "named arguments pass through", query: "SELECT @a, ?", args: []any{sql.Named("a", 1)},
			want: "SELECT @a, ?"},
		{name: "unterminated string", query: "SELECT ?, 'oops ?", args: []any{1},
			want: "SELECT $1, 'oops ?"},
		{name: "? at the end", query: "a=?", args: []any{1}, want: "a=$1"},
		{name: "three marks pair from the left", query: "SELECT data ??? ", args: []any{1},
			want: "SELECT data ?$1 "},
	})
}

func TestRebindMySQL(t *testing.T) {
	runRebind(t, sqlbind.MySQL, []rebindCase{
		{name: "unchanged", query: "SELECT * FROM t WHERE a = ? AND b = ?", args: []any{1, 2},
			want: "SELECT * FROM t WHERE a = ? AND b = ?"},
		{name: "backslash escape in a string", query: `SELECT 'it\'s ?', ?`, args: []any{1},
			want: `SELECT 'it\'s ?', ?`},
		{name: "double-quoted string", query: `SELECT "a \"?\" b", ?`, args: []any{1},
			want: `SELECT "a \"?\" b", ?`},
		{name: "backtick identifier", query: "SELECT `odd?` FROM t WHERE a = ?", args: []any{1},
			want: "SELECT `odd?` FROM t WHERE a = ?"},
		{name: "hash comment", query: "SELECT ? # really?\n", args: []any{1}, want: "SELECT ? # really?\n"},
		{name: "-- needs a space", query: "SELECT 1--?", args: []any{1}, want: "SELECT 1--?"},
		{name: "-- comment", query: "SELECT ? -- ?\n", args: []any{1}, want: "SELECT ? -- ?\n"},
		{name: "executable comment is SQL", query: "SELECT /*! ? */ 1", args: []any{1},
			want: "SELECT /*! ? */ 1"},
		{name: "comment", query: "SELECT /* ? */ ?", args: []any{1}, want: "SELECT /* ? */ ?"},
		{name: "?? is a literal ?", query: "SELECT '?' , ??", args: nil, want: "SELECT '?' , ?"},
		{name: "count", query: "SELECT ?", args: nil, err: sqlbind.ErrArgumentCount},
		{name: "list", query: "DELETE FROM t WHERE id IN (?)", args: []any{sqlbind.ListOf([]string{"a", "b"})},
			want: "DELETE FROM t WHERE id IN (?, ?)", bound: []any{"a", "b"}},
		{name: "$1 is not a parameter", query: "SELECT ?, '$1'", args: []any{1}, want: "SELECT ?, '$1'"},
	})
}

func TestRebindSQLite(t *testing.T) {
	runRebind(t, sqlbind.SQLite, []rebindCase{
		{name: "unchanged", query: "SELECT ? , ?", args: []any{1, 2}, want: "SELECT ? , ?"},
		{name: "bracket identifier", query: "SELECT [odd?] FROM t WHERE a = ?", args: []any{1},
			want: "SELECT [odd?] FROM t WHERE a = ?"},
		{name: "backslash is literal", query: `SELECT 'a\', ?`, args: []any{1}, want: `SELECT 'a\', ?`},
		{name: "?NNN passes through", query: "SELECT ?1, ?1", args: []any{1}, want: "SELECT ?1, ?1"},
		{name: "$NNN passes through", query: "SELECT $1, $1", args: []any{1}, want: "SELECT $1, $1"},
		{name: "mixed", query: "SELECT ?1, ?", args: []any{1}, err: sqlbind.ErrMixedPlaceholders},
		{name: "list", query: "SELECT * FROM t WHERE id IN (?) AND a = ?",
			args: []any{sqlbind.ListOf([]int64{1}), 2}, want: "SELECT * FROM t WHERE id IN (?) AND a = ?",
			bound: []any{int64(1), 2}},
	})
}

func TestBinderContinuesTheCounter(t *testing.T) {
	next := 2
	b := sqlbind.Binder{Flavor: sqlbind.Postgres, Style: sqlbind.Numbered, Next: &next}
	got, args := b.Bind("a = ? AND note <> 'x?' AND id IN (?)", []any{1, sqlbind.ListOf([]int{4, 5})})
	if got != "a = $3 AND note <> 'x?' AND id IN ($4, $5)" {
		t.Fatalf("got %q", got)
	}
	if !reflect.DeepEqual(args, []any{1, 4, 5}) || next != 5 {
		t.Fatalf("args %v next %d", args, next)
	}
}

func TestBinderKeepLeavesDoubledMarks(t *testing.T) {
	b := sqlbind.Binder{Flavor: sqlbind.Postgres, Style: sqlbind.Keep}
	got, _ := b.Bind("data ?? ? AND id IN (?)", []any{"k", sqlbind.ListOf([]int{1, 2})})
	if got != "data ?? ? AND id IN (?, ?)" {
		t.Fatalf("got %q", got)
	}
	// Bound again as part of the statement, the marks become what they
	// stand for.
	next := 0
	again, _ := sqlbind.Binder{Flavor: sqlbind.Postgres, Style: sqlbind.Numbered, Next: &next}.Bind(got, []any{"k", 1, 2})
	if again != "data ? $1 AND id IN ($2, $3)" {
		t.Fatalf("again %q", again)
	}
}

func TestBinderInline(t *testing.T) {
	next := 0
	b := sqlbind.Binder{Flavor: sqlbind.Postgres, Style: sqlbind.Numbered, Next: &next,
		Inline: func(i int) (string, bool) { return "EXCLUDED.n", i == 1 }}
	got, args := b.Bind("? + ? + '?'", []any{1, "inlined"})
	if got != "$1 + EXCLUDED.n + '?'" || !reflect.DeepEqual(args, []any{1}) {
		t.Fatalf("got %q %v", got, args)
	}
}

func TestCheck(t *testing.T) {
	for _, c := range []struct {
		flavor sqlbind.Flavor
		sql    string
		args   []any
		err    error
	}{
		{sqlbind.Postgres, "a = ? AND b = 'x?'", []any{1}, nil},
		{sqlbind.Postgres, "a = ?", nil, sqlbind.ErrArgumentCount},
		{sqlbind.Postgres, "a = $1", []any{1}, nil},
		{sqlbind.Postgres, "a = $1 AND b = ?", []any{1, 2}, sqlbind.ErrMixedPlaceholders},
		{sqlbind.MySQL, `a = 'it\'s?' AND b = ?`, []any{1}, nil},
		{sqlbind.SQLite, "id NOT IN (?)", []any{sqlbind.ListOf([]int{})}, sqlbind.ErrEmptyNotIn},
		{sqlbind.SQLite, "id IN (?)", []any{sqlbind.ListOf([]int{})}, nil},
		{sqlbind.Postgres, sqlbind.Verbatim("data ? 'k'"), nil, nil},
	} {
		if err := sqlbind.Check(c.flavor, c.sql, c.args); !errors.Is(err, c.err) || (c.err == nil && err != nil) {
			t.Errorf("Check(%q) = %v, want %v", c.sql, err, c.err)
		}
	}
}

func TestCountErrorHintsAtDoubledMarksOnPostgres(t *testing.T) {
	_, _, err := sqlbind.Rebind(sqlbind.Postgres, "SELECT data ? 'k' FROM t WHERE id = ?", []any{1})
	if err == nil || !strings.Contains(err.Error(), "written ??") || !strings.Contains(err.Error(), "2 placeholders, 1 argument") {
		t.Fatalf("err = %v", err)
	}
}

func TestRebindLeavesUnchangedStatementsUnallocated(t *testing.T) {
	query := "SELECT * FROM t WHERE a = ? AND note = 'x?' -- ?\n"
	args := []any{1}
	allocs := testing.AllocsPerRun(100, func() {
		got, _, err := sqlbind.Rebind(sqlbind.MySQL, query, args)
		if err != nil || got != query {
			t.Fatal(got, err)
		}
	})
	if allocs != 0 {
		t.Fatalf("%v allocations", allocs)
	}
}

func TestRebindChecksTheArgumentsOfARememberedStatement(t *testing.T) {
	query := "SELECT * FROM remembered WHERE a = ? AND b = ?"
	if _, _, err := sqlbind.Rebind(sqlbind.Postgres, query, []any{1, 2}); err != nil {
		t.Fatal(err)
	}
	got, _, err := sqlbind.Rebind(sqlbind.Postgres, query, []any{1, 2})
	if err != nil || got != "SELECT * FROM remembered WHERE a = $1 AND b = $2" {
		t.Fatalf("second rewrite %q, %v", got, err)
	}
	if _, _, err := sqlbind.Rebind(sqlbind.Postgres, query, []any{1}); !errors.Is(err, sqlbind.ErrArgumentCount) {
		t.Fatalf("err = %v", err)
	}
	if _, _, err := sqlbind.Rebind(sqlbind.MySQL, query, []any{1}); !errors.Is(err, sqlbind.ErrArgumentCount) {
		t.Fatalf("MySQL err = %v", err)
	}
}

func TestFragmentIsWrittenInPlaceOfItsPlaceholder(t *testing.T) {
	sub := sqlbind.FragmentOf("SELECT id FROM t WHERE a = ? AND b IN (?) AND c ?? 'k'", "x", sqlbind.ListOf([]int{1, 2}))
	runRebind(t, sqlbind.Postgres, []rebindCase{
		{name: "numbers run on through the fragment", query: "SELECT * FROM u WHERE z = ? AND id IN (?) AND y = ?",
			args:  []any{"before", sub, "after"},
			want:  "SELECT * FROM u WHERE z = $1 AND id IN (SELECT id FROM t WHERE a = $2 AND b IN ($3, $4) AND c ? 'k') AND y = $5",
			bound: []any{"before", "x", 1, 2, "after"}},
		{name: "a fragment twice", query: "? UNION ?", args: []any{sqlbind.FragmentOf("SELECT ?", 1), sqlbind.FragmentOf("SELECT ?", 2)},
			want: "SELECT $1 UNION SELECT $2", bound: []any{1, 2}},
		{name: "a fragment with no arguments", query: "SELECT * FROM (?) x WHERE x.a = ?", args: []any{sqlbind.FragmentOf("SELECT 1 AS a"), 1},
			want: "SELECT * FROM (SELECT 1 AS a) x WHERE x.a = $1", bound: []any{1}},
		{name: "a fragment whose count is wrong", query: "SELECT ?", args: []any{sqlbind.FragmentOf("SELECT ?, ?", 1)},
			err: sqlbind.ErrArgumentCount},
		{name: "a fragment that numbers its own", query: "SELECT ?", args: []any{sqlbind.FragmentOf("SELECT $1", 1)},
			err: sqlbind.ErrNumberedFragment},
		{name: "the fragment counts as one argument", query: "SELECT ?, ?", args: []any{sub},
			err: sqlbind.ErrArgumentCount},
	})
	runRebind(t, sqlbind.MySQL, []rebindCase{
		{name: "kept positional", query: "SELECT * FROM u WHERE z = ? AND id IN (?)", args: []any{"before", sub},
			want:  "SELECT * FROM u WHERE z = ? AND id IN (SELECT id FROM t WHERE a = ? AND b IN (?, ?) AND c ? 'k')",
			bound: []any{"before", "x", 1, 2}},
	})
	if err := sqlbind.Check(sqlbind.SQLite, "SELECT * FROM (?) x WHERE a = ?", []any{sub, 1}); err != nil {
		t.Fatalf("Check: %v", err)
	}
	if err := sqlbind.Check(sqlbind.SQLite, "SELECT * FROM (?) x", []any{sqlbind.FragmentOf("SELECT ?")}); !errors.Is(err, sqlbind.ErrArgumentCount) {
		t.Fatalf("Check of a fragment short of arguments: %v", err)
	}
}
