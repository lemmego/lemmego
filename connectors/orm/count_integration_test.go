package ormconnector

import (
	"context"
	"testing"

	"lemmego.org/orm"
)

// A grouped or Distinct query is counted as a derived table on the servers
// too: Count is the number of groups, or of distinct rows.
func TestIntegrationCountOfGroupedAndDistinctQueries(t *testing.T) {
	type statusRow struct{ Status string }
	for _, b := range backends {
		t.Run(b.name, func(t *testing.T) {
			ctx := context.Background()
			db := openLockBackend(t, b) // three queued jobs
			for n := 4; n <= 5; n++ {
				if _, err := db.Model[LockJob]().Create(ctx, &LockJob{Status: "done", N: n}); err != nil {
					t.Fatal(err)
				}
			}

			for name, c := range map[string]struct {
				query *orm.Query[LockJob]
				want  int64
			}{
				"group by":          {db.Model[LockJob]().GroupBy("status"), 2},
				"group by + having": {db.Model[LockJob]().GroupBy("status").Having(orm.RawPredicate("COUNT(*) > ?", 2)), 1},
				"distinct":          {db.Model[LockJob]().Select("status").Distinct(), 2},
				"plain":             {db.Model[LockJob](), 5},
			} {
				got, err := c.query.Count(ctx)
				if err != nil {
					t.Fatalf("%s: %v", name, err)
				}
				if got != c.want {
					t.Errorf("%s: Count = %d, want %d", name, got, c.want)
				}
			}

			page, err := db.Model[LockJob]().Select("status").GroupBy("status").OrderBy(orm.Asc("status")).
				As[statusRow]().Paginate(ctx, 1, 1)
			if err != nil {
				t.Fatal(err)
			}
			if page.Total != 2 || page.TotalPages != 2 || len(page.Items) != 1 || page.Items[0].Status != "done" {
				t.Fatalf("got %+v", page)
			}
		})
	}
}

// Sum, Min and Max of a grouped query are taken over the groups it keeps,
// Avg of one is refused, and a Distinct Sum adds each value once.
func TestIntegrationAggregatesOfGroupedAndDistinctQueries(t *testing.T) {
	for _, b := range backends {
		t.Run(b.name, func(t *testing.T) {
			ctx := context.Background()
			db := openLockBackend(t, b) // queued jobs with n 1, 2, 3
			for _, n := range []int{4, 5, 5} {
				if _, err := db.Model[LockJob]().Create(ctx, &LockJob{Status: "done", N: n}); err != nil {
					t.Fatal(err)
				}
			}
			grouped := db.Model[LockJob]().GroupBy("status")
			kept := grouped.Having(orm.RawPredicate("COUNT(*) > ?", 2)).Where(orm.Lt("n", 5))
			for name, c := range map[string]struct {
				got  func() (int64, error)
				want int64
			}{
				"sum":          {func() (int64, error) { return grouped.Sum[int64](ctx, "n") }, 20},
				"max":          {func() (int64, error) { return grouped.Max[int64](ctx, "n") }, 5},
				"min":          {func() (int64, error) { return grouped.Min[int64](ctx, "n") }, 1},
				"sum, having":  {func() (int64, error) { return kept.Sum[int64](ctx, "n") }, 6},
				"distinct sum": {func() (int64, error) { return db.Model[LockJob]().Select("n").Distinct().Sum[int64](ctx, "n") }, 15},
			} {
				got, err := c.got()
				if err != nil {
					t.Errorf("%s: %v", name, err)
					continue
				}
				if got != c.want {
					t.Errorf("%s = %d, want %d", name, got, c.want)
				}
			}
			if _, err := grouped.Avg[float64](ctx, "n"); err == nil {
				t.Error("Avg of a grouped query answered rather than refusing")
			}
		})
	}
}

func TestIntegrationSimplePaginate(t *testing.T) {
	for _, b := range backends {
		t.Run(b.name, func(t *testing.T) {
			ctx := context.Background()
			db := openLockBackend(t, b) // jobs 1-3
			first, err := db.Model[LockJob]().OrderBy(orm.Asc("id")).SimplePaginate(ctx, 1, 2)
			if err != nil || len(first.Items) != 2 || !first.HasNext() {
				t.Fatalf("page 1: %+v, %v", first, err)
			}
			second, err := db.Model[LockJob]().OrderBy(orm.Asc("id")).SimplePaginate(ctx, 2, 2)
			if err != nil || len(second.Items) != 1 || second.HasNext() || second.Items[0].ID != 3 {
				t.Fatalf("page 2: %+v, %v", second, err)
			}
		})
	}
}
