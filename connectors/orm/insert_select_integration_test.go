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
		})
	}
}
