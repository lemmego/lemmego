package ormconnector

import (
	"context"
	"testing"

	"lemmego.org/orm"
)

// A comparison's right-hand side can be a scalar subquery, in a read, a
// join and a bulk write of the table the subquery reads (MySQL's error 1093
// case), on each server.
func TestIntegrationComparingToASubquery(t *testing.T) {
	for _, b := range backends {
		t.Run(b.name, func(t *testing.T) {
			ctx := context.Background()
			db := openLockBackend(t, b) // jobs 1-3, n 1-3; a note on job 1
			for n := 4; n <= 6; n++ {
				if _, err := db.Model[LockJob]().Create(ctx, &LockJob{Status: "late", N: n}); err != nil {
					t.Fatal(err)
				}
			}
			highestQueued := orm.Sub(db.Model[LockJob]().SelectExpr(orm.Expr("MAX(n)")).Where(orm.Eq("status", "queued")))

			jobs, err := db.Model[LockJob]().Where(orm.Ne("status", "gone"), orm.Gt("n", highestQueued)).
				OrderBy(orm.Asc("n")).Limit(2).All(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if len(jobs) != 2 || jobs[0].N != 4 || jobs[1].N != 5 {
				t.Fatalf("after the highest queued: %+v", jobs)
			}

			// A join on a column equal to a subquery.
			noted, err := db.Model[LockJob]().
				JoinTable("orm_lock_notes", orm.And(orm.ColEq("orm_lock_notes.job_id", "orm_lock_jobs.id"),
					orm.Eq("orm_lock_notes.id", orm.Sub(db.Model[LockNote]().SelectExpr(orm.Expr("MIN(id)")).Where(orm.Ne("body", "x")))))).
				Where(orm.Gte("orm_lock_jobs.n", 1)).All(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if len(noted) != 1 || noted[0].ID != 1 {
				t.Fatalf("joined: %+v", noted)
			}

			// A bulk write compared to a subquery of its own table.
			if _, err := db.Model[LockJob]().Where(orm.Eq("n", orm.Sub(db.Model[LockJob]().SelectExpr(orm.Expr("MAX(n)"))))).
				UpdateAll(ctx, map[string]any{"status": "top"}); err != nil {
				t.Fatal(err)
			}
			if _, err := db.Model[LockJob]().Where(orm.Lt("n", orm.Sub(db.Model[LockJob]().SelectExpr(orm.Expr("MIN(n) + ?", 2))))).
				DeleteAll(ctx); err != nil {
				t.Fatal(err)
			}
			left, err := db.Model[LockJob]().OrderBy(orm.Asc("n")).All(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if len(left) != 4 || left[0].N != 3 || left[3].Status != "top" {
				t.Fatalf("left %+v, want n 3-6 with 6 on top", left)
			}
		})
	}
}
