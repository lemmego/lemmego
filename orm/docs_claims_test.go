package orm

import (
	"context"
	"testing"
)

// The README and the skill said an atomic increment could not be written,
// because UpdateAll binds every value. An orm.Expr value is written into
// the SET as SQL with its own arguments.
func TestUpdateAllIncrementsAtomicallyWithExpr(t *testing.T) {
	db, ctx := openMilestone6DB(t), context.Background()
	articles := seedArticles(t, db, 3) // views 0, 10, 20

	if _, err := db.Model[Article]().Where(Eq("id", articles[1].ID)).
		UpdateAll(ctx, map[string]any{"views": Expr("views + ?", 5)}); err != nil {
		t.Fatal(err)
	}
	views, err := db.Model[Article]().OrderBy(Asc("id")).Pluck[int](ctx, "views")
	if err != nil {
		t.Fatal(err)
	}
	if len(views) != 3 || views[0] != 0 || views[1] != 15 || views[2] != 20 {
		t.Fatalf("views = %v, want [0 15 20]", views)
	}
}

// Over a join, As[R] with no Select reads every field of R from the base
// table, so a field from the joined table is an unknown column; naming the
// columns reads them from where they are. The docs say so.
func TestAsOverAJoinReadsTheColumnsItIsGiven(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	seedUsersWithPosts(t, db, 1, 1, 0)
	type userPostRow struct {
		Email string `orm:"column:email_address"`
		Title string
	}
	joined := db.Model[User]().Join[Post](ColEq("posts.user_id", "users.id"))

	if _, err := joined.As[userPostRow]().All(ctx); err == nil {
		t.Fatal("As over a join read a joined table's field from the base table")
	}
	rows, err := joined.Select("users.email_address", "posts.title").As[userPostRow]().All(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Email != "user0@example.com" || rows[0].Title != "post 0-0" {
		t.Fatalf("got %+v", rows)
	}
}
