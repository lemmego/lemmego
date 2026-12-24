package ormconnector

import (
	"context"
	"strings"
	"testing"

	"lemmego.org/orm"
)

// UpdateAll reads every column's old value on each server: MySQL assigns
// left to right, so its assignments are ordered to match, and a swap it
// cannot order is refused rather than run with a different result.
func TestIntegrationUpdateAllReadsTheOldRowOnEveryServer(t *testing.T) {
	for _, b := range backends {
		t.Run(b.name, func(t *testing.T) {
			ctx := context.Background()
			db := openLockBackend(t, b) // jobs 1-3: status queued, n 1-3

			// Sorted, "n" comes before "status"; "status" reads n.
			_, err := db.Model[LockJob]().Where(orm.Eq("id", 2)).UpdateAll(ctx, map[string]any{
				"n":      orm.Expr("n + ?", 40),
				"status": orm.Expr("CASE WHEN n = ? THEN 'old' ELSE 'new' END", 2),
			})
			if err != nil {
				t.Fatal(err)
			}
			job, err := db.Model[LockJob]().Find(ctx, 2)
			if err != nil {
				t.Fatal(err)
			}
			if job.N != 42 || job.Status != "old" {
				t.Fatalf("got n %d, status %q; want 42 and old, the n before the statement", job.N, job.Status)
			}

			// Typed, in the other order: the same answer.
			n := orm.NewField[LockJob, int]("n")
			status := orm.NewField[LockJob, string]("status")
			if _, err := db.Model[LockJob]().Where(orm.Eq("id", 3)).UpdateSet(ctx,
				status.SetExpr(orm.Expr("CASE WHEN n = ? THEN 'old' ELSE 'new' END", 3)), n.SetExpr(orm.Expr("n * ?", 10))); err != nil {
				t.Fatal(err)
			}
			if job, err := db.Model[LockJob]().Find(ctx, 3); err != nil || job.N != 30 || job.Status != "old" {
				t.Fatalf("UpdateSet: %+v, %v; want n 30 and old", job, err)
			}

			// A swap: n and id read each other.
			_, err = db.Model[LockJob]().Where(orm.Eq("id", 1)).UpdateAll(ctx, map[string]any{
				"n": orm.Expr("id + 100"), "id": orm.Expr("n + 100"),
			})
			switch b.family() {
			case "mysql":
				if err == nil || !strings.Contains(err.Error(), "left to right") {
					t.Fatalf("a swap on MySQL = %v, want the refusal", err)
				}
			default:
				if err != nil {
					t.Fatal(err)
				}
				if job, err := db.Model[LockJob]().Find(ctx, 101); err != nil || job.N != 101 {
					t.Fatalf("after the swap: %+v, %v; want id 101 with n 101", job, err)
				}
			}
		})
	}
}
