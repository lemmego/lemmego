package ormconnector

import (
	"context"
	"testing"

	"lemmego.org/orm"
)

// A Limit on UpdateAll and DeleteAll is applied on the servers, natively on
// MySQL and through the primary key on PostgreSQL.
func TestIntegrationLimitedMutations(t *testing.T) {
	for _, b := range backends {
		t.Run(b.name, func(t *testing.T) {
			ctx := context.Background()
			seed := func(t *testing.T) *orm.DB {
				db := openLockBackend(t, b) // jobs 1, 2, 3
				for n := 4; n <= 7; n++ {
					if _, err := db.Model[LockJob]().Create(ctx, &LockJob{Status: "queued", N: n}); err != nil {
						t.Fatal(err)
					}
				}
				return db
			}
			ids := func(t *testing.T, db *orm.DB, status string) []int {
				t.Helper()
				jobs, err := db.Model[LockJob]().Where(orm.Eq("status", status)).OrderBy(orm.Asc("id")).All(ctx)
				if err != nil {
					t.Fatal(err)
				}
				return lockJobIDs(jobs)
			}

			t.Run("DeleteAllDeletesTheFirstNInOrder", func(t *testing.T) {
				db := seed(t)
				result, err := db.Model[LockJob]().Where(orm.Eq("status", "queued")).OrderBy(orm.Desc("n")).Limit(3).DeleteAll(ctx)
				if err != nil {
					t.Fatal(err)
				}
				if n, _ := result.RowsAffected(); n != 3 {
					t.Fatalf("deleted %d, want 3", n)
				}
				if got := ids(t, db, "queued"); len(got) != 4 || got[3] != 4 {
					t.Fatalf("left %v, want [1 2 3 4]", got)
				}
			})

			t.Run("UpdateAllUpdatesTheFirstNInOrder", func(t *testing.T) {
				db := seed(t)
				_, err := db.Model[LockJob]().Where(orm.Eq("status", "queued")).OrderBy(orm.Asc("n")).Limit(2).
					UpdateAll(ctx, map[string]any{"status": "claimed"})
				if err != nil {
					t.Fatal(err)
				}
				if got := ids(t, db, "claimed"); len(got) != 2 || got[0] != 1 || got[1] != 2 {
					t.Fatalf("claimed %v, want [1 2]", got)
				}
			})

			t.Run("DeleteInBatches", func(t *testing.T) {
				db := seed(t)
				deleted, err := db.Model[LockJob]().Where(orm.Gte("n", 3)).OrderBy(orm.Asc("id")).DeleteInBatches(ctx, 2)
				if err != nil {
					t.Fatal(err)
				}
				if deleted != 5 {
					t.Fatalf("deleted %d, want 5", deleted)
				}
				if got := ids(t, db, "queued"); len(got) != 2 {
					t.Fatalf("left %v, want [1 2]", got)
				}
			})

			t.Run("AnAtomicIncrement", func(t *testing.T) {
				db := seed(t)
				_, err := db.Model[LockJob]().Where(orm.Eq("id", 2)).
					UpdateAll(ctx, map[string]any{"n": orm.Expr("n + ?", 40)})
				if err != nil {
					t.Fatal(err)
				}
				job, err := db.Model[LockJob]().Find(ctx, 2)
				if err != nil || job.N != 42 {
					t.Fatalf("n = %v, %v; want 42", job, err)
				}
			})

			t.Run("AJoinIsRefused", func(t *testing.T) {
				db := seed(t)
				_, err := db.Model[LockJob]().Join[LockNote](orm.ColEq("orm_lock_notes.job_id", "orm_lock_jobs.id")).
					Where(orm.Eq("orm_lock_jobs.status", "queued")).DeleteAll(ctx)
				if err == nil {
					t.Fatal("a joined DeleteAll ran")
				}
				if got := ids(t, db, "queued"); len(got) != 7 {
					t.Fatalf("left %v, want all 7", got)
				}
			})
		})
	}
}
