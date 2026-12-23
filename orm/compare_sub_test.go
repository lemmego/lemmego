package orm

import (
	"context"
	"reflect"
	"strings"
	"testing"
)

// A comparison takes a scalar subquery — or any expression — on its right:
// orm.Eq("created_at", orm.Sub(q)). It is written in place, its arguments
// numbered where it stands.
func TestComparisonsTakeASubqueryOnTheRight(t *testing.T) {
	db := testDB(Postgres())
	latest := db.Model[Post]().SelectExpr(Expr("MAX(user_id)")).Where(Eq("title", "x"))
	query, args := db.Model[User]().Where(Gt("created_at", 1), Eq("id", Sub(latest)), Lt("id", Expr("? * 2", 50))).
		Limit(5).SQL()
	want := `WHERE "created_at" > $1 AND "id" = (SELECT MAX(user_id) FROM "posts" WHERE "title" = $2) AND "id" < $3 * 2 LIMIT $4`
	if !strings.Contains(query, want) {
		t.Fatalf("got  %s\nwant …%s", query, want)
	}
	if !reflect.DeepEqual(args, []any{1, "x", 50, 5}) {
		t.Fatalf("args = %v", args)
	}

	for op, constructor := range map[string]func(string, any) Predicate{"<>": Ne, ">=": Gte, "<=": Lte, ">": Gt, "<": Lt} {
		query, _ := db.Model[User]().Where(constructor("id", Sub(latest))).SQL()
		if !strings.Contains(query, `"id" `+op+` (SELECT MAX(user_id)`) {
			t.Errorf("%s: %s", op, query)
		}
	}

	// In a join's condition too.
	query, args = db.Model[User]().JoinTable("posts", And(ColEq("posts.user_id", "users.id"),
		Eq("posts.id", Sub(db.Model[Post]().SelectExpr(Expr("MIN(id)")).Where(Gt("id", 3)))))).Where(Eq("users.id", 9)).SQL()
	if !strings.Contains(query, `"posts"."id" = (SELECT MIN(id) FROM "posts" WHERE "id" > $1)`) ||
		!reflect.DeepEqual(args, []any{3, 9}) {
		t.Fatalf("join: %s %v", query, args)
	}
}

func TestAComparedSubqueryCarriesItsErrors(t *testing.T) {
	db := testDB(Postgres())
	_, err := db.Model[User]().Where(Eq("id", Sub(db.Model[Post]().Select("id", "title")))).All(context.Background())
	if err == nil || !strings.Contains(err.Error(), "one column") {
		t.Fatalf("a two-column subquery = %v", err)
	}
}

// MySQL cannot read the table an UPDATE or DELETE changes in a subquery
// (error 1093) except from a derived table, so a compared one is read
// through one, as one under IN is.
func TestAComparedSubqueryOfTheMutatedTableIsDerivedOnMySQL(t *testing.T) {
	db := testDB(MySQL())
	query, _, err := db.Model[User]().Where(Eq("id", Sub(db.Model[User]().SelectExpr(Expr("MAX(id)"))))).DeleteAllSQL()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(query, "`id` = (SELECT * FROM (SELECT MAX(id) FROM `users`) AS `orm_sub`)") {
		t.Fatalf("got %s", query)
	}
}

func TestComparingToASubqueryOnSQLite(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	seedUsersWithPosts(t, db, 4, 0, 0) // created_at 0-3
	newest := Sub(db.Model[User]().SelectExpr(Expr("MAX(created_at)")).Where(Lt("created_at", 3)))
	users, err := db.Model[User]().Where(Eq("created_at", newest)).All(ctx)
	if err != nil || len(users) != 1 || users[0].CreatedAt != 2 {
		t.Fatalf("got %+v, %v", users, err)
	}
	if _, err := db.Model[User]().Where(Gte("created_at", Sub(db.Model[User]().SelectExpr(Expr("MAX(created_at)"))))).
		DeleteAll(ctx); err != nil {
		t.Fatal(err)
	}
	if n, _ := db.Model[User]().Count(ctx); n != 3 {
		t.Fatalf("left %d users, want 3", n)
	}
}
