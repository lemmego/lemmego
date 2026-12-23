package orm

import (
	"context"
	"testing"
)

// SELECT SUM(col) … GROUP BY answers one value per group, and Sum, Min and
// Max returned the first group's. They are taken over the groups the query
// keeps now; Avg, which has no single answer there, is refused. A Distinct
// query's Sum adds each distinct value once.
func TestAggregatesOfGroupedAndDistinctQueries(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	seedUsersWithPosts(t, db, 3, 2, 0) // posts 1-6, two each for users 1, 2 and 3

	grouped := db.Model[Post]().GroupBy("user_id")
	kept := grouped.Having(Gt("user_id", 1))
	for name, c := range map[string]struct {
		got  func() (int64, error)
		want int64
	}{
		"sum":               {func() (int64, error) { return grouped.Sum[int64](ctx, "id") }, 21},
		"sum, having":       {func() (int64, error) { return kept.Sum[int64](ctx, "id") }, 18},
		"max":               {func() (int64, error) { return grouped.Max[int64](ctx, "id") }, 6},
		"min, having":       {func() (int64, error) { return kept.Min[int64](ctx, "id") }, 3},
		"distinct sum":      {func() (int64, error) { return db.Model[Post]().Select("user_id").Distinct().Sum[int64](ctx, "user_id") }, 6},
		"distinct max":      {func() (int64, error) { return db.Model[Post]().Distinct().Max[int64](ctx, "user_id") }, 3},
		"plain sum":         {func() (int64, error) { return db.Model[Post]().Sum[int64](ctx, "user_id") }, 12},
		"distinct sum, gt1": {func() (int64, error) { return db.Model[Post]().Distinct().Where(Gt("user_id", 1)).Sum[int64](ctx, "user_id") }, 5},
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

	if _, err := grouped.Avg[float64](ctx, "id"); err == nil {
		t.Error("Avg of a grouped query answered rather than refusing")
	}
	avg, err := db.Model[Post]().Select("user_id").Distinct().Avg[float64](ctx, "user_id")
	if err != nil || avg != 2 {
		t.Errorf("distinct avg = %v, %v; want 2", avg, err)
	}
}
