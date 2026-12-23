package orm

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// A builder's string arguments are column names, quoted. They were written
// into the SQL as given when they did not look like one, so a sort column
// taken from a request — OrderBy(orm.Asc(r.URL.Query().Get("sort"))) — was
// an injection.
func TestColumnArgumentsAreColumnsOnly(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	seedUsersWithPosts(t, db, 2, 1, 0)
	users := db.Model[User]()
	hostile := "id; DROP TABLE users; --"

	refused := map[string]error{
		"Asc":          firstErr(users.OrderBy(Asc(hostile)).All(ctx)),
		"Desc":         firstErr(users.OrderBy(Desc("LOWER(email_address)")).All(ctx)),
		"Select":       firstErr(users.Select("LOWER(email_address)").All(ctx)),
		"GroupBy":      firstErr(users.Select("created_at").GroupBy("DATE(created_at)").All(ctx)),
		"Pluck":        firstErr(users.Pluck[string](ctx, "email_address || 'x'")),
		"Sum":          firstErr(users.Sum[int64](ctx, "created_at * 2")),
		"Eq":           firstErr(users.Where(Eq("LOWER(email_address)", "x")).All(ctx)),
		"Having":       firstErr(users.Select("created_at").GroupBy("created_at").Having(Gt("COUNT(*)", 1)).All(ctx)),
		"ColEq":        firstErr(users.Where(ColEq("id", "id OR 1 = 1")).All(ctx)),
		"UpdateAll":    firstErr(users.Where(Eq("id", 1)).UpdateAll(ctx, map[string]any{"email_address = 'x', created_at": 1})),
		"DeleteAll":    firstErr(users.Where(Gt("id", 0)).OrderBy(Asc(hostile)).Limit(1).DeleteAll(ctx)),
		"InQuery":      firstErr(users.Where(InQuery("id OR 1 = 1", db.Model[Post]().Select("user_id"))).All(ctx)),
		"Select alias": firstErr(users.Select("id AS x; --").All(ctx)),
	}
	for name, err := range refused {
		if !errors.Is(err, ErrInvalidIdentifier) {
			t.Errorf("%s: got %v, want ErrInvalidIdentifier", name, err)
		}
	}
	if n, err := users.Count(ctx); err != nil || n != 2 {
		t.Fatalf("users = %d, %v", n, err)
	}

	// Each has a way to say "this is an expression".
	if _, err := users.OrderBy(RawOrdering("LOWER(email_address) DESC")).All(ctx); err != nil {
		t.Error(err)
	}
	if _, err := users.SelectExpr(Expr("LOWER(email_address) AS email_address")).As[User]().All(ctx); err != nil {
		t.Error(err)
	}
	if _, err := users.Select("created_at").GroupByExpr(Expr("created_at % ?", 2)).All(ctx); err != nil {
		t.Error(err)
	}
	if _, err := users.Where(RawPredicate("LOWER(email_address) = ?", "user0@example.com")).All(ctx); err != nil {
		t.Error(err)
	}
	if _, err := users.Select("created_at").GroupBy("created_at").Having(RawPredicate("COUNT(*) > ?", 0)).All(ctx); err != nil {
		t.Error(err)
	}

	// A column renamed with AS is two names, both quoted.
	query, _, err := testDB(Postgres()).Model[User]().Select("users.email_address AS contact").buildSelect("")
	if err != nil || !strings.HasPrefix(query, `SELECT "users"."email_address" AS "contact" FROM`) {
		t.Errorf("got %s %v", query, err)
	}
}

func firstErr[V any](_ V, err error) error { return err }
