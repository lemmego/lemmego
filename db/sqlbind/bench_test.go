package sqlbind_test

import (
	"testing"

	"lemmego.org/db/sqlbind"
)

// A statement the size of a hand-written report query: joins, a string
// literal, a comment and five placeholders.
const benchQuery = `SELECT u.id, u.email, COUNT(o.id) AS orders, SUM(o.cents) AS cents
FROM users u
JOIN orders o ON o.user_id = u.id AND o.status <> 'cancelled?'
-- only the paying ones
WHERE u.created_at >= ? AND u.created_at < ? AND o.cents > ?
  AND u.country = ? AND u.deleted_at IS NULL
GROUP BY u.id, u.email
HAVING COUNT(o.id) > ?
ORDER BY cents DESC`

var benchArgs = []any{"2026-01-01", "2026-02-01", 100, "BD", 2}

func BenchmarkRebind(b *testing.B) {
	for _, c := range []struct {
		name   string
		flavor sqlbind.Flavor
		query  string
		args   []any
	}{
		{"MySQL/unchanged", sqlbind.MySQL, benchQuery, benchArgs},
		{"SQLite/unchanged", sqlbind.SQLite, benchQuery, benchArgs},
		{"Postgres/numbered", sqlbind.Postgres, benchQuery, benchArgs},
		{"Postgres/short", sqlbind.Postgres, "SELECT * FROM users WHERE id = ?", []any{1}},
		{"MySQL/short", sqlbind.MySQL, "SELECT * FROM users WHERE id = ?", []any{1}},
		{"Postgres/dollar-only", sqlbind.Postgres, "SELECT * FROM users WHERE id = $1 AND email = $2", []any{1, "a"}},
		{"Postgres/list10", sqlbind.Postgres, "SELECT * FROM users WHERE id IN (?) AND active = ?",
			[]any{sqlbind.ListOf([]int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}), true}},
	} {
		b.Run(c.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, _, err := sqlbind.Rebind(c.flavor, c.query, c.args); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkBindFragment(b *testing.B) {
	b.ReportAllocs()
	args := []any{"x"}
	for b.Loop() {
		next := 3
		sqlbind.Binder{Flavor: sqlbind.Postgres, Style: sqlbind.Numbered, Next: &next}.Bind("lower(email) = ?", args)
	}
}

// BenchmarkScan is the rewrite without the memo: what a statement costs the
// first time it is seen.
func BenchmarkScan(b *testing.B) {
	for _, c := range []struct {
		name   string
		flavor sqlbind.Flavor
		style  sqlbind.Style
	}{
		{"MySQL", sqlbind.MySQL, sqlbind.Positional},
		{"Postgres", sqlbind.Postgres, sqlbind.Numbered},
	} {
		b.Run(c.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				next := 0
				sqlbind.Binder{Flavor: c.flavor, Style: c.style, Next: &next}.Bind(benchQuery, benchArgs)
			}
		})
	}
}
