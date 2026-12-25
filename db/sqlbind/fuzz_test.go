package sqlbind_test

import (
	"errors"
	"regexp"
	"strings"
	"testing"

	"lemmego.org/db/sqlbind"
)

// FuzzRebind holds the rewrite to properties that need no oracle: it never
// panics; Check and Rebind agree on whether a statement is refused; on MySQL
// and SQLite a statement without ?? or a list comes back byte for byte; on
// PostgreSQL every argument gets its own $n, and a fragment kept with
// Style Keep and rewritten again reads as the statement rewritten at once —
// which is how a subquery is bound inside its statement.
func FuzzRebind(f *testing.F) {
	for _, seed := range []string{
		"SELECT * FROM t WHERE a = ? AND b = ?",
		"SELECT 'what?', \"odd?\", `x?`, [y?], ? -- ?\n/* ? */",
		`SELECT E'\'?', 'it''s ?', 'a\', ?`,
		"SELECT $$?$$, $t$ ? $t$, ?, a$b",
		"SELECT data ?? 'k', data ??| ARRAY[?], ??&",
		"SELECT /* a /* ? */ ? */ ?, # ?\n?",
		"SELECT /*! ? */ 1--?\n",
		"SELECT $1, ?1, $2",
		"SELECT id FROM t WHERE id NOT IN (?)",
		"'", "\"", "$", "$$", "/*", "--", "?", "??", "???", "E'", "[",
	} {
		f.Add(seed, uint8(2))
		f.Add(seed, uint8(0x81))
	}
	f.Fuzz(func(t *testing.T, query string, nargs uint8) {
		args := make([]any, int(nargs%6))
		for i := range args {
			args[i] = i
		}
		want := len(args)
		if nargs&0x80 != 0 && len(args) > 0 {
			args[0] = sqlbind.ListOf([]int{10, 11})
			want++
		}
		for _, flavor := range []sqlbind.Flavor{sqlbind.SQLite, sqlbind.MySQL, sqlbind.Postgres} {
			got, bound, err := sqlbind.Rebind(flavor, query, args)
			if check := sqlbind.Check(flavor, query, args); (check == nil) != (err == nil) {
				t.Fatalf("flavor %d: Check %v, Rebind %v", flavor, check, err)
			}
			if err != nil {
				if !errors.Is(err, sqlbind.ErrArgumentCount) && !errors.Is(err, sqlbind.ErrMixedPlaceholders) {
					t.Fatalf("flavor %d: unexpected error %v", flavor, err)
				}
				continue
			}
			if len(bound) != want && !numbers.MatchString(query) {
				t.Fatalf("flavor %d: %d arguments bound, want %d", flavor, len(bound), want)
			}
			if flavor != sqlbind.Postgres && !strings.Contains(query, "??") && want == len(args) && got != query {
				t.Fatalf("flavor %d rewrote %q to %q", flavor, query, got)
			}
			if flavor != sqlbind.Postgres {
				continue
			}
			for i := 1; i <= want && !numbers.MatchString(query); i++ {
				if !strings.Contains(got, "$"+itoa(i)) {
					t.Fatalf("$%d missing from %q (from %q)", i, got, query)
				}
			}
			kept, keptArgs := sqlbind.Binder{Flavor: flavor, Style: sqlbind.Keep}.Bind(query, args)
			next := 0
			again, _ := sqlbind.Binder{Flavor: flavor, Style: sqlbind.Numbered, Next: &next}.Bind(kept, keptArgs)
			if again != got {
				t.Fatalf("kept then bound %q, bound at once %q (from %q)", again, got, query)
			}
		}
	})
}

// numbers matches a parameter the statement may number itself, which
// passes the statement through unchecked.
var numbers = regexp.MustCompile(`[?$][0-9]`)

func itoa(i int) string {
	if i < 10 {
		return string(rune('0' + i))
	}
	return itoa(i/10) + string(rune('0'+i%10))
}
