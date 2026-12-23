package orm

import (
	"context"
	"testing"
)

var articleFields = struct {
	Title Field[Article, string]
	Views Field[Article, int]
}{
	Title: NewField[Article, string]("title"),
	Views: NewField[Article, int]("views"),
}

func TestUpdateSetWithTypedAssignments(t *testing.T) {
	db, ctx := openMilestone6DB(t), context.Background()
	seedArticles(t, db, 3) // views 0, 10, 20

	_, err := db.Model[Article]().Where(articleFields.Views.Gte(10)).
		UpdateSet(ctx, articleFields.Title.Set("popular"), articleFields.Views.SetExpr(Expr("views + ?", 1)))
	if err != nil {
		t.Fatal(err)
	}
	articles, err := db.Model[Article]().OrderBy(Asc("id")).All(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if articles[0].Title != "article 0" || articles[1].Title != "popular" || articles[1].Views != 11 || articles[2].Views != 21 {
		t.Fatalf("got %+v", articles)
	}

	if _, err := db.Model[Article]().UpdateSet(ctx, articleFields.Title.Set("x")); err == nil {
		t.Fatal("an unfiltered UpdateSet ran")
	}
	if _, err := db.Model[Article]().Where(Gte("views", 0)).
		UpdateSet(ctx, articleFields.Views.Set(1), articleFields.Views.Set(2)); err == nil {
		t.Fatal("a column assigned twice was accepted")
	}
	query, args, err := testDB(Postgres()).Model[Article]().Where(Eq("id", 1)).UpdateSetSQL(articleFields.Views.Set(5))
	if err != nil || query != `UPDATE "articles" SET "views" = $1 WHERE "id" = $2 AND "deleted_at" IS NULL` || args[0] != 5 {
		t.Fatalf("got %s %v %v", query, args, err)
	}
}

// A field of another model does not compile as an assignment here:
//
//	db.Model[Article]().UpdateSet(ctx, NewField[User, string]("email_address").Set("x"))
//	// cannot use … (value of type Assignment[User]) as Assignment[Article]
