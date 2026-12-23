package orm

import (
	"context"
	"errors"
	"strings"
	"testing"
)

type userWithTitle struct {
	ID        int
	Email     string `orm:"column:email_address"`
	CreatedAt int64
	// users.* brings every column of users, and a read maps each one.
	LegacyFlag *string
	Title      string
}

// Select("*") and Select("users.*") are what v0.6.0 wrote as given; when
// Select's arguments became column names only they were refused with them.
// A star is every column, and a table's star every column of that table — a
// join's, or an alias's — with the table quoted in the dialect's own way.
func TestSelectTakesAStarAndATablesStar(t *testing.T) {
	rendered := map[Dialect]map[string]string{
		SQLite():   {"star": `SELECT * FROM "users"`, "table": `SELECT "users".*, "posts"."title" FROM "users"`, "alias": `SELECT "f".* FROM "users" AS "f"`},
		Postgres(): {"star": `SELECT * FROM "users"`, "table": `SELECT "users".*, "posts"."title" FROM "users"`, "alias": `SELECT "f".* FROM "users" AS "f"`},
		MySQL():    {"star": "SELECT * FROM `users`", "table": "SELECT `users`.*, `posts`.`title` FROM `users`", "alias": "SELECT `f`.* FROM `users` AS `f`"},
	}
	for dialect, want := range rendered {
		users := testDB(dialect).Model[User]()
		cases := map[string]*Query[User]{
			"star":  users.Select("*"),
			"table": users.Select("users.*", "posts.title").Join[Post](ColEq("posts.user_id", "users.id")),
			"alias": users.Alias("f").Select("f.*").JoinAs[User]("g", ColEq("g.id", "f.id")),
		}
		for name, query := range cases {
			sql, _, err := query.buildSelect("")
			if err != nil || len(sql) < len(want[name]) || sql[:len(want[name])] != want[name] {
				t.Errorf("%T %s: got %s, %v; want it to begin %s", dialect, name, sql, err, want[name])
			}
		}
	}

	db, ctx := openTestDB(t), context.Background()
	seedUsersWithPosts(t, db, 2, 1, 0)
	all, err := db.Model[Post]().Select("*").OrderBy(Asc("id")).All(ctx)
	if err != nil || len(all) != 2 || all[1].ID != 2 || all[1].UserID != 2 || all[1].Title != "post 1-0" {
		t.Fatalf("Select(*): %+v, %v", all, err)
	}
	// A star reads every column the table has, and a model's read maps each
	// one: users' legacy_flag has no field in User.
	if _, err := db.Model[User]().Select("*").All(ctx); err == nil || errors.Is(err, ErrInvalidIdentifier) {
		t.Fatalf("Select(*) of a table with a column User lacks: %v", err)
	}
	joined, err := db.Model[User]().Select("users.*", "posts.title").
		Join[Post](ColEq("posts.user_id", "users.id")).OrderBy(Asc("users.id")).
		As[userWithTitle]().All(ctx)
	if err != nil || len(joined) != 2 || joined[1].ID != 2 || joined[1].Email != "user1@example.com" || joined[1].Title != "post 1-0" {
		t.Fatalf("Select(users.*, posts.title): %+v, %v", joined, err)
	}
	aliased, err := db.Model[Post]().Alias("f").Select("f.*").
		JoinAs[User]("u", ColEq("u.id", "f.user_id")).Where(Eq("u.id", 1)).All(ctx)
	if err != nil || len(aliased) != 1 || aliased[0].Title != "post 0-0" {
		t.Fatalf("Select(f.*): %+v, %v", aliased, err)
	}

	// The star is Select's alone, and only on its own or after a table.
	users := db.Model[User]()
	refused := map[string]error{
		"Select star and more":   firstErr(users.Select("*; DROP TABLE users").All(ctx)),
		"Select table star list": firstErr(users.Select("users.* , 1").All(ctx)),
		"Select star renamed":    firstErr(users.Select("users.* AS everything").All(ctx)),
		"Select bare dot star":   firstErr(users.Select(".*").All(ctx)),
		"Asc":                    firstErr(users.OrderBy(Asc("*")).All(ctx)),
		"Desc of a table star":   firstErr(users.OrderBy(Desc("users.*")).All(ctx)),
		"GroupBy":                firstErr(users.Select("id").GroupBy("users.*").All(ctx)),
		"Pluck":                  firstErr(users.Pluck[string](ctx, "*")),
		"Sum":                    firstErr(users.Sum[int64](ctx, "*")),
		"Max":                    firstErr(users.Max[int64](ctx, "users.*")),
		"Eq":                     firstErr(users.Where(Eq("*", 1)).All(ctx)),
		"UpdateAll":              firstErr(users.Where(Eq("id", 1)).UpdateAll(ctx, map[string]any{"*": 1})),
	}
	for name, err := range refused {
		if !errors.Is(err, ErrInvalidIdentifier) {
			t.Errorf("%s: got %v, want ErrInvalidIdentifier", name, err)
		}
	}
	if n, err := users.Count(ctx); err != nil || n != 2 {
		t.Fatalf("users = %d, %v", n, err)
	}
}

// A star is one Select argument and any number of columns, so where a query
// must select exactly one — IN, NOT IN, Sub — or as many as InsertSelect
// fills, the builder cannot count it. It counted as one, and the statement
// went to the database: "sub-select returns 4 columns - expected 1" on
// SQLite, or the wrong rows copied where the counts happened to agree. Each
// is now refused by the ORM before any statement runs.
func TestAStarIsNotOneColumn(t *testing.T) {
	db, ctx := seedSubqueryData(t), context.Background()
	everyUser := db.Model[User]().Select("*")
	everyPost := db.Model[Post]().Select("posts.*")

	var errs map[string]error
	execs := 0
	onExec = func(string) { execs++ }
	defer func() { onExec = nil }()
	ran := countQueries(func() {
		errs = map[string]error{
			"InQuery *":        firstErr(db.Model[User]().Where(InQuery("id", everyUser)).All(ctx)),
			"NotInQuery t.*":   firstErr(db.Model[User]().Where(NotInQuery("id", everyPost)).All(ctx)),
			"Sub *":            firstErr(db.Model[User]().Select("id").SelectExpr(Sub(everyUser.Limit(1)).As("x")).As[struct{ ID, X int }]().All(ctx)),
			"InsertSelect *":   firstErr(InsertSelect(ctx, db.Model[Post](), []string{"title"}, everyUser)),
			"InsertSelect t.*": firstErr(InsertSelect(ctx, db.Model[Post](), []string{"id", "user_id", "title"}, everyPost)),
		}
	})
	for name, err := range errs {
		if err == nil || !strings.HasPrefix(err.Error(), "orm: ") || !strings.Contains(err.Error(), "selects every column of a table") {
			t.Errorf("%s: got %v, want the ORM's refusal of a star", name, err)
		}
	}
	if ran+int64(execs) != 0 {
		t.Errorf("%d statements reached the database", ran+int64(execs))
	}

	// EXISTS reads no column, so a star there is fine.
	if got := emails(t, db.Model[User]().Where(ExistsQuery(db.Model[Post]().Select("*").Where(ColEq("posts.user_id", "users.id"))))); got != "user0,user1" {
		t.Errorf("ExistsQuery with Select(*): %s", got)
	}
}
