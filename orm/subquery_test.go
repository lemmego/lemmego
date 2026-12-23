package orm

import (
	"context"
	"errors"
	"strings"
	"testing"
)

type userPostCount struct {
	Email string `orm:"column:email_address"`
	Posts int
}

type userTotal struct {
	UserID int
	Posts  int
}

// seedSubqueryData: users 0-3; user0 has 2 posts, user1 has 1, the others none.
func seedSubqueryData(t *testing.T) *DB {
	t.Helper()
	db, ctx := openTestDB(t), context.Background()
	seedUsersWithPosts(t, db, 4, 0, 0)
	for userID, titles := range map[int][]string{1: {"a", "b"}, 2: {"c"}} {
		for _, title := range titles {
			if _, err := db.Model[Post]().Create(ctx, &Post{UserID: userID, Title: title}); err != nil {
				t.Fatal(err)
			}
		}
	}
	return db
}

func emails(t *testing.T, q *Query[User]) string {
	t.Helper()
	users, err := q.OrderBy(Asc("id")).All(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	out := make([]string, len(users))
	for i, user := range users {
		out[i] = strings.TrimSuffix(user.Email, "@example.com")
	}
	return strings.Join(out, ",")
}

func TestSubqueryPredicates(t *testing.T) {
	db := seedSubqueryData(t)
	authors := db.Model[Post]().Select("user_id")

	if got := emails(t, db.Model[User]().Where(InQuery("id", authors))); got != "user0,user1" {
		t.Errorf("InQuery: %s", got)
	}
	if got := emails(t, db.Model[User]().Where(NotInQuery("id", authors))); got != "user2,user3" {
		t.Errorf("NotInQuery: %s", got)
	}
	theirs := db.Model[Post]().Where(ColEq("posts.user_id", "users.id"))
	if got := emails(t, db.Model[User]().Where(ExistsQuery(theirs))); got != "user0,user1" {
		t.Errorf("ExistsQuery: %s", got)
	}
	if got := emails(t, db.Model[User]().Where(NotExistsQuery(theirs.Where(Eq("title", "c"))))); got != "user0,user2,user3" {
		t.Errorf("NotExistsQuery: %s", got)
	}
	// Arguments on both sides of the subquery keep their order.
	mixed := db.Model[User]().Where(Gte("id", 1), InQuery("id", authors.Where(Ne("title", "a"))), Lte("id", 3))
	if got := emails(t, mixed); got != "user0,user1" {
		t.Errorf("mixed: %s", got)
	}
}

func TestSubAsAValue(t *testing.T) {
	db, ctx := seedSubqueryData(t), context.Background()
	count := db.Model[Post]().SelectExpr(Expr("COUNT(*)")).Where(ColEq("posts.user_id", "users.id"))

	rows, err := db.Model[User]().Select("email_address").SelectExpr(Sub(count).As("posts")).
		OrderBy(Asc("id")).As[userPostCount]().All(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 4 || rows[0].Posts != 2 || rows[1].Posts != 1 || rows[2].Posts != 0 {
		t.Fatalf("got %+v", rows)
	}

	if _, err := db.Model[User]().Where(Gte("id", 1)).UpdateAll(ctx, map[string]any{"created_at": Sub(count)}); err != nil {
		t.Fatal(err)
	}
	stamped, err := db.Model[User]().OrderBy(Asc("id")).Pluck[int64](ctx, "created_at")
	if err != nil || len(stamped) != 4 || stamped[0] != 2 || stamped[1] != 1 || stamped[3] != 0 {
		t.Fatalf("created_at = %v, %v", stamped, err)
	}
}

func TestFromSub(t *testing.T) {
	db, ctx := seedSubqueryData(t), context.Background()
	totals := db.Model[Post]().Select("user_id").SelectExpr(Expr("COUNT(*) AS posts")).GroupBy("user_id")
	rows, err := testFrom(db, totals).Where(Gt("posts", 1)).All(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].UserID != 1 || rows[0].Posts != 2 {
		t.Fatalf("got %+v", rows)
	}
	if _, err := testFrom(db, totals).Where(Gt("posts", 1)).DeleteAll(ctx); err == nil {
		t.Fatal("a DeleteAll from a derived table ran")
	}
}

func testFrom(db *DB, totals *Query[Post]) *Query[userTotal] {
	return db.Model[userTotal]().FromSub("totals", totals)
}

func TestSubqueryErrorsAreReported(t *testing.T) {
	db, ctx := seedSubqueryData(t), context.Background()
	if _, err := db.Model[User]().Where(InQuery("id", db.Model[Post]())).All(ctx); err == nil || !strings.Contains(err.Error(), "one column") {
		t.Errorf("an IN subquery selecting every column answered %v", err)
	}
	if _, err := db.Model[User]().SelectExpr(Sub(db.Model[Post]().Select("id", "title"))).All(ctx); err == nil {
		t.Error("a scalar subquery of two columns was accepted")
	}
	locked := db.Model[Post]().Select("user_id").ForUpdate() // SQLite has no locks
	if _, err := db.Model[User]().Where(InQuery("id", locked)).All(ctx); !errors.Is(err, ErrUnsupported) {
		t.Errorf("a subquery's own error was lost: %v", err)
	}
	if _, err := db.Model[User]().Where(Gte("id", 0)).DeleteAll(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestSubquerySQLOnEachDialect(t *testing.T) {
	pg := testDB(Postgres())
	query, args, err := pg.Model[User]().
		Where(Eq("email_address", "x"), InQuery("id", pg.Model[Post]().Select("user_id").Where(Eq("title", "t"))), Gt("id", 2)).
		buildSelect("1")
	if err != nil {
		t.Fatal(err)
	}
	want := `SELECT 1 FROM "users" WHERE "email_address" = $1 AND "id" IN (SELECT "user_id" FROM "posts" WHERE "title" = $2) AND "id" > $3`
	if query != want || len(args) != 3 || args[1] != "t" {
		t.Fatalf("got  %s %v\nwant %s", query, args, want)
	}

	my := testDB(MySQL())
	limited := my.Model[Post]().Select("user_id").OrderBy(Desc("id")).Limit(5)
	query, _, err = my.Model[User]().Where(InQuery("id", limited)).buildSelect("1")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(query, "IN (SELECT * FROM (SELECT `user_id` FROM `posts` ORDER BY `id` DESC LIMIT ?) AS `orm_sub`)") {
		t.Fatalf("MySQL's IN with LIMIT was not wrapped: %s", query)
	}

	// A subquery of the table being changed is wrapped on MySQL, and refused
	// under EXISTS.
	sameTable := my.Model[User]().Select("id").Where(Lt("created_at", 5))
	query, _, err = my.Model[User]().Where(InQuery("id", sameTable)).DeleteAllSQL()
	if err != nil || !strings.Contains(query, "IN (SELECT * FROM (SELECT `id` FROM `users`") {
		t.Fatalf("got %s, %v", query, err)
	}
	if _, _, err := my.Model[User]().Where(ExistsQuery(sameTable)).DeleteAllSQL(); err == nil || !strings.Contains(err.Error(), "1093") {
		t.Fatalf("an EXISTS of the deleted table answered %v", err)
	}
	// PostgreSQL needs neither.
	query, _, err = pg.Model[User]().Where(InQuery("id", pg.Model[User]().Select("id").Limit(3))).DeleteAllSQL()
	if err != nil || strings.Contains(query, "orm_sub") {
		t.Fatalf("got %s, %v", query, err)
	}
}
