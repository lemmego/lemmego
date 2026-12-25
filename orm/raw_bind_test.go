package orm

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestInListInFragments(t *testing.T) {
	pg := Open(nil, Postgres())
	query, args := pg.Model[User]().Where(Eq("created_at", 1),
		RawPredicate("id IN (?) AND email_address <> ?", InList([]int{4, 5, 6}), "x")).
		SelectExpr(Expr("id = ANY(ARRAY[?]) AS listed", InList([]int{9}))).SQL()
	want := `SELECT id = ANY(ARRAY[$1]) AS listed FROM "users" WHERE "created_at" = $2 AND id IN ($3, $4, $5) AND email_address <> $6`
	if query != want {
		t.Fatalf("\n got %s\nwant %s", query, want)
	}
	if !reflect.DeepEqual(args, []any{9, 1, 4, 5, 6, "x"}) {
		t.Fatalf("args = %v", args)
	}

	// Inside a subquery the list is spread once, and numbered by the
	// statement it is part of.
	inner := pg.Model[Post]().Select("user_id").Where(RawPredicate("title IN (?)", InList([]string{"a", "b"})))
	query, args = pg.Model[User]().Where(Eq("created_at", 2), InQuery("id", inner)).SQL()
	if !strings.Contains(query, `"created_at" = $1 AND "id" IN (SELECT "user_id" FROM "posts" WHERE title IN ($2, $3))`) ||
		!reflect.DeepEqual(args, []any{2, "a", "b"}) {
		t.Fatalf("%s %v", query, args)
	}
}

func TestEmptyInList(t *testing.T) {
	sqlite := Open(nil, SQLite())
	query, args := sqlite.Model[User]().Where(RawPredicate("id IN (?)", InList([]int(nil)))).SQL()
	if !strings.Contains(query, "WHERE id IN (NULL)") || len(args) != 0 {
		t.Fatalf("%s %v", query, args)
	}
	_, _, err := sqlite.Model[User]().Where(RawPredicate("id NOT IN (?)", InList([]int{}))).buildSelect("")
	if !errors.Is(err, ErrEmptyNotIn) {
		t.Fatalf("err = %v", err)
	}
}

func TestDoubledQuestionMarkInSubqueryReachesPostgresOnce(t *testing.T) {
	pg := Open(nil, Postgres())
	inner := pg.Model[Post]().Select("user_id").Where(RawPredicate("meta ?? 'k' AND title = ?", "t"))
	query, args := pg.Model[User]().Where(Eq("id", 1), InQuery("id", inner)).SQL()
	if !strings.Contains(query, `WHERE meta ? 'k' AND title = $2)`) || !reflect.DeepEqual(args, []any{1, "t"}) {
		t.Fatalf("%s %v", query, args)
	}
}

func TestFragmentArgumentCountIsChecked(t *testing.T) {
	for _, dialect := range []Dialect{Postgres(), MySQL(), SQLite()} {
		db := Open(nil, dialect)
		for name, q := range map[string]*Query[User]{
			"orm.RawPredicate": db.Model[User]().Where(RawPredicate("id = ? AND created_at = ?", 1)),
			"orm.Expr":         db.Model[User]().SelectExpr(Expr("id + ?")),
			"orm.RawOrdering":  db.Model[User]().OrderBy(RawOrdering("id = ?", 1, 2)),
		} {
			_, _, err := q.buildSelect("")
			if !errors.Is(err, ErrArgumentCount) || !strings.Contains(err.Error(), name) {
				t.Errorf("%s %s: err = %v", dialect.Name(), name, err)
			}
		}
	}
	_, _, err := Open(nil, Postgres()).Model[User]().Where(RawPredicate("id = $1 OR id = ?", 1, 2)).buildSelect("")
	if !errors.Is(err, ErrMixedPlaceholders) {
		t.Fatalf("mixed: err = %v", err)
	}
}

// A fragment written with $1 and no ? is written as it is, as before.
func TestDollarFragmentPassesThrough(t *testing.T) {
	query, args := Open(nil, Postgres()).Model[User]().Where(RawPredicate("id = $1", 5)).SQL()
	if !strings.Contains(query, "WHERE id = $1") || !reflect.DeepEqual(args, []any{5}) {
		t.Fatalf("%s %v", query, args)
	}
}

func TestRawAndExecOnSQLite(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	if _, err := db.Exec(ctx, "INSERT INTO users (email_address, created_at) VALUES (?, ?), (?, ?), ('what?', 3)",
		"a@example.com", 1, "b@example.com", 2); err != nil {
		t.Fatal(err)
	}
	type row struct {
		ID    int
		Email string `orm:"column:email_address"`
	}
	rows, err := db.Raw[row]("SELECT id, email_address FROM users WHERE email_address IN (?) -- ?\nORDER BY id",
		InList([]string{"b@example.com", "what?"})).All(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].Email != "b@example.com" || rows[1].Email != "what?" {
		t.Fatalf("rows = %+v", rows)
	}

	if _, err := db.Exec(ctx, "DELETE FROM users WHERE id = ?"); !errors.Is(err, ErrArgumentCount) {
		t.Fatalf("Exec count: err = %v", err)
	}
	if _, err := db.Raw[row]("SELECT id FROM users WHERE id = ?", 1, 2).All(ctx); !errors.Is(err, ErrArgumentCount) {
		t.Fatalf("Raw count: err = %v", err)
	}
	res, err := db.Exec(ctx, "DELETE FROM users WHERE id NOT IN (?) AND email_address <> 'what?'", InList([]int{rows[0].ID}))
	if err != nil {
		t.Fatal(err)
	}
	if n, _ := res.RowsAffected(); n != 1 {
		t.Fatalf("deleted %d", n)
	}
	if _, err := db.Exec(ctx, "DELETE FROM users WHERE id NOT IN (?)", InList([]int{})); !errors.Is(err, ErrEmptyNotIn) {
		t.Fatalf("empty NOT IN: err = %v", err)
	}
	if _, err := db.Exec(ctx, Verbatim("UPDATE users SET email_address = 'v?' WHERE id = ?1"), rows[0].ID); err != nil {
		t.Fatal(err)
	}
}

func TestAmbientRawAndExecRewrite(t *testing.T) {
	db := openTestDB(t)
	ctx := WithConnection(context.Background(), db)
	if _, err := Exec(ctx, "INSERT INTO users (email_address, created_at) VALUES (?, ?)", "c@example.com", 5); err != nil {
		t.Fatal(err)
	}
	type row struct{ ID int }
	rows, err := Raw[row]("SELECT id FROM users WHERE created_at IN (?)", InList([]int64{5, 6})).All(ctx)
	if err != nil || len(rows) != 1 {
		t.Fatalf("%v %v", rows, err)
	}
	if _, err := Exec(ctx, "SELECT ?"); !errors.Is(err, ErrArgumentCount) {
		t.Fatalf("err = %v", err)
	}
}
