package orm

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

func TestInsertSelectCopiesRows(t *testing.T) {
	db, ctx := openCompositeDB(t), context.Background()
	seedUsersWithPosts(t, db, 3, 0, 0) // users 1, 2, 3

	source := db.Model[User]().Select("id").SelectExpr(Expr("?", 7), Expr("?", "B")).Where(Gte("id", 2))
	result, err := InsertSelect(ctx, db.Model[Enrollment](), []string{"student_id", "course_id", "grade"}, source)
	if err != nil {
		t.Fatal(err)
	}
	if n, _ := result.RowsAffected(); n != 2 {
		t.Fatalf("inserted %d rows, want 2", n)
	}

	// Again, with every row now a conflict.
	all := db.Model[User]().Select("id").SelectExpr(Expr("?", 7), Expr("?", "A"))
	if _, err := InsertSelect(ctx, db.Model[Enrollment](), []string{"student_id", "course_id", "grade"}, all); err == nil {
		t.Fatal("a duplicate key was inserted")
	}
	if _, err := InsertSelect(ctx, db.Model[Enrollment](), []string{"student_id", "course_id", "grade"}, all,
		OnConflictDoNothing("student_id", "course_id")); err != nil {
		t.Fatal(err)
	}
	if grades := enrollmentGrades(t, db); grades != "1:A,2:B,3:B" {
		t.Fatalf("after do nothing: %s", grades)
	}
	if _, err := InsertSelect(ctx, db.Model[Enrollment](), []string{"student_id", "course_id", "grade"}, all,
		OnConflictUpdate([]string{"student_id", "course_id"}, "grade")); err != nil {
		t.Fatal(err)
	}
	if grades := enrollmentGrades(t, db); grades != "1:A,2:A,3:A" {
		t.Fatalf("after update: %s", grades)
	}
}

func enrollmentGrades(t *testing.T, db *DB) string {
	t.Helper()
	rows, err := db.Model[Enrollment]().OrderBy(Asc("student_id")).All(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	out := make([]string, len(rows))
	for i, row := range rows {
		out[i] = string(rune('0'+row.StudentID)) + ":" + row.Grade
	}
	return strings.Join(out, ",")
}

func TestInsertSelectRefusesWhatItCannotDo(t *testing.T) {
	db := testDB(Postgres())
	users := db.Model[User]()
	for name, err := range map[string]error{
		"column count": insertSelectErr(db.Model[Post](), []string{"user_id", "title"}, users.Select("id")),
		"no columns":   insertSelectErr(db.Model[Post](), nil, users.Select("id")),
		"bad column":   insertSelectErr(db.Model[Post](), []string{"title; --"}, users.Select("id")),
		"every column": insertSelectErr(db.Model[Post](), []string{"user_id"}, users),
	} {
		if err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	one, other := openTestDB(t), openTestDB(t)
	if err := insertSelectErr(one.Model[Post](), []string{"user_id"}, other.Model[User]().Select("id")); err == nil {
		t.Error("a source from another handle was accepted")
	}
}

func insertSelectErr[T, S any](target *Query[T], columns []string, source *Query[S]) error {
	_, _, err := InsertSelectSQL(target, columns, source)
	return err
}

func TestInsertSelectSQLOnEachDialect(t *testing.T) {
	for _, c := range []struct {
		dialect Dialect
		want    string
	}{
		{Postgres(), `INSERT INTO "posts" ("user_id", "title") SELECT "id", $1 FROM "users" WHERE "id" > $2 ON CONFLICT ("user_id") DO UPDATE SET "title" = EXCLUDED."title"`},
		{MySQL(), "INSERT INTO `posts` (`user_id`, `title`) SELECT * FROM (SELECT `id` AS `user_id`, ? AS `title` FROM `users` WHERE `id` > ?) AS `orm_rows` ON DUPLICATE KEY UPDATE `posts`.`title` = VALUES(`title`)"},
		{SQLite(), `INSERT INTO "posts" ("user_id", "title") SELECT "id", ? FROM "users" WHERE "id" > ? AND 1 = 1 ON CONFLICT ("user_id") DO UPDATE SET "title" = EXCLUDED."title"`},
	} {
		db := testDB(c.dialect)
		query, args, err := InsertSelectSQL(db.Model[Post](), []string{"user_id", "title"},
			db.Model[User]().Select("id").SelectExpr(Expr("?", "copied")).Where(Gt("id", 1)),
			OnConflictUpdate([]string{"user_id"}, "title"))
		if err != nil {
			t.Fatal(err)
		}
		if query != c.want || len(args) != 2 || args[0] != "copied" {
			t.Errorf("%s:\ngot  %s %v\nwant %s", c.dialect.Name(), query, args, c.want)
		}
	}
}

// MySQL reads an upserting InsertSelect from a derived table, whose columns
// need distinct names, and an unnamed value is named by its text: two
// Expr("?") were both "?" (error 1060). Each value is named after the column
// it fills, replacing a name it had, and its arguments stay in order.
func TestInsertSelectNamesEachValueInMySQLsDerivedTable(t *testing.T) {
	db := testDB(MySQL())
	source := db.Model[User]().Select("id", "email_address AS address").
		SelectExpr(Expr("?", "a"), Expr("? AS stamped", 2), Expr("CAST(? AS CHAR)", 3).As("cast")).Where(Gt("id", 1))
	query, args, err := InsertSelectSQL(db.Model[User](), []string{"id", "email_address", "legacy_flag", "created_at", "note"},
		source, OnConflictDoNothing("id"))
	if err != nil {
		t.Fatal(err)
	}
	want := "SELECT * FROM (SELECT `id` AS `id`, `email_address` AS `email_address`, ? AS `legacy_flag`, ? AS `created_at`, " +
		"CAST(? AS CHAR) AS `note` FROM `users` WHERE `id` > ?) AS `orm_rows`"
	if !strings.Contains(query, want) {
		t.Fatalf("got  %s\nwant %s", query, want)
	}
	if fmt.Sprint(args) != "[a 2 3 1]" {
		t.Fatalf("args = %v, want [a 2 3 1]", args)
	}
}
