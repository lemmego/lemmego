package ormconnector

import (
	"context"
	"testing"

	"lemmego.org/orm"
)

// RawOrdering's arguments are bound on each server, numbered after the
// WHERE's and before the LIMIT's — the order PostgreSQL's $N must follow —
// in a page, a subquery and a limited delete.
func TestIntegrationRawOrderingArguments(t *testing.T) {
	for _, b := range backends {
		t.Run(b.name, func(t *testing.T) {
			ctx := context.Background()
			db := openLockBackend(t, b) // jobs 1, 2, 3 (queued); a note on job 1
			for n := 4; n <= 6; n++ {
				if _, err := db.Model[LockJob]().Create(ctx, &LockJob{Status: "late", N: n}); err != nil {
					t.Fatal(err)
				}
			}
			ns := func(jobs []LockJob) []int {
				out := make([]int, len(jobs))
				for i, job := range jobs {
					out[i] = job.N
				}
				return out
			}
			pinned := orm.RawOrdering("CASE WHEN n = ? THEN 0 WHEN status = ? THEN 1 ELSE 2 END", 5, "queued")

			// WHERE arguments, ORDER BY arguments and a LIMIT, together.
			jobs, err := db.Model[LockJob]().Where(orm.Gte("n", 2), orm.Ne("status", "gone")).
				OrderBy(pinned, orm.Desc("n")).Limit(3).All(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if got := ns(jobs); len(got) != 3 || got[0] != 5 || got[1] != 3 || got[2] != 2 {
				t.Fatalf("ordered %v, want [5 3 2]", got)
			}

			page, err := db.Model[LockJob]().Where(orm.Gte("n", 2)).OrderBy(pinned, orm.Desc("n")).Paginate(ctx, 2, 2)
			if err != nil {
				t.Fatal(err)
			}
			if got := ns(page.Items); page.Total != 5 || len(got) != 2 || got[0] != 2 || got[1] != 6 {
				t.Fatalf("page 2: %v of %d, want [2 6] of 5", got, page.Total)
			}

			// A limited subquery ordered by an argument, inside a query with
			// arguments of its own on either side of it.
			first := db.Model[LockJob]().Select("id").Where(orm.Gte("n", 1)).
				OrderBy(orm.RawOrdering("(status = ?) DESC", "late"), orm.Asc("n")).Limit(2)
			jobs, err = db.Model[LockJob]().Where(orm.Ne("status", "gone"), orm.InQuery("id", first)).
				OrderBy(orm.RawOrdering("(n = ?) DESC", 5), orm.Asc("n")).Limit(5).All(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if got := ns(jobs); len(got) != 2 || got[0] != 5 || got[1] != 4 {
				t.Fatalf("from the subquery %v, want [5 4]", got)
			}

			// A limited delete: the first in the ordering, and no other.
			if _, err := db.Model[LockJob]().Where(orm.Gte("n", 1)).
				OrderBy(orm.RawOrdering("(n = ?) DESC", 3)).Limit(1).DeleteAll(ctx); err != nil {
				t.Fatal(err)
			}
			left, err := db.Model[LockJob]().OrderBy(orm.Asc("n")).All(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if got := ns(left); len(got) != 5 || got[2] != 4 {
				t.Fatalf("left %v, want [1 2 4 5 6]", got)
			}
		})
	}
}
