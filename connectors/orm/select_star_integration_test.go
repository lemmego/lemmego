package ormconnector

import (
	"context"
	"errors"
	"testing"

	"lemmego.org/orm"
)

type jobWithNote struct {
	ID     int
	Status string
	N      int
	Body   string
}

// Select("*") and Select("table.*") read every column, and a table's star is
// quoted as each database quotes a name; anything else beside a star is
// still refused.
func TestIntegrationSelectStar(t *testing.T) {
	for _, b := range backends {
		t.Run(b.name, func(t *testing.T) {
			ctx := context.Background()
			db := openLockBackend(t, b) // jobs 1-3, one note on job 1
			all, err := db.Model[LockJob]().Select("*").OrderBy(orm.Asc("id")).All(ctx)
			if err != nil || len(all) != 3 || all[2] != (LockJob{ID: 3, Status: "queued", N: 3}) {
				t.Fatalf("Select(*): %+v, %v", all, err)
			}
			joined, err := db.Model[LockJob]().Select("orm_lock_jobs.*", "orm_lock_notes.body").
				Join[LockNote](orm.ColEq("orm_lock_notes.job_id", "orm_lock_jobs.id")).
				As[jobWithNote]().All(ctx)
			if err != nil || len(joined) != 1 || joined[0] != (jobWithNote{ID: 1, Status: "queued", N: 1, Body: "first"}) {
				t.Fatalf("Select(orm_lock_jobs.*, orm_lock_notes.body): %+v, %v", joined, err)
			}
			aliased, err := db.Model[LockJob]().Alias("f").Select("f.*").
				JoinAs[LockJob]("later", orm.ColLt("f.id", "later.id")).
				Where(orm.Eq("later.id", 3)).OrderBy(orm.Asc("f.id")).All(ctx)
			if err != nil || len(aliased) != 2 || aliased[0].ID != 1 || aliased[1].ID != 2 {
				t.Fatalf("Select(f.*): %+v, %v", aliased, err)
			}

			jobs := db.Model[LockJob]()
			for name, err := range map[string]error{
				"Select star and more":   firstError(jobs.Select("*; DROP TABLE orm_lock_jobs").All(ctx)),
				"Select table star list": firstError(jobs.Select("orm_lock_jobs.* , 1").All(ctx)),
				"Asc":                    firstError(jobs.OrderBy(orm.Asc("*")).All(ctx)),
			} {
				if !errors.Is(err, orm.ErrInvalidIdentifier) {
					t.Errorf("%s: got %v, want ErrInvalidIdentifier", name, err)
				}
			}
			if n, err := jobs.Count(ctx); err != nil || n != 3 {
				t.Fatalf("jobs = %d, %v", n, err)
			}
		})
	}
}

func firstError[V any](_ V, err error) error { return err }
