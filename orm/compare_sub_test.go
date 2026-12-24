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
	want := `WHERE "created_at" > $1 AND "id" = (SELECT MAX(user_id) FROM "posts" WHERE "title" = $2) AND "id" < ($3 * 2) LIMIT $4`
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

// An expression on a comparison's right is compared whole: it is written in
// parentheses, as a subquery is, so an AND or a comparison inside it cannot
// bind to the column on the left.
func TestAComparedExpressionIsParenthesised(t *testing.T) {
	db := testDB(Postgres())
	for op, constructor := range map[string]func(string, any) Predicate{"=": Eq, "<>": Ne, ">": Gt, ">=": Gte, "<": Lt, "<=": Lte} {
		query, args := db.Model[User]().Where(Eq("email_address", "a"), constructor("created_at", Expr("id = ? AND legacy_flag IS NULL", 7))).SQL()
		want := `WHERE "email_address" = $1 AND "created_at" ` + op + ` (id = $2 AND legacy_flag IS NULL)`
		if !strings.Contains(query, want) || !reflect.DeepEqual(args, []any{"a", 7}) {
			t.Errorf("%s: got  %s %v\nwant …%s", op, query, args, want)
		}
	}

	// In a HAVING and in a join's condition.
	query, _ := db.Model[Post]().Select("user_id").GroupBy("user_id").Having(Gt("user_id", Expr("1 OR 2"))).SQL()
	if !strings.Contains(query, `HAVING "user_id" > (1 OR 2)`) {
		t.Errorf("having: %s", query)
	}
	query, args := db.Model[User]().JoinTable("posts", And(ColEq("posts.user_id", "users.id"),
		Ne("posts.title", Expr("? || users.email_address", "re: ")))).SQL()
	if !strings.Contains(query, `"posts"."title" <> ($1 || users.email_address)`) || !reflect.DeepEqual(args, []any{"re: "}) {
		t.Errorf("join: %s %v", query, args)
	}

	// MySQL's ? placeholders, and a subquery still in one pair of its own.
	mysql := testDB(MySQL())
	query, _ = mysql.Model[User]().Where(Ne("created_at", Expr("id = ? AND legacy_flag IS NULL", 7)),
		Eq("id", Sub(mysql.Model[Post]().SelectExpr(Expr("MAX(user_id)"))))).SQL()
	if !strings.Contains(query, "`created_at` <> (id = ? AND legacy_flag IS NULL) AND `id` = (SELECT MAX(user_id) FROM `posts`)") {
		t.Errorf("mysql: %s", query)
	}
}

// precedenceRow's done <> (active AND note IS NULL) holds for a row that
// ("done" <> active) AND note IS NULL — the unparenthesised reading — does
// not: done and active both true, with a note.
type precedenceRow struct {
	ID     int `orm:"primaryKey;autoIncrement"`
	Done   bool
	Active bool
	Note   *string
}

func (precedenceRow) TableName() string { return "orm_precedence_rows" }

func TestAComparedExpressionBindsWholeOnSQLite(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	if _, err := db.Exec(ctx, `CREATE TABLE orm_precedence_rows (id INTEGER PRIMARY KEY AUTOINCREMENT, done BOOLEAN NOT NULL, active BOOLEAN NOT NULL, note TEXT)`); err != nil {
		t.Fatal(err)
	}
	note := "x"
	for _, row := range []*precedenceRow{
		{Done: true, Active: true, Note: &note}, // 1: matches only when the expression is compared whole
		{Done: false, Active: true},             // 2: matches either way
		{Done: true, Active: true},              // 3: matches neither way
	} {
		if _, err := db.Model[precedenceRow]().Create(ctx, row); err != nil {
			t.Fatal(err)
		}
	}
	for _, expression := range []SQLExpr{Expr("active AND note IS NULL"), Expr("active = ? AND note IS NULL", true)} {
		rows, err := db.Model[precedenceRow]().Where(Ne("done", expression)).OrderBy(Asc("id")).All(ctx)
		if err != nil {
			t.Errorf("%s: %v", expression.SQL, err)
			continue
		}
		if len(rows) != 2 || rows[0].ID != 1 || rows[1].ID != 2 {
			t.Errorf("%s: got %+v, want rows 1 and 2", expression.SQL, rows)
		}
	}
}
