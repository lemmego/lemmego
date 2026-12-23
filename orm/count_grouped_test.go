package orm

import (
	"context"
	"testing"
)

type postAuthor struct {
	UserID int
}

// COUNT(*) beside GROUP BY counts each group's rows, and Count read the
// first group's; SELECT DISTINCT COUNT(*) counts every row. Both are counted
// as a derived table now.
func TestCountOfAGroupedOrDistinctQueryCountsItsRows(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	seedUsersWithPosts(t, db, 3, 2, 0) // three users, two posts each

	for name, c := range map[string]struct {
		query *Query[Post]
		want  int64
	}{
		"group by":          {db.Model[Post]().GroupBy("user_id"), 3},
		"group by + having": {db.Model[Post]().GroupBy("user_id").Having(RawPredicate("COUNT(*) > ?", 1)), 3},
		"having none":       {db.Model[Post]().GroupBy("user_id").Having(RawPredicate("COUNT(*) > ?", 2)), 0},
		"distinct":          {db.Model[Post]().Select("user_id").Distinct(), 3},
		"distinct filtered": {db.Model[Post]().Select("user_id").Distinct().Where(Gt("user_id", 1)), 2},
		"plain":             {db.Model[Post](), 6},
	} {
		got, err := c.query.Count(ctx)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got != c.want {
			t.Errorf("%s: Count = %d, want %d", name, got, c.want)
		}
	}
}

func TestPaginateOfAGroupedQueryTotalsItsGroups(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	seedUsersWithPosts(t, db, 3, 2, 0)

	page, err := db.Model[Post]().Select("user_id").GroupBy("user_id").OrderBy(Asc("user_id")).
		As[postAuthor]().Paginate(ctx, 1, 2)
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 3 || page.TotalPages != 2 || len(page.Items) != 2 || !page.HasNext() {
		t.Fatalf("got total %d, %d pages, %d items; want 3, 2, 2", page.Total, page.TotalPages, len(page.Items))
	}

	distinct, err := db.Model[Post]().Select("user_id").Distinct().As[postAuthor]().Paginate(ctx, 2, 2)
	if err != nil {
		t.Fatal(err)
	}
	if distinct.Total != 3 || len(distinct.Items) != 1 {
		t.Fatalf("distinct: total %d with %d items on page 2; want 3 and 1", distinct.Total, len(distinct.Items))
	}
}
