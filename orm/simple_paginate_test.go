package orm

import (
	"context"
	"encoding/json"
	"testing"
)

func TestSimplePaginateReadsOneRowMoreAndNoCount(t *testing.T) {
	db, ctx := openMilestone6DB(t), context.Background()
	seedArticles(t, db, 5)
	q := db.Model[Article]().OrderBy(Asc("id"))

	var first *SimplePage[Article]
	var err error
	queries := countQueries(func() { first, err = q.SimplePaginate(ctx, 1, 2) })
	if err != nil {
		t.Fatal(err)
	}
	if queries != 1 {
		t.Fatalf("ran %d queries, want one — no COUNT", queries)
	}
	if len(first.Items) != 2 || !first.HasNext() || first.HasPrev() || first.Items[0].Title != "article 0" {
		t.Fatalf("page 1: %+v", first)
	}
	last, err := q.SimplePaginate(ctx, 3, 2)
	if err != nil || len(last.Items) != 1 || last.HasNext() || !last.HasPrev() {
		t.Fatalf("page 3: %+v, %v", last, err)
	}
	exact, err := q.SimplePaginate(ctx, 1, 5)
	if err != nil || len(exact.Items) != 5 || exact.HasNext() {
		t.Fatalf("a page holding every row says there is more: %+v, %v", exact, err)
	}
}

// Page and SimplePage encode with snake_case keys, as an API answers.
func TestPagesEncodeWithSnakeCaseKeys(t *testing.T) {
	page, _ := json.Marshal(&Page[int]{Items: []int{1}, Page: 2, PerPage: 1, Total: 3, TotalPages: 3})
	if want := `{"items":[1],"page":2,"per_page":1,"total":3,"total_pages":3}`; string(page) != want {
		t.Errorf("Page: %s, want %s", page, want)
	}
	simple, _ := json.Marshal(&SimplePage[int]{Items: []int{1}, Page: 1, PerPage: 1, HasMore: true})
	if want := `{"items":[1],"page":1,"per_page":1,"has_more":true}`; string(simple) != want {
		t.Errorf("SimplePage: %s, want %s", simple, want)
	}
}
