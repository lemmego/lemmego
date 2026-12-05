package meili

import (
	"errors"
	"testing"

	"lemmego.org/search"
)

func TestSourceFilterValidatesAndRendersRequestFilters(t *testing.T) {
	source := Source{
		Index: "posts", Filter: []string{" status = published ", ""},
		Filterable: []string{"status", "rank", "owner"},
	}
	filter, err := source.filter(nil, []search.Filter{
		{Field: "rank", Op: search.OpGte, Values: []any{float32(1.5)}},
		{Field: "owner", Op: search.OpIn, Values: []any{"ada", []byte("grace")}},
		{Field: "owner", Op: search.OpNotIn, Values: []any{uint64(7)}},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := `(status = published) AND (rank >= 1.5) AND (owner IN ["ada", "grace"]) AND (owner NOT IN [7])`
	if filter != want {
		t.Fatalf("filter = %q, want %q", filter, want)
	}

	if _, err := source.filter(nil, []search.Filter{{Field: "bad field", Op: search.OpEq, Values: []any{"x"}}}); !errors.Is(err, search.ErrBadField) {
		t.Fatalf("invalid request filter error = %v, want ErrBadField", err)
	}
	if _, err := source.filter(nil, []search.Filter{{Field: "missing", Op: search.OpEq, Values: []any{"x"}}}); !errors.Is(err, search.ErrBadFilter) {
		t.Fatalf("undeclared filter attribute error = %v, want ErrBadFilter", err)
	}
	if _, err := source.filter(nil, []search.Filter{{Field: "owner", Op: search.OpEq, Values: []any{struct{}{}}}}); !errors.Is(err, search.ErrBadFilter) {
		t.Fatalf("unsupported filter value error = %v, want ErrBadFilter", err)
	}
}

func TestSourceViewerRulesAndMetadata(t *testing.T) {
	if (Source{Index: "posts"}).SourceName() != "posts" ||
		(Source{Index: "posts"}).SourceLabel() != "posts" ||
		(Source{Index: "posts", Label: "Articles"}).SourceLabel() != "Articles" {
		t.Fatal("source name or label did not use its configured fallback")
	}

	for _, tc := range []struct {
		name   string
		source Source
		viewer any
		want   string
	}{
		{"public only", Source{PublicAttribute: "published"}, "ignored", "(published = true)"},
		{"owner only", Source{OwnerAttribute: "owner"}, 42, "(owner = 42)"},
		{"owner and public", Source{OwnerAttribute: "owner", PublicAttribute: "published"}, "ada", `(published = true OR owner = "ada")`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.source.viewerClause(tc.viewer)
			if err != nil || got != tc.want {
				t.Fatalf("viewerClause() = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
	if _, err := (Source{OwnerAttribute: "owner"}).viewerClause(struct{}{}); !errors.Is(err, search.ErrBadViewer) {
		t.Fatalf("unsupported viewer error = %v, want ErrBadViewer", err)
	}
	visibility := (Source{Index: "posts", Filter: []string{"published = true"}, AtIndexTime: true}).Visibility()
	if visibility.Filter != "(published = true)" || !visibility.AtIndexTime {
		t.Fatalf("Visibility() = %#v", visibility)
	}
	if got := (Source{}).Visibility(); got.Filter != "" {
		t.Fatalf("empty visibility rule = %#v", got)
	}
}

func TestSourceRawHitKeepsOnlyUsableFormattedSnippetFields(t *testing.T) {
	source := Source{Title: "title", Subtitle: "subtitle", URL: "url", Snippet: []string{"first", "missing", "second"}}
	hit := source.rawHit(map[string]any{
		KeyAttribute: "17", "title": "A post", "subtitle": float64(2), "url": true,
		"_rankingScore": float64(0.92),
		"_formatted":    map[string]any{"first": "<em>one</em>", "second": "two", "missing": ""},
	})
	if hit.ID != 17 || hit.Key != "17" || hit.Title != "A post" || hit.Subtitle != "2" || hit.URL != "true" || hit.Rank != 0.92 || hit.Headline != "<em>one</em> … two" {
		t.Fatalf("rawHit() = %#v", hit)
	}
	if got := source.rawHit(map[string]any{KeyAttribute: "not-an-id", "_formatted": "unexpected"}); got.ID != 0 || got.Headline != "" {
		t.Fatalf("malformed hit = %#v", got)
	}
	if text(nil) != "" || text(map[string]int{"x": 1}) != "map[x:1]" {
		t.Fatal("text() did not handle nil and fallback values")
	}
}
