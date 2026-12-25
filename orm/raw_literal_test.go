package orm

import (
	"context"
	"reflect"
	"strings"
	"testing"
)

// A ? inside a string literal, a quoted name or a comment is text, not a
// placeholder: RawPredicate, Expr and RawOrdering number only the ones
// outside them.
func TestRawFragmentsLeaveQuestionMarksInLiteralsAlone(t *testing.T) {
	pg := Open(nil, Postgres())
	for _, tc := range []struct {
		name  string
		query func() (string, []any)
		want  string
		args  []any
	}{
		{"RawPredicate",
			func() (string, []any) {
				return pg.Model[User]().Where(Eq("id", 1),
					RawPredicate("email_address <> 'who?' AND email_address = ?", "a@example.com")).SQL()
			},
			`"id" = $1 AND email_address <> 'who?' AND email_address = $2`,
			[]any{1, "a@example.com"}},
		{"RawPredicate with a comment and a quoted name",
			func() (string, []any) {
				return pg.Model[User]().Where(RawPredicate(`"email_address" = ? /* or ? */`, "x")).SQL()
			},
			`"email_address" = $1 /* or ? */`,
			[]any{"x"}},
		{"SelectExpr",
			func() (string, []any) {
				return pg.Model[User]().SelectExpr(Expr("CASE WHEN id = ? THEN 'yes?' END AS flag", 7)).
					Where(Eq("id", 2)).SQL()
			},
			`CASE WHEN id = $1 THEN 'yes?' END AS flag FROM "users" WHERE "id" = $2`,
			[]any{7, 2}},
		{"RawOrdering",
			func() (string, []any) {
				return pg.Model[User]().Where(Eq("id", 3)).
					OrderBy(RawOrdering("(email_address = ? OR email_address = 'odd?') DESC", "b")).SQL()
			},
			`ORDER BY (email_address = $2 OR email_address = 'odd?') DESC`,
			[]any{3, "b"}},
	} {
		query, args := tc.query()
		if !strings.Contains(query, tc.want) {
			t.Errorf("%s: missing\n  %s\nin\n  %s", tc.name, tc.want, query)
		}
		if !reflect.DeepEqual(args, tc.args) {
			t.Errorf("%s: args = %v, want %v", tc.name, args, tc.args)
		}
	}
}

// On SQLite the literal's ? reaches the database as text, and the query
// finds the row whose value it is.
func TestRawPredicateLiteralQuestionMarkOnSQLite(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	if _, err := db.Exec(ctx, "INSERT INTO users (email_address, created_at) VALUES ('who?', 1), ('b@example.com', 2)"); err != nil {
		t.Fatal(err)
	}
	users, err := db.Model[User]().
		Where(RawPredicate("(email_address = 'who?' OR email_address = ?)", "b@example.com")).
		OrderBy(Asc("id")).All(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(users) != 2 || users[0].Email != "who?" {
		t.Fatalf("got %+v", users)
	}
}
