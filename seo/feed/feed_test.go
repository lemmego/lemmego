package feed

import (
	"encoding/xml"
	"errors"
	"strings"
	"testing"
	"time"

	"lemmego.org/app"
	"lemmego.org/apptest"
)

var (
	published = time.Date(2026, 12, 1, 9, 0, 0, 0, time.FixedZone("+06", 6*3600))
	edited    = time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
)

func changelog() Feed {
	return Feed{
		Title:       "Acme changelog",
		Link:        "https://feedback.acme.com/changelog",
		FeedURL:     "https://feedback.acme.com/changelog.atom",
		Description: "What changed in Acme",
		Language:    "en",
		Author:      Author{Name: "Acme"},
		Items: []Item{
			{
				Title:      "Dark mode",
				Link:       "https://feedback.acme.com/changelog/dark-mode",
				Published:  published,
				Updated:    edited,
				Summary:    "Dark mode is here.",
				Content:    "<p>Dark mode is <strong>here</strong>.</p>",
				Author:     Author{Name: "Ada", Email: "ada@acme.com"},
				Categories: []string{"New"},
			},
			{
				Title:     "Faster search",
				Link:      "https://feedback.acme.com/changelog/faster-search",
				ID:        "urn:acme:changelog:41",
				Published: published.Add(-24 * time.Hour),
				Content:   "<p>Search is twice as fast.</p>",
				Author:    Author{Name: "Grace"},
			},
		},
	}
}

// What a reader parses out of an RSS document.
type readRSS struct {
	XMLName xml.Name `xml:"rss"`
	Version string   `xml:"version,attr"`
	Channel struct {
		// Self comes first: encoding/xml gives an element to the first field
		// that matches it, and the plain "link" below matches atom:link too.
		Self struct {
			Href string `xml:"href,attr"`
			Rel  string `xml:"rel,attr"`
		} `xml:"http://www.w3.org/2005/Atom link"`
		Title string `xml:"title"`
		// Links holds <link> and, since encoding/xml matches a name in any
		// namespace, the atom:link beside it.
		Links         []string `xml:"link"`
		Description   string   `xml:"description"`
		LastBuildDate string   `xml:"lastBuildDate"`
		Items         []struct {
			Title string `xml:"title"`
			Link  string `xml:"link"`
			GUID  struct {
				Value       string `xml:",chardata"`
				IsPermaLink string `xml:"isPermaLink,attr"`
			} `xml:"guid"`
			PubDate     string   `xml:"pubDate"`
			Description string   `xml:"description"`
			Content     string   `xml:"http://purl.org/rss/1.0/modules/content/ encoded"`
			Author      string   `xml:"author"`
			Creator     string   `xml:"http://purl.org/dc/elements/1.1/ creator"`
			Categories  []string `xml:"category"`
		} `xml:"item"`
	} `xml:"channel"`
}

func TestRSSIsAValidRSS2Document(t *testing.T) {
	body, err := changelog().RSS()
	if err != nil {
		t.Fatal(err)
	}
	var doc readRSS
	if err := xml.Unmarshal(body, &doc); err != nil {
		t.Fatalf("the RSS does not parse: %v\n%s", err, body)
	}
	c := doc.Channel
	if doc.Version != "2.0" || c.Title != "Acme changelog" || len(c.Links) == 0 || c.Links[0] != "https://feedback.acme.com/changelog" ||
		c.Description != "What changed in Acme" || c.Self.Rel != "self" || c.Self.Href != "https://feedback.acme.com/changelog.atom" {
		t.Errorf("channel = %+v\n%s", c, body)
	}
	// The newest change in the feed, in RFC 1123 with a numeric zone.
	if c.LastBuildDate != "Wed, 02 Dec 2026 10:00:00 +0000" {
		t.Errorf("lastBuildDate = %q", c.LastBuildDate)
	}
	if len(c.Items) != 2 {
		t.Fatalf("%d items", len(c.Items))
	}
	first, second := c.Items[0], c.Items[1]
	if first.GUID.Value != first.Link || first.GUID.IsPermaLink != "true" ||
		first.PubDate != "Tue, 01 Dec 2026 03:00:00 +0000" || first.Description != "Dark mode is here." ||
		first.Content != "<p>Dark mode is <strong>here</strong>.</p>" || first.Author != "ada@acme.com (Ada)" ||
		len(first.Categories) != 1 || first.Categories[0] != "New" {
		t.Errorf("first item = %+v", first)
	}
	if second.GUID.Value != "urn:acme:changelog:41" || second.GUID.IsPermaLink != "false" ||
		second.Description != "<p>Search is twice as fast.</p>" || second.Creator != "Grace" || second.Author != "" {
		t.Errorf("second item = %+v", second)
	}
}

type readAtom struct {
	XMLName xml.Name `xml:"http://www.w3.org/2005/Atom feed"`
	ID      string   `xml:"id"`
	Title   string   `xml:"title"`
	Updated string   `xml:"updated"`
	Links   []struct {
		Href string `xml:"href,attr"`
		Rel  string `xml:"rel,attr"`
	} `xml:"link"`
	Author struct {
		Name string `xml:"name"`
	} `xml:"author"`
	Entries []struct {
		ID        string `xml:"id"`
		Title     string `xml:"title"`
		Updated   string `xml:"updated"`
		Published string `xml:"published"`
		Link      struct {
			Href string `xml:"href,attr"`
		} `xml:"link"`
		Summary struct {
			Type  string `xml:"type,attr"`
			Value string `xml:",chardata"`
		} `xml:"summary"`
		Content struct {
			Type  string `xml:"type,attr"`
			Value string `xml:",chardata"`
		} `xml:"content"`
		Author struct {
			Name string `xml:"name"`
		} `xml:"author"`
	} `xml:"entry"`
}

func TestAtomIsAValidAtomDocument(t *testing.T) {
	body, err := changelog().Atom()
	if err != nil {
		t.Fatal(err)
	}
	var doc readAtom
	if err := xml.Unmarshal(body, &doc); err != nil {
		t.Fatalf("the Atom does not parse: %v\n%s", err, body)
	}
	if doc.ID != "https://feedback.acme.com/changelog.atom" || doc.Title != "Acme changelog" ||
		doc.Updated != "2026-12-02T10:00:00Z" || doc.Author.Name != "Acme" {
		t.Errorf("feed = %+v\n%s", doc, body)
	}
	rels := map[string]string{}
	for _, l := range doc.Links {
		rels[l.Rel] = l.Href
	}
	if rels["self"] != "https://feedback.acme.com/changelog.atom" || rels["alternate"] != "https://feedback.acme.com/changelog" {
		t.Errorf("links = %v", doc.Links)
	}
	if len(doc.Entries) != 2 {
		t.Fatalf("%d entries", len(doc.Entries))
	}
	first, second := doc.Entries[0], doc.Entries[1]
	if first.ID != "https://feedback.acme.com/changelog/dark-mode" || first.Updated != "2026-12-02T10:00:00Z" ||
		first.Published != "2026-12-01T03:00:00Z" || first.Content.Type != "html" ||
		first.Content.Value != "<p>Dark mode is <strong>here</strong>.</p>" || first.Summary.Value != "Dark mode is here." ||
		first.Author.Name != "Ada" || first.Link.Href != "https://feedback.acme.com/changelog/dark-mode" {
		t.Errorf("first entry = %+v", first)
	}
	// Atom requires updated on every entry: Published stands in.
	if second.ID != "urn:acme:changelog:41" || second.Updated != "2026-11-30T03:00:00Z" {
		t.Errorf("second entry = %+v", second)
	}
}

// Markup in a title cannot become markup in the feed, HTML content stays one
// escaped text node, and a character XML cannot carry is replaced instead of
// making the whole document unreadable.
func TestFeedsEscapeTheirValues(t *testing.T) {
	f := changelog()
	f.Title = `Acme </title><script>alert(1)</script>`
	f.Items[0].Title = `"Quotes" & <b>tags</b>`
	f.Items[0].Content = `<p>]]></p><script>alert(2)</script>`
	f.Items[1].Title = "bell\x07 and \x00null"

	for name, render := range map[string]func(Feed) ([]byte, error){"rss": Feed.RSS, "atom": Feed.Atom} {
		body, err := render(f)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		text := string(body)
		if strings.Contains(text, "<script>") || strings.Contains(text, "<b>") || strings.Contains(text, "\x07") || strings.Contains(text, "\x00") {
			t.Errorf("%s: a value was written unescaped:\n%s", name, text)
		}
		// It still parses, and the values come back as they were given.
		if name == "rss" {
			var doc readRSS
			if err := xml.Unmarshal(body, &doc); err != nil {
				t.Fatalf("rss with hostile values does not parse: %v\n%s", err, body)
			}
			if doc.Channel.Title != f.Title || doc.Channel.Items[0].Title != f.Items[0].Title ||
				doc.Channel.Items[0].Content != f.Items[0].Content {
				t.Errorf("rss values changed: %+v", doc.Channel)
			}
		} else {
			var doc readAtom
			if err := xml.Unmarshal(body, &doc); err != nil {
				t.Fatalf("atom with hostile values does not parse: %v\n%s", err, body)
			}
			if doc.Title != f.Title || doc.Entries[0].Content.Value != f.Items[0].Content {
				t.Errorf("atom values changed: %+v", doc)
			}
		}
	}
}

func TestAFeedMissingWhatReadersRequireIsRefused(t *testing.T) {
	for name, f := range map[string]Feed{
		"no title":      {Link: "https://x.test"},
		"no link":       {Title: "x"},
		"untitled item": {Title: "x", Link: "https://x.test", Items: []Item{{Link: "https://x.test/1"}}},
		"unlinked item": {Title: "x", Link: "https://x.test", Items: []Item{{Title: "1"}}},
	} {
		if _, err := f.RSS(); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: RSS err = %v", name, err)
		}
		if _, err := f.Atom(); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: Atom err = %v", name, err)
		}
	}
	// An empty feed is a feed.
	if _, err := (Feed{Title: "x", Link: "https://x.test"}).Atom(); err != nil {
		t.Errorf("an empty feed was refused: %v", err)
	}
}

func TestTheHandlersServeTheirContentTypes(t *testing.T) {
	build := func(app.Context) (Feed, error) { return changelog(), nil }
	a := apptest.New(t, apptest.WithRoutes(func(a app.App) {
		a.Router().Get("/changelog.rss", RSS(build))
		a.Router().Get("/changelog.atom", Atom(build))
		a.Router().Get("/broken.atom", Atom(func(app.Context) (Feed, error) { return Feed{}, nil }))
	}))
	a.Get("/changelog.rss").Send().AssertStatus(200).
		AssertHeader("Content-Type", "application/rss+xml; charset=utf-8").
		AssertSee(`<rss version="2.0"`)
	a.Get("/changelog.atom").Send().AssertStatus(200).
		AssertHeader("Content-Type", "application/atom+xml; charset=utf-8").
		AssertSee(`<feed xmlns="http://www.w3.org/2005/Atom"`)
	a.Get("/broken.atom").Send().AssertStatus(500)
}
