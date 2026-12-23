package orm

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func userEmails(t *testing.T, db *DB) []string {
	t.Helper()
	emails, err := db.Model[User]().OrderBy(Asc("id")).Pluck[string](context.Background(), "email_address")
	if err != nil {
		t.Fatal(err)
	}
	return emails
}

// A Limit on DeleteAll used to be dropped, so Limit(2).DeleteAll deleted
// every matching row. It deletes the first two, in the query's order.
func TestDeleteAllHonoursLimitAndOrder(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	seedUsersWithPosts(t, db, 5, 0, 0)

	result, err := db.Model[User]().Where(Gte("created_at", 0)).OrderBy(Desc("created_at")).Limit(2).DeleteAll(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if n, _ := result.RowsAffected(); n != 2 {
		t.Fatalf("deleted %d rows, want 2", n)
	}
	got := strings.Join(userEmails(t, db), ",")
	if want := "user0@example.com,user1@example.com,user2@example.com"; got != want {
		t.Fatalf("left %s, want %s", got, want)
	}
}

func TestUpdateAllHonoursLimitAndOrder(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	seedUsersWithPosts(t, db, 5, 0, 0)

	_, err := db.Model[User]().Where(Gte("created_at", 0)).OrderBy(Asc("created_at")).Limit(2).
		UpdateAll(ctx, map[string]any{"email_address": "first-two"})
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(userEmails(t, db), ",")
	if want := "first-two,first-two,user2@example.com,user3@example.com,user4@example.com"; got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}

// What a mutation cannot apply is refused, rather than dropped as the limit
// was.
func TestMutationsRefuseWhatTheyCannotApply(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	seedUsersWithPosts(t, db, 3, 1, 0)
	base := db.Model[User]().Where(Gte("created_at", 0))

	for name, query := range map[string]*Query[User]{
		"join":     base.Join[Post](ColEq("posts.user_id", "users.id")),
		"group by": base.GroupBy("email_address"),
		"having":   base.Having(Gt("created_at", 0)),
		"offset":   base.Limit(1).Offset(1),
	} {
		if _, err := query.DeleteAll(ctx); err == nil {
			t.Errorf("DeleteAll with a %s ran", name)
		}
		if _, err := query.UpdateAll(ctx, map[string]any{"email_address": "x"}); err == nil {
			t.Errorf("UpdateAll with a %s ran", name)
		}
	}
	if n, _ := db.Model[User]().Count(ctx); n != 3 {
		t.Fatalf("%d users left, want all 3", n)
	}
}

func TestLimitedMutationSQLOnEachDialect(t *testing.T) {
	for _, c := range []struct {
		name    string
		dialect Dialect
		want    string
	}{
		{"postgres", Postgres(),
			`DELETE FROM "users" WHERE "id" IN (SELECT "id" FROM "users" WHERE "created_at" < $1 ORDER BY "id" ASC LIMIT $2)`},
		{"sqlite", SQLite(),
			`DELETE FROM "users" WHERE "id" IN (SELECT "id" FROM "users" WHERE "created_at" < ? ORDER BY "id" ASC LIMIT ?)`},
		{"mysql", MySQL(),
			"DELETE FROM `users` WHERE `created_at` < ? ORDER BY `id` ASC LIMIT ?"},
		{"mariadb", MariaDB(),
			"DELETE FROM `users` WHERE `created_at` < ? ORDER BY `id` ASC LIMIT ?"},
	} {
		t.Run(c.name, func(t *testing.T) {
			query, args, err := testDB(c.dialect).Model[User]().Where(Lt("created_at", 9)).OrderBy(Asc("id")).Limit(100).DeleteAllSQL()
			if err != nil {
				t.Fatal(err)
			}
			if query != c.want || len(args) != 2 || args[1] != 100 {
				t.Fatalf("got  %s %v\nwant %s", query, args, c.want)
			}
		})
	}

	// The SET values come first, so the subquery's placeholders follow them.
	update, args, err := testDB(Postgres()).Model[User]().Where(Lt("created_at", 9)).Limit(10).
		UpdateAllSQL(map[string]any{"email_address": "x"})
	if err != nil {
		t.Fatal(err)
	}
	want := `UPDATE "users" SET "email_address" = $1 WHERE "id" IN (SELECT "id" FROM "users" WHERE "created_at" < $2 LIMIT $3)`
	if update != want || len(args) != 3 {
		t.Fatalf("got  %s %v\nwant %s", update, args, want)
	}

	// A composite key is matched as a row value.
	composite, _, err := testDB(Postgres()).Model[Enrollment]().Where(Eq("grade", "F")).Limit(5).DeleteAllSQL()
	if err != nil {
		t.Fatal(err)
	}
	want = `DELETE FROM "enrollments" WHERE ("student_id", "course_id") IN (SELECT "student_id", "course_id" FROM "enrollments" WHERE "grade" = $1 LIMIT $2)`
	if composite != want {
		t.Fatalf("got  %s\nwant %s", composite, want)
	}
}

func TestCompositeKeyLimitedDelete(t *testing.T) {
	db, ctx := openCompositeDB(t), context.Background()
	for student := 1; student <= 4; student++ {
		if _, err := db.Model[Enrollment]().Create(ctx, &Enrollment{StudentID: student, CourseID: 7, Grade: "F"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Model[Enrollment]().Where(Eq("grade", "F")).OrderBy(Asc("student_id")).Limit(3).DeleteAll(ctx); err != nil {
		t.Fatal(err)
	}
	left, err := db.Model[Enrollment]().All(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(left) != 1 || left[0].StudentID != 4 {
		t.Fatalf("left %+v, want only student 4", left)
	}
}

func TestDeleteInBatches(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	seedUsersWithPosts(t, db, 7, 0, 0)

	var deleted int64
	var err error
	statements := countStatements(t, func() {
		deleted, err = db.Model[User]().Where(Gte("created_at", 2)).DeleteInBatches(ctx, 2)
	})
	if err != nil {
		t.Fatal(err)
	}
	if deleted != 5 {
		t.Fatalf("deleted %d rows, want 5", deleted)
	}
	// 2 + 2 + 1: the third batch is short, so there is no fourth.
	if statements != 3 {
		t.Fatalf("ran %d DELETE statements, want 3 batches", statements)
	}
	if got := strings.Join(userEmails(t, db), ","); got != "user0@example.com,user1@example.com" {
		t.Fatalf("left %s", got)
	}

	if _, err := db.Model[User]().Where(Gte("created_at", 0)).DeleteInBatches(ctx, 0); err == nil {
		t.Fatal("a batch size of 0 was accepted")
	}
	if _, err := db.Model[User]().DeleteInBatches(ctx, 10); !errors.Is(err, ErrUnsafeMutation) {
		t.Fatalf("an unfiltered DeleteInBatches answered %v, want ErrUnsafeMutation", err)
	}
}

func TestDeleteInBatchesStopsWhenTheContextIsDone(t *testing.T) {
	db := openTestDB(t)
	seedUsersWithPosts(t, db, 6, 0, 0)

	// Cancelled as the first batch's DELETE runs, so the loop has to notice
	// before it starts the second.
	ctx, cancel := context.WithCancel(context.Background())
	onExec = func(query string) {
		if strings.HasPrefix(query, "DELETE") {
			cancel()
		}
	}
	t.Cleanup(func() { onExec = nil })

	deleted, err := db.Model[User]().Where(Gte("created_at", 0)).DeleteInBatches(ctx, 2)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want context.Canceled", err)
	}
	if deleted != 2 {
		t.Fatalf("deleted %d rows before stopping, want the one batch of 2", deleted)
	}
	onExec = nil
	if n, _ := db.Model[User]().Count(context.Background()); n != 4 {
		t.Fatalf("%d users left, want 4", n)
	}
}

// countStatements runs fn and reports how many DELETE statements it executed.
func countStatements(t *testing.T, fn func()) int {
	t.Helper()
	deletes := 0
	onExec = func(query string) {
		if strings.HasPrefix(query, "DELETE") {
			deletes++
		}
	}
	defer func() { onExec = nil }()
	fn()
	return deletes
}

// A soft-deletable model is marked, a batch at a time, and the marked rows
// leave the query, so the loop ends.
func TestDeleteInBatchesSoftDeletes(t *testing.T) {
	db, ctx := openMilestone6DB(t), context.Background()
	seedArticles(t, db, 5)

	deleted, err := db.Model[Article]().Where(Gte("views", 0)).DeleteInBatches(ctx, 2)
	if err != nil {
		t.Fatal(err)
	}
	if deleted != 5 {
		t.Fatalf("marked %d, want 5", deleted)
	}
	if n, _ := db.Model[Article]().OnlyTrashed().Count(ctx); n != 5 {
		t.Fatalf("%d trashed, want 5", n)
	}
}
