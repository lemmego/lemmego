package seo

import (
	"encoding/json"
	"time"
)

// The types in this file are small builders for the schema.org types most
// public pages need. They are not a model of schema.org: each carries the
// properties search engines read for that type, and Extra for anything else.
// For a type that is not here, pass a map to Meta.JSONLD as before.
//
// Each marshals to a complete JSON-LD object, @context included, and goes
// through the same escaping as any other Meta.JSONLD value:
//
//	seo.Share(c, seo.Meta{
//	    Title: article.Title,
//	    JSONLD: []any{
//	        seo.Breadcrumbs([]seo.Crumb{
//	            {Name: "Help", URL: seo.AbsoluteURL(c, "/help")},
//	            {Name: article.Topic, URL: seo.AbsoluteURL(c, "/help/"+article.TopicSlug)},
//	            {Name: article.Title},
//	        }),
//	        seo.Article{Type: "TechArticle", Headline: article.Title, …},
//	    },
//	})
//
// URLs are written as given. Make them absolute — AbsoluteURL resolves a
// path against the request's base — because a relative URL in structured
// data is resolved against nothing.

const schemaContext = "https://schema.org"

// Crumb is one step of a breadcrumb trail. The last one, the current page,
// may leave URL empty.
type Crumb struct {
	Name string
	URL  string
}

// BreadcrumbList is the trail from the site's root to a page, which search
// results show in place of the URL.
type BreadcrumbList struct {
	Crumbs []Crumb
}

// Breadcrumbs builds a BreadcrumbList, positions counted from 1.
func Breadcrumbs(crumbs []Crumb) BreadcrumbList {
	return BreadcrumbList{Crumbs: crumbs}
}

func (b BreadcrumbList) MarshalJSON() ([]byte, error) {
	items := make([]map[string]any, 0, len(b.Crumbs))
	for i, crumb := range b.Crumbs {
		item := map[string]any{"@type": "ListItem", "position": i + 1, "name": crumb.Name}
		if crumb.URL != "" {
			item["item"] = crumb.URL
		}
		items = append(items, item)
	}
	return marshalNode(map[string]any{"@type": "BreadcrumbList", "itemListElement": items}, nil)
}

// Organization is the business or project behind a site: its name, logo and
// profiles elsewhere (SameAs).
type Organization struct {
	Name   string
	URL    string
	Logo   string
	SameAs []string
	Extra  map[string]any
}

func (o Organization) node() map[string]any {
	n := map[string]any{"@type": "Organization"}
	set(n, "name", o.Name)
	set(n, "url", o.URL)
	set(n, "logo", o.Logo)
	if len(o.SameAs) > 0 {
		n["sameAs"] = o.SameAs
	}
	return merge(n, o.Extra)
}

func (o Organization) MarshalJSON() ([]byte, error) { return marshalNode(o.node(), nil) }

// Person is a person, as an author.
type Person struct {
	Name  string
	URL   string
	Image string
	Extra map[string]any
}

func (p Person) node() map[string]any {
	n := map[string]any{"@type": "Person"}
	set(n, "name", p.Name)
	set(n, "url", p.URL)
	set(n, "image", p.Image)
	return merge(n, p.Extra)
}

func (p Person) MarshalJSON() ([]byte, error) { return marshalNode(p.node(), nil) }

// WebSite is the site itself. SearchURL, when set, is the site's search page
// with {search_term_string} where the query goes —
// "https://example.com/search?q={search_term_string}" — and becomes the
// SearchAction that offers a search box for the site.
type WebSite struct {
	Name       string
	URL        string
	InLanguage string
	SearchURL  string
	Publisher  *Organization
	Extra      map[string]any
}

func (w WebSite) MarshalJSON() ([]byte, error) {
	n := map[string]any{"@type": "WebSite"}
	set(n, "name", w.Name)
	set(n, "url", w.URL)
	set(n, "inLanguage", w.InLanguage)
	if w.SearchURL != "" {
		n["potentialAction"] = map[string]any{
			"@type":       "SearchAction",
			"target":      map[string]any{"@type": "EntryPoint", "urlTemplate": w.SearchURL},
			"query-input": "required name=search_term_string",
		}
	}
	if w.Publisher != nil {
		n["publisher"] = w.Publisher.node()
	}
	return marshalNode(n, w.Extra)
}

// Article is an article. Type chooses the schema.org type: "Article" when
// empty, or "TechArticle" (documentation, a help article), "BlogPosting",
// "NewsArticle". URL is the article's canonical URL, written as both url and
// mainEntityOfPage.
type Article struct {
	Type        string
	Headline    string
	Description string
	URL         string
	Images      []string
	Published   time.Time
	Modified    time.Time
	Authors     []Person
	Publisher   *Organization
	Section     string
	Keywords    []string
	InLanguage  string
	Extra       map[string]any
}

func (a Article) MarshalJSON() ([]byte, error) {
	kind := a.Type
	if kind == "" {
		kind = "Article"
	}
	n := map[string]any{"@type": kind}
	set(n, "headline", a.Headline)
	set(n, "description", a.Description)
	if a.URL != "" {
		n["url"] = a.URL
		n["mainEntityOfPage"] = map[string]any{"@type": "WebPage", "@id": a.URL}
	}
	if len(a.Images) > 0 {
		n["image"] = a.Images
	}
	set(n, "datePublished", isoTime(a.Published))
	set(n, "dateModified", isoTime(a.Modified))
	if authors := people(a.Authors); len(authors) > 0 {
		n["author"] = authors
	}
	if a.Publisher != nil {
		n["publisher"] = a.Publisher.node()
	}
	set(n, "articleSection", a.Section)
	if len(a.Keywords) > 0 {
		n["keywords"] = a.Keywords
	}
	set(n, "inLanguage", a.InLanguage)
	return marshalNode(n, a.Extra)
}

// DiscussionForumPosting is a post somebody wrote in a forum or on a
// feedback board, with the replies to it. Text is the post itself as plain
// text; Comments are its replies, oldest first.
type DiscussionForumPosting struct {
	Headline     string
	Text         string
	URL          string
	Author       Person
	Published    time.Time
	Modified     time.Time
	CommentCount int
	// UpvoteCount is written as an interactionStatistic of LikeAction,
	// which is how schema.org counts votes.
	UpvoteCount int
	Comments    []Comment
	Extra       map[string]any
}

// Comment is one reply in a DiscussionForumPosting.
type Comment struct {
	Text      string
	URL       string
	Author    Person
	Published time.Time
}

func (d DiscussionForumPosting) MarshalJSON() ([]byte, error) {
	n := map[string]any{"@type": "DiscussionForumPosting"}
	set(n, "headline", d.Headline)
	set(n, "text", d.Text)
	set(n, "url", d.URL)
	if d.URL != "" {
		n["mainEntityOfPage"] = d.URL
	}
	if d.Author.Name != "" {
		n["author"] = d.Author.node()
	}
	set(n, "datePublished", isoTime(d.Published))
	set(n, "dateModified", isoTime(d.Modified))
	count := d.CommentCount
	if count < len(d.Comments) {
		count = len(d.Comments)
	}
	if count > 0 {
		n["commentCount"] = count
	}
	if d.UpvoteCount > 0 {
		n["interactionStatistic"] = map[string]any{
			"@type":                "InteractionCounter",
			"interactionType":      "https://schema.org/LikeAction",
			"userInteractionCount": d.UpvoteCount,
		}
	}
	if len(d.Comments) > 0 {
		comments := make([]map[string]any, 0, len(d.Comments))
		for _, comment := range d.Comments {
			c := map[string]any{"@type": "Comment"}
			set(c, "text", comment.Text)
			set(c, "url", comment.URL)
			if comment.Author.Name != "" {
				c["author"] = comment.Author.node()
			}
			set(c, "datePublished", isoTime(comment.Published))
			comments = append(comments, c)
		}
		n["comment"] = comments
	}
	return marshalNode(n, d.Extra)
}

// ItemList is an ordered list of things on one page: the posts on a board,
// the articles in a topic. Each ListItem names a URL, an Item (any value
// that marshals to a schema.org node, such as an Article), or both.
type ItemList struct {
	Name  string
	Items []ListItem
	Extra map[string]any
}

// ListItem is one entry of an ItemList.
type ListItem struct {
	Name string
	URL  string
	Item any
}

func (l ItemList) MarshalJSON() ([]byte, error) {
	items := make([]map[string]any, 0, len(l.Items))
	for i, it := range l.Items {
		item := map[string]any{"@type": "ListItem", "position": i + 1}
		set(item, "name", it.Name)
		set(item, "url", it.URL)
		if it.Item != nil {
			item["item"] = it.Item
		}
		items = append(items, item)
	}
	n := map[string]any{"@type": "ItemList", "itemListElement": items, "numberOfItems": len(items)}
	set(n, "name", l.Name)
	return marshalNode(n, l.Extra)
}

// marshalNode writes a top-level node with its @context. A nested value that
// marshals itself through one of these types carries a @context too, which
// JSON-LD allows.
func marshalNode(n map[string]any, extra map[string]any) ([]byte, error) {
	n = merge(n, extra)
	n["@context"] = schemaContext
	return json.Marshal(n)
}

// merge adds extra's properties to n without replacing the ones already set,
// so Extra can add a property and cannot quietly change the @type.
func merge(n, extra map[string]any) map[string]any {
	for k, v := range extra {
		if _, taken := n[k]; !taken {
			n[k] = v
		}
	}
	return n
}

func set(n map[string]any, key, value string) {
	if value != "" {
		n[key] = value
	}
}

func people(persons []Person) []map[string]any {
	out := make([]map[string]any, 0, len(persons))
	for _, p := range persons {
		if p.Name != "" {
			out = append(out, p.node())
		}
	}
	return out
}
