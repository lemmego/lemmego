package orm

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
)

// RawOrdering binds arguments, numbered with every other argument of the
// statement: after the WHERE's and before the LIMIT's, which is the order
// PostgreSQL's $N must follow.
func TestRawOrderingArgumentsAreNumberedInStatementOrder(t *testing.T) {
	db := Open(nil, Postgres())
	q := db.Model[User]().
		Where(Eq("email_address", "a@example.com"), Gt("created_at", 5)).
		OrderBy(RawOrdering("(email_address = ?) DESC", "b@example.com"), Asc("id"),
			RawOrdering("CASE WHEN created_at > ? THEN ? ELSE 0 END", 7, 1)).
		Limit(10).Offset(20)

	query, args := q.SQL()
	for _, want := range []string{
		`WHERE "email_address" = $1 AND "created_at" > $2`,
		`ORDER BY (email_address = $3) DESC, "id" ASC, CASE WHEN created_at > $4 THEN $5 ELSE 0 END`,
		`LIMIT $6 OFFSET $7`,
	} {
		if !strings.Contains(query, want) {
			t.Errorf("missing %s in\n%s", want, query)
		}
	}
	if want := []any{"a@example.com", 5, "b@example.com", 7, 1, 10, 20}; !reflect.DeepEqual(args, want) {
		t.Fatalf("args = %v, want %v", args, want)
	}
}

// In a subquery, a derived table and a scalar, the ordering's arguments are
// renumbered by the enclosing statement like the rest.
func TestRawOrderingArgumentsInsideASubquery(t *testing.T) {
	db := Open(nil, Postgres())
	newest := db.Model[Post]().Select("user_id").Where(Eq("title", "x")).
		OrderBy(RawOrdering("(title = ?) DESC", "pinned")).Limit(3)
	q := db.Model[User]().Where(Gt("created_at", 1), InQuery("id", newest)).
		OrderBy(RawOrdering("(email_address = ?) DESC", "me")).Limit(5)

	query, args := q.SQL()
	for _, want := range []string{
		`"created_at" > $1`,
		`"title" = $2 ORDER BY (title = $3) DESC LIMIT $4)`,
		`ORDER BY (email_address = $5) DESC LIMIT $6`,
	} {
		if !strings.Contains(query, want) {
			t.Errorf("missing %s in\n%s", want, query)
		}
	}
	if want := []any{1, "x", "pinned", 3, "me", 5}; !reflect.DeepEqual(args, want) {
		t.Fatalf("args = %v, want %v", args, want)
	}

	scalar := Sub(db.Model[Post]().SelectExpr(Expr("title")).Where(ColEq("posts.user_id", "users.id")).
		OrderBy(RawOrdering("(title = ?) DESC", "pinned")).Limit(1))
	query, args = db.Model[User]().Select("id").SelectExpr(scalar.As("top")).Where(Eq("id", 9)).SQL()
	if !strings.Contains(query, `ORDER BY (title = $1) DESC LIMIT $2) AS "top"`) ||
		!strings.Contains(query, `"id" = $3`) {
		t.Errorf("scalar subquery:\n%s", query)
	}
	if want := []any{"pinned", 1, 9}; !reflect.DeepEqual(args, want) {
		t.Fatalf("scalar args = %v, want %v", args, want)
	}
}

// A limited mutation orders inside its key subquery, and natively on MySQL.
func TestRawOrderingArgumentsInALimitedMutation(t *testing.T) {
	ordered := func(dialect Dialect) *Query[User] {
		return Open(nil, dialect).Model[User]().Where(Gt("created_at", 1)).
			OrderBy(RawOrdering("(email_address = ?) DESC", "keep@example.com")).Limit(2)
	}
	set := map[string]any{"legacy_flag": "x"}
	for _, tc := range []struct {
		name   string
		render func() (string, []any, error)
		want   string
		args   []any
	}{
		{"postgres DeleteAll", ordered(Postgres()).DeleteAllSQL,
			`WHERE "created_at" > $1 ORDER BY (email_address = $2) DESC LIMIT $3)`,
			[]any{1, "keep@example.com", 2}},
		{"postgres UpdateAll", func() (string, []any, error) { return ordered(Postgres()).UpdateAllSQL(set) },
			`WHERE "created_at" > $2 ORDER BY (email_address = $3) DESC LIMIT $4)`,
			[]any{"x", 1, "keep@example.com", 2}},
		{"mysql DeleteAll", ordered(MySQL()).DeleteAllSQL,
			"WHERE `created_at` > ? ORDER BY (email_address = ?) DESC LIMIT ?",
			[]any{1, "keep@example.com", 2}},
		{"mysql UpdateAll", func() (string, []any, error) { return ordered(MySQL()).UpdateAllSQL(set) },
			"WHERE `created_at` > ? ORDER BY (email_address = ?) DESC LIMIT ?",
			[]any{"x", 1, "keep@example.com", 2}},
	} {
		query, args, err := tc.render()
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if !strings.Contains(query, tc.want) {
			t.Errorf("%s: missing %s in\n%s", tc.name, tc.want, query)
		}
		if !reflect.DeepEqual(args, tc.args) {
			t.Errorf("%s: args = %v, want %v", tc.name, args, tc.args)
		}
	}
}

// A literal ? in a RawOrdering — PostgreSQL's jsonb ? operator — is
// written ??; a single ? is a placeholder, with or without arguments, and
// one with no argument to fill it is refused before anything is sent.
func TestRawOrderingLiteralQuestionMarkIsDoubled(t *testing.T) {
	pg := Open(nil, Postgres())
	query, args := pg.Model[User]().Where(Eq("id", 1)).
		OrderBy(RawOrdering("(meta ?? 'pinned') DESC")).SQL()
	if !strings.Contains(query, `ORDER BY (meta ? 'pinned') DESC`) || len(args) != 1 {
		t.Fatalf("%s %v", query, args)
	}
	_, _, err := pg.Model[User]().Where(Eq("id", 1)).
		OrderBy(RawOrdering("(meta ? 'pinned') DESC")).buildSelect("")
	if !errors.Is(err, ErrArgumentCount) || !strings.Contains(err.Error(), "orm.RawOrdering") {
		t.Fatalf("err = %v", err)
	}
}

func TestRawOrderingArgumentsOnSQLite(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	seedUsersWithPosts(t, db, 5, 0, 0)

	users, err := db.Model[User]().Where(Gte("created_at", 1)).
		OrderBy(RawOrdering("(email_address = ?) DESC", "user3@example.com"), Asc("id")).Limit(3).All(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(users) != 3 || users[0].Email != "user3@example.com" || users[1].Email != "user1@example.com" {
		t.Fatalf("got %+v", users)
	}

	page, err := db.Model[User]().Where(Gte("created_at", 1)).
		OrderBy(RawOrdering("(email_address = ?) DESC", "user4@example.com"), Asc("id")).Paginate(ctx, 1, 2)
	if err != nil || page.Total != 4 || page.Items[0].Email != "user4@example.com" {
		t.Fatalf("Paginate = %+v, %v", page, err)
	}

	if _, err := db.Model[User]().Where(Gte("created_at", 0)).
		OrderBy(RawOrdering("(email_address = ?) DESC", "user2@example.com")).Limit(1).DeleteAll(ctx); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(userEmails(t, db), ","); strings.Contains(got, "user2@") {
		t.Fatalf("the ordering's first row survived: %s", got)
	}
}
