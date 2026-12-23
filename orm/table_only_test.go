package orm

import (
	"context"
	"strings"
	"testing"
)

// A table-only query: a struct with no fields, and the table named with
// Table. It used to be refused at construction ("has no mappable fields"),
// so a bulk delete needed a dummy field to name a table it never read.
func tableOnly(db *DB) *Query[struct{}] { return db.Model[struct{}]().Table("users") }

func TestATableOnlyQueryCountsChecksAndPlucks(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	seedUsersWithPosts(t, db, 4, 0, 0)

	if n, err := tableOnly(db).Where(Gte("created_at", 2)).Count(ctx); err != nil || n != 2 {
		t.Fatalf("Count = %d, %v", n, err)
	}
	if found, err := tableOnly(db).Where(Eq("email_address", "user3@example.com")).Exists(ctx); err != nil || !found {
		t.Fatalf("Exists = %v, %v", found, err)
	}
	emails, err := tableOnly(db).OrderBy(Desc("id")).Limit(2).Pluck[string](ctx, "email_address")
	if err != nil || strings.Join(emails, ",") != "user3@example.com,user2@example.com" {
		t.Fatalf("Pluck = %v, %v", emails, err)
	}
	if most, err := tableOnly(db).Max[int64](ctx, "created_at"); err != nil || most != 3 {
		t.Fatalf("Max = %d, %v", most, err)
	}
}

func TestATableOnlyQueryUpdatesAndDeletes(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	seedUsersWithPosts(t, db, 5, 0, 0)

	if _, err := tableOnly(db).Where(Lt("created_at", 2)).
		UpdateAll(ctx, map[string]any{"email_address": Expr("'early-' || email_address")}); err != nil {
		t.Fatal(err)
	}
	result, err := tableOnly(db).Where(Eq("created_at", 4)).DeleteAll(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if n, _ := result.RowsAffected(); n != 1 {
		t.Fatalf("deleted %d, want 1", n)
	}
	got := strings.Join(userEmails(t, db), ",")
	if want := "early-user0@example.com,early-user1@example.com,user2@example.com,user3@example.com"; got != want {
		t.Fatalf("left %s, want %s", got, want)
	}

	// Unfiltered is still refused.
	if _, err := tableOnly(db).DeleteAll(ctx); err != ErrUnsafeMutation {
		t.Fatalf("an unfiltered table-only delete = %v, want ErrUnsafeMutation", err)
	}
}

// A Limit on SQLite addresses rows by key, and a table-only struct names
// none: it addresses them by rowid instead, in the query's order.
func TestATableOnlyQueryDeletesInBatchesAndInOrder(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	seedUsersWithPosts(t, db, 7, 0, 0)

	if _, err := tableOnly(db).Where(Gte("created_at", 0)).OrderBy(Desc("created_at")).Limit(2).DeleteAll(ctx); err != nil {
		t.Fatal(err)
	}
	if got := len(userEmails(t, db)); got != 5 {
		t.Fatalf("a limited delete left %d rows, want 5", got)
	}
	if _, err := tableOnly(db).Where(Gte("created_at", 0)).OrderBy(Asc("created_at")).Limit(1).
		UpdateAll(ctx, map[string]any{"email_address": "first"}); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(userEmails(t, db), ","); got != "first,user1@example.com,user2@example.com,user3@example.com,user4@example.com" {
		t.Fatalf("after a limited update: %s", got)
	}

	deleted, err := tableOnly(db).Where(Gte("created_at", 1)).DeleteInBatches(ctx, 2)
	if err != nil || deleted != 4 {
		t.Fatalf("DeleteInBatches = %d, %v; want 4", deleted, err)
	}
	if got := strings.Join(userEmails(t, db), ","); got != "first" {
		t.Fatalf("left %s, want first", got)
	}
}

// Reading a row into the struct, or writing one from it, still needs the
// fields, and says what does not.
func TestATableOnlyQueryRefusesToReadOrWriteARow(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	seedUsersWithPosts(t, db, 1, 0, 0)

	check := func(name string, err error) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), "has no mappable fields") ||
			!strings.Contains(err.Error(), "table-only query") {
			t.Errorf("%s = %v, want the no-fields error naming what a table-only query can do", name, err)
		}
	}
	_, err := tableOnly(db).All(ctx)
	check("All", err)
	_, err = tableOnly(db).Select("id").All(ctx)
	check("All with Select", err)
	_, err = tableOnly(db).First(ctx)
	check("First", err)
	_, err = tableOnly(db).Paginate(ctx, 1, 10)
	check("Paginate", err)
	_, err = tableOnly(db).Create(ctx, &struct{}{})
	check("Create", err)

	// And an unnamed struct with no Table has no table to change.
	if _, err := db.Model[struct{}]().Where(Eq("id", 1)).DeleteAll(ctx); err == nil ||
		!strings.Contains(err.Error(), "no table") {
		t.Fatalf("DeleteAll without a table = %v", err)
	}
	if _, err := db.Model[struct{}]().Count(ctx); err == nil || !strings.Contains(err.Error(), "no table") {
		t.Fatalf("Count without a table = %v", err)
	}
}

// As reprojects a table-only query into a struct that does have fields.
func TestATableOnlyQueryReadsThroughAs(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	seedUsersWithPosts(t, db, 2, 0, 0)
	type row struct {
		Email string `orm:"column:email_address"`
	}
	rows, err := tableOnly(db).Select("email_address").OrderBy(Asc("id")).As[row]().All(ctx)
	if err != nil || len(rows) != 2 || rows[1].Email != "user1@example.com" {
		t.Fatalf("As = %+v, %v", rows, err)
	}
}
