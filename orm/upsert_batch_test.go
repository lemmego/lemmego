package orm

import (
	"context"
	"strings"
	"testing"
)

func TestUpsertBatch(t *testing.T) {
	db, ctx := openCompositeDB(t), context.Background()
	q := db.Model[Enrollment]()
	conflict := []string{"student_id", "course_id"}
	grade := map[string]SQLExpr{"grade": Inserted("grade")}

	if _, err := q.UpsertBatch(ctx, []*Enrollment{{1, 7, "A"}, {2, 7, "B"}}, conflict, grade); err != nil {
		t.Fatal(err)
	}
	// Student 1 twice in one batch: the last wins, in one statement.
	if _, err := q.UpsertBatch(ctx, []*Enrollment{{1, 7, "C"}, {1, 7, "D"}, {3, 7, "E"}}, conflict, grade); err != nil {
		t.Fatal(err)
	}
	if got := enrollmentGrades(t, db); got != "1:D,2:B,3:E" {
		t.Fatalf("after update: %s", got)
	}
	// No assignments: a conflicting row is left alone.
	if _, err := q.UpsertBatch(ctx, []*Enrollment{{2, 7, "Z"}, {4, 7, "F"}}, conflict, nil); err != nil {
		t.Fatal(err)
	}
	if got := enrollmentGrades(t, db); got != "1:D,2:B,3:E,4:F" {
		t.Fatalf("after do nothing: %s", got)
	}
	// An expression over the stored and the proposed value.
	if _, err := q.UpsertBatch(ctx, []*Enrollment{{4, 7, "+"}}, conflict,
		map[string]SQLExpr{"grade": Expr("grade || ?", "!")}); err != nil {
		t.Fatal(err)
	}
	if got := enrollmentGrades(t, db); got != "1:D,2:B,3:E,4:F!" {
		t.Fatalf("after expression: %s", got)
	}
}

func TestUpsertBatchSQLOnEachDialect(t *testing.T) {
	for _, c := range []struct {
		dialect Dialect
		want    string
	}{
		{Postgres(), ` ON CONFLICT ("student_id", "course_id") DO UPDATE SET "grade" = EXCLUDED."grade"`},
		{SQLite(), ` ON CONFLICT ("student_id", "course_id") DO UPDATE SET "grade" = EXCLUDED."grade"`},
		{MySQL(), " AS `orm_new` ON DUPLICATE KEY UPDATE `grade` = `orm_new`.`grade`"},
		{MariaDB(), " ON DUPLICATE KEY UPDATE `grade` = VALUES(`grade`)"},
	} {
		next := 3
		clause, _, err := testDB(c.dialect).Model[Enrollment]().batchConflictClause(
			[]string{"student_id", "course_id"}, map[string]SQLExpr{"grade": Inserted("grade")}, &next)
		if err != nil || clause != c.want {
			t.Errorf("%T:\ngot  %q %v\nwant %q", c.dialect, clause, err, c.want)
		}
	}
	if _, err := testDB(Postgres()).Model[Enrollment]().UpsertBatch(context.Background(),
		[]*Enrollment{{1, 1, "A"}}, []string{"student_id"}, map[string]SQLExpr{"grade": Inserted("grade; --")}); err == nil ||
		!strings.Contains(err.Error(), "identifier") {
		t.Errorf("a bad column in Inserted answered %v", err)
	}
}
