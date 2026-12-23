package ormconnector

import (
	"context"
	"testing"

	"lemmego.org/orm"
)

func TestIntegrationInsertSelect(t *testing.T) {
	for _, b := range backends {
		t.Run(b.name, func(t *testing.T) {
			ctx := context.Background()
			db := openLockBackend(t, b) // jobs 1-3, queued, n 1-3

			copied, err := orm.InsertSelect(ctx, db.Model[LockNote](), []string{"job_id", "body"},
				db.Model[LockJob]().Select("id", "status").Where(orm.Gte("n", 2)))
			if err != nil {
				t.Fatal(err)
			}
			if n, _ := copied.RowsAffected(); n != 2 {
				t.Fatalf("copied %d rows, want 2", n)
			}

			again := db.Model[LockJob]().Select("id", "n").SelectExpr(orm.Expr("'copy'"))
			columns := []string{"id", "n", "status"}
			if _, err := orm.InsertSelect(ctx, db.Model[LockJob](), columns, again); err == nil {
				t.Fatal("rows with existing keys were inserted")
			}
			if _, err := orm.InsertSelect(ctx, db.Model[LockJob](), columns, again, orm.OnConflictDoNothing("id")); err != nil {
				t.Fatal(err)
			}
			if n, _ := db.Model[LockJob]().Where(orm.Eq("status", "copy")).Count(ctx); n != 0 {
				t.Fatalf("do nothing changed %d rows", n)
			}
			if _, err := orm.InsertSelect(ctx, db.Model[LockJob](), columns, again, orm.OnConflictUpdate([]string{"id"}, "status")); err != nil {
				t.Fatal(err)
			}
			if n, _ := db.Model[LockJob]().Where(orm.Eq("status", "copy")).Count(ctx); n != 3 {
				t.Fatalf("update changed %d rows, want 3", n)
			}

			// Two bound values side by side, as the documentation selects a
			// timestamp: on MySQL the derived table named both "?".
			stamped := db.Model[LockJob]().Select("id").SelectExpr(orm.Expr("?", "stamped"), orm.Expr("?", 40))
			if _, err := orm.InsertSelect(ctx, db.Model[LockJob](), []string{"id", "status", "n"}, stamped,
				orm.OnConflictUpdate([]string{"id"}, "status", "n")); err != nil {
				t.Fatalf("two bound values: %v", err)
			}
			jobs, err := db.Model[LockJob]().OrderBy(orm.Asc("id")).All(ctx)
			if err != nil {
				t.Fatal(err)
			}
			for _, job := range jobs {
				if job.Status != "stamped" || job.N != 40 {
					t.Fatalf("after two bound values: %+v", jobs)
				}
			}
		})
	}
}
