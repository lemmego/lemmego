package orm

import (
	"context"
	"strings"
	"testing"
)

// MySQL assigns left to right; the others read the row as it was. The order
// UpdateAll writes for MySQL puts a reader ahead of what it reads.
func TestUpdateAllOrdersMySQLAssignmentsSoEachReadsTheOldValue(t *testing.T) {
	q := testDB(MySQL()).Model[User]().Where(Eq("id", 1))
	query, args, err := q.UpdateAllSQL(map[string]any{
		"created_at":    Expr("created_at + ?", 10),
		"email_address": Expr("CONCAT(email_address, '-', created_at, ?)", "x"),
		"legacy_flag":   "plain",
	})
	if err != nil {
		t.Fatal(err)
	}
	want := "UPDATE `users` SET `email_address` = CONCAT(email_address, '-', created_at, ?), `created_at` = created_at + ?, `legacy_flag` = ? WHERE"
	if !strings.HasPrefix(query, want) {
		t.Fatalf("got  %s\nwant %s…", query, want)
	}
	if len(args) != 4 || args[0] != "x" || args[1] != 10 || args[2] != "plain" {
		t.Fatalf("args = %v", args)
	}

	// The others keep the sorted order: they read the old row anyway.
	query, _, err = testDB(Postgres()).Model[User]().Where(Eq("id", 1)).UpdateAllSQL(map[string]any{
		"created_at": Expr("created_at + ?", 10), "email_address": Expr("email_address || created_at"),
	})
	if err != nil || !strings.HasPrefix(query, `UPDATE "users" SET "created_at" = created_at + $1, "email_address" =`) {
		t.Fatalf("postgres: %s, %v", query, err)
	}
}

// A swap has no order on MySQL, so it is refused there, with a reason.
func TestUpdateAllRefusesOnMySQLAssignmentsThatReadEachOther(t *testing.T) {
	_, _, err := testDB(MySQL()).Model[User]().Where(Eq("id", 1)).UpdateAllSQL(map[string]any{
		"created_at": Expr("`legacy_flag`"), "legacy_flag": Expr("users.created_at"),
	})
	if err == nil || !strings.Contains(err.Error(), "created_at and legacy_flag") ||
		!strings.Contains(err.Error(), "left to right") {
		t.Fatalf("a swap on MySQL = %v", err)
	}
	if _, _, err := testDB(SQLite()).Model[User]().Where(Eq("id", 1)).UpdateAllSQL(map[string]any{
		"created_at": Expr("legacy_flag"), "legacy_flag": Expr("created_at"),
	}); err != nil {
		t.Fatalf("a swap on SQLite: %v", err)
	}
}

// What counts as reading a column: a name outside a string, not a function,
// unqualified or qualified by the table being updated.
func TestColumnsReadBy(t *testing.T) {
	got := columnsReadBy("COALESCE(users.score, `Bonus`, \"extra\", 'name', other.points, ?) + count", "users")
	for _, want := range []string{"score", "bonus", "extra", "count"} {
		if !got[want] {
			t.Errorf("missing %s in %v", want, got)
		}
	}
	for _, not := range []string{"coalesce", "name", "points", "other", "users"} {
		if got[not] {
			t.Errorf("%s counted as a read: %v", not, got)
		}
	}
}

// UpdateSet takes the same path, so its assignments' order does not change
// what they read.
func TestUpdateSetOrderDoesNotChangeTheResult(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	seedUsersWithPosts(t, db, 1, 0, 0) // created_at 0
	created := NewField[User, int64]("created_at")
	email := NewField[User, string]("email_address")
	if _, err := db.Model[User]().Where(Eq("id", 1)).UpdateSet(ctx,
		created.SetExpr(Expr("created_at + ?", 5)), email.SetExpr(Expr("'at-' || created_at"))); err != nil {
		t.Fatal(err)
	}
	user, err := db.Model[User]().Find(ctx, 1)
	if err != nil || user.CreatedAt != 5 || user.Email != "at-0" {
		t.Fatalf("got %+v, %v; want created_at 5 and the old 0 in the email", user, err)
	}
}
