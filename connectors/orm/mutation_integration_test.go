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

			t.Run("TypedAssignments", func(t *testing.T) {
				db := seed(t)
				status := orm.NewField[LockJob, string]("status")
				n := orm.NewField[LockJob, int]("n")
				if _, err := db.Model[LockJob]().Where(n.Gte(6)).
					UpdateSet(ctx, status.Set("late"), n.SetExpr(orm.Expr("n * ?", 10))); err != nil {
					t.Fatal(err)
				}
				if got := ids(t, db, "late"); len(got) != 2 || got[0] != 6 {
					t.Fatalf("late jobs %v, want [6 7]", got)
				}
				if job, err := db.Model[LockJob]().Find(ctx, 7); err != nil || job.N != 70 {
					t.Fatalf("job 7: %+v, %v", job, err)
				}
			})

			t.Run("JoinedWrites", func(t *testing.T) {
				db := seed(t) // jobs 1-7; a note "first" on job 1
				if _, err := db.Model[LockNote]().Create(ctx, &LockNote{JobID: 2, Body: "second"}); err != nil {
					t.Fatal(err)
				}
				joined := func() *orm.Query[LockJob] {
					return db.Model[LockJob]().Join[LockNote](orm.ColEq("orm_lock_notes.job_id", "orm_lock_jobs.id"))
				}
				if _, err := joined().Where(orm.Eq("orm_lock_notes.body", "first")).
					UpdateAll(ctx, map[string]any{"status": orm.Expr("orm_lock_notes.body")}); err != nil {
					t.Fatal(err)
				}
				if got := ids(t, db, "first"); len(got) != 1 || got[0] != 1 {
					t.Fatalf("updated %v, want [1]", got)
				}
				if _, err := joined().Where(orm.Eq("orm_lock_notes.body", "second")).DeleteAll(ctx); err != nil {
					t.Fatal(err)
				}
				if got := ids(t, db, "queued"); len(got) != 5 || got[0] != 3 {
					t.Fatalf("left %v, want [3 4 5 6 7]", got)
				}

				limited := joined().Where(orm.Gte("orm_lock_jobs.id", 1)).OrderBy(orm.Asc("orm_lock_jobs.id")).Limit(1)
				_, err := limited.DeleteAll(ctx)
				outer := db.Model[LockJob]().LeftJoin[LockNote](orm.ColEq("orm_lock_notes.job_id", "orm_lock_jobs.id")).
					Where(orm.IsNull("orm_lock_notes.id"), orm.Gte("orm_lock_jobs.n", 6))
				_, outerErr := outer.DeleteAll(ctx)
				switch b.family() {
				case "mysql":
					// No ORDER BY or LIMIT on a multi-table delete; a LEFT JOIN is fine.
					if err == nil {
						t.Error("MySQL limited a joined delete")
					}
					if outerErr != nil {
						t.Fatalf("LEFT JOIN delete: %v", outerErr)
					}
					if got := ids(t, db, "queued"); len(got) != 3 {
						t.Errorf("left %v, want [3 4 5]", got)
					}
				case "postgres":
					// A limit through the key; a LEFT JOIN cannot be USING.
					if err != nil {
						t.Fatalf("limited joined delete: %v", err)
					}
					if got := ids(t, db, "first"); len(got) != 0 {
						t.Errorf("job 1 is still there: %v", got)
					}
					if outerErr == nil {
						t.Error("PostgreSQL ran a LEFT JOIN delete")
					}
				}
			})
		})
	}
}
