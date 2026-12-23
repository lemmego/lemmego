package ormconnector

import (
	"context"
	"testing"

	"lemmego.org/orm"
)

type jobNoteCount struct {
	ID    int
	Notes int
}

type statusTotal struct {
	Status string
	Total  int
}

// Subqueries on the servers, including the two MySQL refuses unless the
// subquery is read from a derived table: a LIMIT under IN (error 1235) and
// a subquery of the table being changed (error 1093).
func TestIntegrationSubqueries(t *testing.T) {
	for _, b := range backends {
		t.Run(b.name, func(t *testing.T) {
			ctx := context.Background()
			db := openLockBackend(t, b) // jobs 1-3 queued, a note on job 1
			if _, err := db.Model[LockNote]().Create(ctx, &LockNote{JobID: 1, Body: "second"}); err != nil {
				t.Fatal(err)
			}
			if _, err := db.Model[LockNote]().Create(ctx, &LockNote{JobID: 2, Body: "third"}); err != nil {
				t.Fatal(err)
			}

			noted := db.Model[LockNote]().Select("job_id")
			if got := jobIDs(t, db.Model[LockJob]().Where(orm.InQuery("id", noted))); got != "1,2" {
				t.Errorf("InQuery: %s", got)
			}
			if got := jobIDs(t, db.Model[LockJob]().Where(orm.NotInQuery("id", noted))); got != "3" {
				t.Errorf("NotInQuery: %s", got)
			}
			latest := db.Model[LockNote]().Select("job_id").OrderBy(orm.Desc("id")).Limit(1)
			if got := jobIDs(t, db.Model[LockJob]().Where(orm.InQuery("id", latest))); got != "2" {
				t.Errorf("InQuery with a limit: %s", got)
			}
			theirs := db.Model[LockNote]().Where(orm.ColEq("orm_lock_notes.job_id", "orm_lock_jobs.id"))
			if got := jobIDs(t, db.Model[LockJob]().Where(orm.ExistsQuery(theirs))); got != "1,2" {
				t.Errorf("ExistsQuery: %s", got)
			}

			count := db.Model[LockNote]().SelectExpr(orm.Expr("COUNT(*)")).Where(orm.ColEq("orm_lock_notes.job_id", "orm_lock_jobs.id"))
			counted, err := db.Model[LockJob]().Select("id").SelectExpr(orm.Sub(count).As("notes")).
				OrderBy(orm.Asc("id")).As[jobNoteCount]().All(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if len(counted) != 3 || counted[0].Notes != 2 || counted[1].Notes != 1 || counted[2].Notes != 0 {
				t.Errorf("Sub in a projection: %+v", counted)
			}

			totals := db.Model[LockJob]().Select("status").SelectExpr(orm.Expr("SUM(n) AS total")).GroupBy("status")
			rows, err := db.Model[statusTotal]().FromSub("totals", totals).Where(orm.Gt("total", 1)).All(ctx)
			if err != nil || len(rows) != 1 || rows[0].Total != 6 {
				t.Errorf("FromSub: %+v, %v", rows, err)
			}

			// The table being changed, read in a subquery.
			highest := db.Model[LockJob]().SelectExpr(orm.Expr("MAX(n)"))
			if _, err := db.Model[LockJob]().Where(orm.Eq("id", 1)).UpdateAll(ctx, map[string]any{"n": orm.Sub(highest)}); err != nil {
				t.Fatalf("UpdateAll from a subquery of its own table: %v", err)
			}
			if job, err := db.Model[LockJob]().Find(ctx, 1); err != nil || job.N != 3 {
				t.Errorf("job 1 n = %v, %v; want 3", job, err)
			}
			unnoted := db.Model[LockJob]().Select("id").Where(orm.NotInQuery("id", noted))
			if _, err := db.Model[LockJob]().Where(orm.InQuery("id", unnoted)).DeleteAll(ctx); err != nil {
				t.Fatalf("DeleteAll by a subquery of its own table: %v", err)
			}
			if got := jobIDs(t, db.Model[LockJob]()); got != "1,2" {
				t.Errorf("left %s", got)
			}
		})
	}
}

func jobIDs(t *testing.T, q *orm.Query[LockJob]) string {
	t.Helper()
	jobs, err := q.OrderBy(orm.Asc("id")).All(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	out := ""
	for i, job := range jobs {
		if i > 0 {
			out += ","
		}
		out += string(rune('0' + job.ID))
	}
	return out
}
