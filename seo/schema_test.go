package seo

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// decodeLD reads the JSON back out of one rendered script element.
func decodeLD(t *testing.T, value any) map[string]any {
	t.Helper()
	script := string(JSONLD(value))
	const open = `<script type="application/ld+json">`
	if !strings.HasPrefix(script, open) || !strings.HasSuffix(script, "</script>") {
		t.Fatalf("not a script element: %s", script)
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSuffix(strings.TrimPrefix(script, open), "</script>")), &out); err != nil {
		t.Fatalf("the JSON-LD does not parse: %v\n%s", err, script)
	}
	return out
}

func TestBreadcrumbsAreABreadcrumbList(t *testing.T) {
	got := decodeLD(t, Breadcrumbs([]Crumb{
		{Name: "Help", URL: "https://help.acme.com/en"},
		{Name: "Billing", URL: "https://help.acme.com/en/billing"},
		{Name: "Refunds"},
	}))
	if got["@context"] != "https://schema.org" || got["@type"] != "BreadcrumbList" {
		t.Fatalf("got %v", got)
	}
	items, _ := got["itemListElement"].([]any)
	if len(items) != 3 {
		t.Fatalf("itemListElement = %v", got["itemListElement"])
	}
	for i, want := range []struct {
		name, item string
	}{{"Help", "https://help.acme.com/en"}, {"Billing", "https://help.acme.com/en/billing"}, {"Refunds", ""}} {
		item := items[i].(map[string]any)
		if item["@type"] != "ListItem" || item["position"] != float64(i+1) || item["name"] != want.name {
			t.Errorf("item %d = %v", i, item)
		}
		if url, has := item["item"]; (want.item == "" && has) || (want.item != "" && url != want.item) {
			t.Errorf("item %d's url = %v, want %q", i, url, want.item)
		}
	}
}

// A value in any builder cannot end the script element early.
func TestStructuredDataCannotBreakOutOfTheScriptElement(t *testing.T) {
	hostile := `</script><script>alert(1)</script><!--`
	for name, value := range map[string]any{
		"breadcrumbs":  Breadcrumbs([]Crumb{{Name: hostile}}),
		"organization": Organization{Name: hostile, Extra: map[string]any{"slogan": hostile}},
		"website":      WebSite{Name: hostile},
		"article":      Article{Headline: hostile, Authors: []Person{{Name: hostile}}},
		"posting":      DiscussionForumPosting{Headline: "x", Text: hostile, Comments: []Comment{{Text: hostile}}},
		"list":         ItemList{Items: []ListItem{{Name: hostile}}},
	} {
		script := string(JSONLD(value))
		body := strings.TrimSuffix(strings.TrimPrefix(script, `<script type="application/ld+json">`), "</script>")
		if strings.Contains(strings.ToLower(body), "</script") || strings.Contains(body, "<!--") || strings.Contains(body, "<script") {
			t.Errorf("%s: a value escaped the script element:\n%s", name, script)
		}
		if decoded := decodeLD(t, value); decoded["@context"] != "https://schema.org" {
			t.Errorf("%s: no @context: %v", name, decoded)
		}
	}
}

func TestTheBuildersWriteTheirSchemaOrgShape(t *testing.T) {
	published := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	org := &Organization{Name: "Acme", URL: "https://acme.com", Logo: "https://acme.com/logo.png", SameAs: []string{"https://x.com/acme"}}

	site := decodeLD(t, WebSite{Name: "Acme help", URL: "https://help.acme.com", SearchURL: "https://help.acme.com/search?q={search_term_string}", Publisher: org})
	action, _ := site["potentialAction"].(map[string]any)
	target, _ := action["target"].(map[string]any)
	if site["@type"] != "WebSite" || action["@type"] != "SearchAction" ||
		target["urlTemplate"] != "https://help.acme.com/search?q={search_term_string}" ||
		action["query-input"] != "required name=search_term_string" {
		t.Errorf("website = %v", site)
	}
	if publisher, _ := site["publisher"].(map[string]any); publisher["@type"] != "Organization" || publisher["logo"] != "https://acme.com/logo.png" {
		t.Errorf("publisher = %v", site["publisher"])
	}

	article := decodeLD(t, Article{
		Type: "TechArticle", Headline: "Refunds", URL: "https://help.acme.com/en/refunds",
		Images: []string{"https://help.acme.com/og.png"}, Published: published, Modified: published.Add(time.Hour),
		Authors: []Person{{Name: "Ada"}}, Publisher: org, InLanguage: "en",
	})
	if article["@type"] != "TechArticle" || article["datePublished"] != "2026-12-01T09:00:00Z" ||
		article["dateModified"] != "2026-12-01T10:00:00Z" || article["url"] != "https://help.acme.com/en/refunds" {
		t.Errorf("article = %v", article)
	}
	if page, _ := article["mainEntityOfPage"].(map[string]any); page["@id"] != "https://help.acme.com/en/refunds" {
		t.Errorf("mainEntityOfPage = %v", article["mainEntityOfPage"])
	}
	if authors, _ := article["author"].([]any); len(authors) != 1 || authors[0].(map[string]any)["@type"] != "Person" {
		t.Errorf("author = %v", article["author"])
	}
	if blog := decodeLD(t, Article{Type: "BlogPosting", Headline: "x"}); blog["@type"] != "BlogPosting" {
		t.Errorf("blog = %v", blog)
	}
	if plain := decodeLD(t, Article{Headline: "x"}); plain["@type"] != "Article" {
		t.Errorf("the default type = %v", plain["@type"])
	}

	post := decodeLD(t, DiscussionForumPosting{
		Headline: "Dark mode", Text: "Please add dark mode", URL: "https://acme.com/f/dark-mode",
		Author: Person{Name: "Grace"}, Published: published, UpvoteCount: 42,
		Comments: []Comment{{Text: "Yes please", Author: Person{Name: "Linus"}, Published: published}},
	})
	stat, _ := post["interactionStatistic"].(map[string]any)
	if post["@type"] != "DiscussionForumPosting" || post["commentCount"] != float64(1) ||
		stat["userInteractionCount"] != float64(42) || stat["interactionType"] != "https://schema.org/LikeAction" {
		t.Errorf("posting = %v", post)
	}
	if comments, _ := post["comment"].([]any); len(comments) != 1 || comments[0].(map[string]any)["@type"] != "Comment" {
		t.Errorf("comment = %v", post["comment"])
	}

	list := decodeLD(t, ItemList{Name: "Feedback", Items: []ListItem{
		{URL: "https://acme.com/f/a"}, {Name: "B", URL: "https://acme.com/f/b"},
	}})
	items, _ := list["itemListElement"].([]any)
	if list["@type"] != "ItemList" || len(items) != 2 || items[1].(map[string]any)["position"] != float64(2) || list["numberOfItems"] != float64(2) {
		t.Errorf("list = %v", list)
	}

	// Extra adds properties and cannot replace the type.
	extended := decodeLD(t, Organization{Name: "Acme", Extra: map[string]any{"@type": "Corporation", "foundingDate": "2020"}})
	if extended["@type"] != "Organization" || extended["foundingDate"] != "2020" {
		t.Errorf("extended = %v", extended)
	}
}
