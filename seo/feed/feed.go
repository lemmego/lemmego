// Package feed writes RSS 2.0 and Atom 1.0 feeds from one description of a
// feed, so a changelog or a blog can offer both without writing either by
// hand.
//
//	r.Get("/changelog.atom", feed.Atom(func(c app.Context) (feed.Feed, error) {
//	    entries, err := changelog.Latest(c.RequestContext(), 50)
//	    if err != nil {
//	        return feed.Feed{}, err
//	    }
//	    f := feed.Feed{
//	        Title:   "Acme changelog",
//	        Link:    seo.AbsoluteURL(c, "/changelog"),
//	        FeedURL: seo.AbsoluteURL(c, "/changelog.atom"),
//	    }
//	    for _, e := range entries {
//	        f.Items = append(f.Items, feed.Item{
//	            Title: e.Title, Link: seo.AbsoluteURL(c, "/changelog/"+e.Slug),
//	            Published: e.PublishedAt, Updated: e.UpdatedAt, Content: e.HTML,
//	        })
//	    }
//	    return f, nil
//	}))
//
// Every value is escaped by encoding/xml, Content and Summary included: they
// are HTML, and a feed carries HTML as escaped text, which every reader
// unescapes and renders. Characters XML cannot carry at all are replaced
// rather than written, so one bad title cannot make the whole feed invalid.
//
// Links should be absolute. A relative link in a feed is resolved against
// whatever the reader decides, which is usually wrong.
package feed

import (
	"bytes"
	"encoding/xml"
	"errors"
	"time"

	"lemmego.org/app"
)

// The content types the handlers answer with.
const (
	RSSContentType  = "application/rss+xml; charset=utf-8"
	AtomContentType = "application/atom+xml; charset=utf-8"
)

// Feed is one feed: its own details and its items, newest first.
type Feed struct {
	// Title is required.
	Title string
	// Link is the page the feed is about — the changelog, the blog —
	// and is required.
	Link string
	// FeedURL is the feed's own URL. Atom readers use it to tell feeds
	// apart and RSS readers to find the feed again; set it.
	FeedURL     string
	Description string
	// ID identifies the feed for Atom; FeedURL, then Link, when empty.
	ID       string
	Language string
	Author   Author
	// Updated is when anything in the feed last changed; the newest item's
	// time when it is zero, and the Unix epoch for an empty feed with
	// neither, since Atom requires one.
	Updated time.Time
	Items   []Item
}

// Item is one entry.
type Item struct {
	// Title is required.
	Title string
	// Link is the entry's own page.
	Link string
	// ID identifies the entry and must never change, or every reader shows
	// it again as new; Link when empty.
	ID        string
	Published time.Time
	// Updated is when the entry last changed; Published when zero.
	Updated time.Time
	// Summary is a short plain-text or HTML excerpt; Content is the whole
	// entry as HTML. Set either or both.
	Summary    string
	Content    string
	Author     Author
	Categories []string
}

// Author is a person or an organisation.
type Author struct {
	Name  string
	Email string
	URL   string
}

// ErrInvalid is returned for a feed missing what every reader requires: a
// title and a link for the feed, and a title and a link or an ID for each
// item.
var ErrInvalid = errors.New("feed: a feed needs a title and a link, and each item a title and a link or an ID")

func (f Feed) validate() error {
	if f.Title == "" || f.Link == "" {
		return ErrInvalid
	}
	for _, item := range f.Items {
		if item.Title == "" || (item.Link == "" && item.ID == "") {
			return ErrInvalid
		}
	}
	return nil
}

// updated is the feed's Updated, or the newest item's time.
func (f Feed) updated() time.Time {
	if !f.Updated.IsZero() {
		return f.Updated
	}
	var newest time.Time
	for _, item := range f.Items {
		if t := item.updated(); t.After(newest) {
			newest = t
		}
	}
	return newest
}

func (i Item) updated() time.Time {
	if !i.Updated.IsZero() {
		return i.Updated
	}
	return i.Published
}

func (i Item) id() string {
	if i.ID != "" {
		return i.ID
	}
	return i.Link
}

// RSS renders the feed as RSS 2.0, with an atom:link to itself and each
// item's Content as content:encoded.
func (f Feed) RSS() ([]byte, error) {
	if err := f.validate(); err != nil {
		return nil, err
	}
	channel := rssChannel{
		Title:       f.Title,
		Link:        f.Link,
		Description: f.Description,
		Language:    f.Language,
	}
	if channel.Description == "" {
		// Required by RSS 2.0; the title is the honest fallback.
		channel.Description = f.Title
	}
	if updated := f.updated(); !updated.IsZero() {
		channel.LastBuildDate = updated.UTC().Format(time.RFC1123Z)
	}
	if f.FeedURL != "" {
		channel.Self = &atomLink{Href: f.FeedURL, Rel: "self", Type: "application/rss+xml"}
	}
	for _, item := range f.Items {
		out := rssItem{
			Title:      item.Title,
			Link:       item.Link,
			Categories: item.Categories,
		}
		if id := item.id(); id != "" {
			out.GUID = &rssGUID{Value: id, IsPermaLink: "false"}
			if id == item.Link {
				out.GUID.IsPermaLink = "true"
			}
		}
		if !item.Published.IsZero() {
			out.PubDate = item.Published.UTC().Format(time.RFC1123Z)
		} else if t := item.updated(); !t.IsZero() {
			out.PubDate = t.UTC().Format(time.RFC1123Z)
		}
		out.Description = item.Summary
		if out.Description == "" {
			out.Description = item.Content
		}
		if item.Content != "" {
			out.Content = &rssContent{Value: item.Content}
		}
		// RSS's author is an email address; a name alone goes in
		// dc:creator, which readers show instead.
		if item.Author.Email != "" {
			out.Author = item.Author.Email
			if item.Author.Name != "" {
				out.Author += " (" + item.Author.Name + ")"
			}
		} else if item.Author.Name != "" {
			out.Creator = item.Author.Name
		}
		channel.Items = append(channel.Items, out)
	}
	return encode(rss{
		Version: "2.0",
		Atom:    "http://www.w3.org/2005/Atom",
		Content: "http://purl.org/rss/1.0/modules/content/",
		DC:      "http://purl.org/dc/elements/1.1/",
		Channel: channel,
	})
}

// Atom renders the feed as Atom 1.0. An item with no updated time of its own
// takes the feed's, because Atom requires one on every entry.
func (f Feed) Atom() ([]byte, error) {
	if err := f.validate(); err != nil {
		return nil, err
	}
	updated := f.updated()
	if updated.IsZero() {
		updated = time.Unix(0, 0)
	}
	out := atomFeed{
		XMLNS:    "http://www.w3.org/2005/Atom",
		Lang:     f.Language,
		ID:       firstOf(f.ID, f.FeedURL, f.Link),
		Title:    atomText{Type: "text", Value: f.Title},
		Updated:  atomTime(updated),
		Links:    []atomLink{{Href: f.Link, Rel: "alternate", Type: "text/html"}},
		Author:   atomAuthorOf(f.Author),
		Subtitle: optionalText(f.Description),
	}
	if f.FeedURL != "" {
		out.Links = append(out.Links, atomLink{Href: f.FeedURL, Rel: "self", Type: "application/atom+xml"})
	}
	for _, item := range f.Items {
		entryUpdated := item.updated()
		if entryUpdated.IsZero() {
			entryUpdated = updated
		}
		entry := atomEntry{
			ID:      item.id(),
			Title:   atomText{Type: "text", Value: item.Title},
			Updated: atomTime(entryUpdated),
			Author:  atomAuthorOf(item.Author),
		}
		if !item.Published.IsZero() {
			entry.Published = atomTime(item.Published)
		}
		if item.Link != "" {
			entry.Links = []atomLink{{Href: item.Link, Rel: "alternate", Type: "text/html"}}
		}
		if item.Summary != "" {
			entry.Summary = &atomText{Type: "html", Value: item.Summary}
		}
		if item.Content != "" {
			entry.Content = &atomText{Type: "html", Value: item.Content}
		}
		for _, category := range item.Categories {
			entry.Categories = append(entry.Categories, atomCategory{Term: category})
		}
		out.Entries = append(out.Entries, entry)
	}
	return encode(out)
}

// RSS serves the feed build returns as RSS 2.0.
func RSS(build func(c app.Context) (Feed, error)) app.Handler {
	return handler(build, Feed.RSS, RSSContentType)
}

// Atom serves the feed build returns as Atom 1.0.
func Atom(build func(c app.Context) (Feed, error)) app.Handler {
	return handler(build, Feed.Atom, AtomContentType)
}

func handler(build func(c app.Context) (Feed, error), render func(Feed) ([]byte, error), contentType string) app.Handler {
	return func(c app.Context) error {
		f, err := build(c)
		if err != nil {
			return err
		}
		body, err := render(f)
		if err != nil {
			return err
		}
		c.SetHeader("Content-Type", contentType)
		_, err = c.Write(body)
		return err
	}
}

func encode(v any) ([]byte, error) {
	var b bytes.Buffer
	b.WriteString(xml.Header)
	enc := xml.NewEncoder(&b)
	enc.Indent("", "  ")
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	b.WriteByte('\n')
	return b.Bytes(), nil
}

func firstOf(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

func atomTime(t time.Time) string { return t.UTC().Format(time.RFC3339) }

func atomAuthorOf(a Author) *atomPerson {
	if a.Name == "" {
		return nil
	}
	return &atomPerson{Name: a.Name, Email: a.Email, URI: a.URL}
}

func optionalText(s string) *atomText {
	if s == "" {
		return nil
	}
	return &atomText{Type: "text", Value: s}
}

type rss struct {
	XMLName xml.Name   `xml:"rss"`
	Version string     `xml:"version,attr"`
	Atom    string     `xml:"xmlns:atom,attr"`
	Content string     `xml:"xmlns:content,attr"`
	DC      string     `xml:"xmlns:dc,attr"`
	Channel rssChannel `xml:"channel"`
}

type rssChannel struct {
	Title         string    `xml:"title"`
	Link          string    `xml:"link"`
	Description   string    `xml:"description"`
	Language      string    `xml:"language,omitempty"`
	LastBuildDate string    `xml:"lastBuildDate,omitempty"`
	Self          *atomLink `xml:"atom:link"`
	Items         []rssItem `xml:"item"`
}

type rssItem struct {
	Title       string      `xml:"title"`
	Link        string      `xml:"link,omitempty"`
	GUID        *rssGUID    `xml:"guid"`
	PubDate     string      `xml:"pubDate,omitempty"`
	Description string      `xml:"description,omitempty"`
	Content     *rssContent `xml:"content:encoded"`
	Author      string      `xml:"author,omitempty"`
	Creator     string      `xml:"dc:creator,omitempty"`
	Categories  []string    `xml:"category"`
}

type rssGUID struct {
	Value       string `xml:",chardata"`
	IsPermaLink string `xml:"isPermaLink,attr"`
}

type rssContent struct {
	Value string `xml:",chardata"`
}

type atomFeed struct {
	XMLName  xml.Name    `xml:"feed"`
	XMLNS    string      `xml:"xmlns,attr"`
	Lang     string      `xml:"xml:lang,attr,omitempty"`
	ID       string      `xml:"id"`
	Title    atomText    `xml:"title"`
	Subtitle *atomText   `xml:"subtitle"`
	Updated  string      `xml:"updated"`
	Links    []atomLink  `xml:"link"`
	Author   *atomPerson `xml:"author"`
	Entries  []atomEntry `xml:"entry"`
}

type atomEntry struct {
	ID         string         `xml:"id"`
	Title      atomText       `xml:"title"`
	Updated    string         `xml:"updated"`
	Published  string         `xml:"published,omitempty"`
	Links      []atomLink     `xml:"link"`
	Author     *atomPerson    `xml:"author"`
	Summary    *atomText      `xml:"summary"`
	Content    *atomText      `xml:"content"`
	Categories []atomCategory `xml:"category"`
}

type atomText struct {
	Type  string `xml:"type,attr,omitempty"`
	Value string `xml:",chardata"`
}

type atomLink struct {
	Href string `xml:"href,attr"`
	Rel  string `xml:"rel,attr,omitempty"`
	Type string `xml:"type,attr,omitempty"`
}

type atomPerson struct {
	Name  string `xml:"name"`
	Email string `xml:"email,omitempty"`
	URI   string `xml:"uri,omitempty"`
}

type atomCategory struct {
	Term string `xml:"term,attr"`
}
