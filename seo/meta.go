package seo

import (
	"html/template"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Meta is everything one page's <head> needs for search and social.
//
// Every field is optional; Defaults fills what a page leaves empty. The zero
// Meta still renders a title, a canonical URL and a robots directive, which
// is the point — a handler that forgets to set anything should still produce
// a page a crawler can read correctly, not one with no canonical and an
// accidental index in staging.
type Meta struct {
	Title       string
	Description string
	// Canonical may be a path. Defaults.BaseURL is prepended, because a
	// relative canonical is ignored by some crawlers and a wrong absolute one
	// is worse than none.
	Canonical string
	// Robots defaults to "index,follow" in production and
	// "noindex,nofollow" everywhere else.
	Robots string
	// NoIndex asks for "noindex,follow": the page stays out of search
	// results while the links on it are still followed — what a sign-in
	// page, a password reset or an unsubscribe link wants. It wins over
	// Robots; Defaults.NoIndex wins over both. NoIndex() and MarkNoIndex
	// set it for a whole route.
	NoIndex bool
	Image   string
	// ImageAlt is read by screen readers on some platforms, so it is worth
	// setting even though no crawler ranks on it.
	ImageAlt string
	// ImageWidth and ImageHeight are the image's size in pixels. A scraper
	// that is told them can lay the card out without downloading the image
	// first, so the first share of a page shows its picture.
	ImageWidth  int
	ImageHeight int
	// Type is the Open Graph type: "website", "profile", "article".
	Type string
	// PublishedTime and ModifiedTime become article:published_time and
	// article:modified_time when Type is "article", and are omitted on any
	// other type, where Open Graph does not define them.
	PublishedTime time.Time
	ModifiedTime  time.Time
	// SiteName and Locale override Defaults for this page — a tenant's own
	// name rather than the platform's, a page's language rather than the
	// site's. Defaults.PerRequest sets them for every page on a request.
	SiteName    string
	TwitterCard string
	TwitterSite string
	Locale      string
	// Alternates are the same page in other languages, rendered as
	// <link rel="alternate" hreflang="…">. List every language including
	// this page's own, and "x-default" for the page to show when none
	// matches: hreflang that is not reciprocated is ignored. Href may be a
	// path; it is made absolute like Canonical.
	Alternates []Alternate
	// Links are other <link> elements: an RSS or Atom feed, say.
	//
	//	Links: []seo.Link{{Rel: "alternate", Type: "application/atom+xml",
	//	    Title: "Changelog", Href: "/changelog.atom"}}
	Links []Link
	// JSONLD values are marshalled into one script tag each. This package
	// does not model schema.org — pass your own structs or a map, so a new
	// schema type never needs a release here.
	JSONLD []any
	// Extra is the escape hatch for a tag this struct does not model.
	Extra []Tag
}

// Tag is a raw meta tag. Exactly one of Name or Property should be set.
type Tag struct {
	Name     string
	Property string
	Content  string
}

// Alternate is one language version of a page: Hreflang is a BCP 47 tag
// ("de", "pt-BR") or "x-default", Href its URL or path.
type Alternate struct {
	Hreflang string
	Href     string
}

// Link is a <link> element. Rel and Href are required; the rest are
// rendered when set. Href may be a path, made absolute like Canonical.
type Link struct {
	Rel      string
	Href     string
	Type     string
	Title    string
	Hreflang string
}

// Defaults fill any field a page left empty.
type Defaults struct {
	BaseURL     string
	SiteName    string
	TwitterSite string
	Locale      string
	// DefaultImage is used for a page with no image of its own, so a shared
	// link is never a bare grey box.
	DefaultImage string
	// NoIndex forces noindex,nofollow regardless of what a page asks for.
	// Set it in every environment that is not production: a staging deploy
	// indexed alongside production splits its own ranking and is tedious to
	// undo.
	NoIndex bool

	// PerRequest adjusts the defaults for one request, on a copy: the
	// request's own base URL, site name, locale, default image or NoIndex.
	// A multi-tenant application serves each tenant on its own host, and a
	// canonical resolved against the boot-time BaseURL (APP_URL) sends every
	// tenant's pages to the platform's host.
	//
	//	Configure: func(d *seo.Defaults, _ *app.ConfigContext) {
	//	    d.PerRequest = func(r *http.Request, d *seo.Defaults) {
	//	        if t, ok := tenantFor(r); ok {
	//	            d.BaseURL = t.PrimaryURL() // "https://feedback.acme.com"
	//	            d.SiteName = t.Name
	//	        }
	//	    }
	//	}
	//
	// The request's own Host is not used by default, and should not be
	// copied in without checking it: it is whatever the client sent, so a
	// page cached for one Host would name another in its canonical. Set
	// BaseURL to a host your application knows it serves.
	//
	// It sees d as resolved at boot, NoIndex included, so leave NoIndex
	// alone unless you mean to change it — setting it false outside
	// production indexes staging. Share, Middleware, AbsoluteURL and the
	// sitemap routes (when Sitemap.BaseURL is nil) all read the adjusted
	// copy. It runs once per Share, so keep it to a lookup the request has
	// already made.
	PerRequest func(r *http.Request, d *Defaults)
}

// ForRequest returns the defaults as they apply to r: a copy, adjusted by
// PerRequest when there is one.
func (d Defaults) ForRequest(r *http.Request) Defaults {
	if d.PerRequest != nil && r != nil {
		d.PerRequest(r, &d)
	}
	return d
}

func (d Defaults) apply(m Meta) Meta {
	if m.SiteName == "" {
		m.SiteName = d.SiteName
	}
	if m.TwitterSite == "" {
		m.TwitterSite = d.TwitterSite
	}
	if m.Locale == "" {
		m.Locale = d.Locale
	} else if sameLanguage(m.Locale, d.Locale) && len(d.Locale) > len(m.Locale) {
		// The request negotiated "en" and the site declares "en_US". Open
		// Graph asks for language_TERRITORY, so the default is the same
		// language said more precisely and should win — where a request in a
		// different language must not be overridden by it at all.
		//
		// Without this rule, threading the request's locale through would
		// quietly downgrade every English page from en_US to en, which is a
		// less specific claim and nobody's intent.
		m.Locale = d.Locale
	}
	if m.Image == "" {
		m.Image = d.DefaultImage
	}
	if m.Type == "" {
		m.Type = "website"
	}
	if m.TwitterCard == "" {
		// A large card for a page with an image, a summary otherwise.
		// Declaring summary_large_image with no image renders as a broken
		// card rather than falling back.
		if m.Image != "" {
			m.TwitterCard = "summary_large_image"
		} else {
			m.TwitterCard = "summary"
		}
	}
	m.Canonical = absolute(d.BaseURL, m.Canonical)
	m.Image = absolute(d.BaseURL, m.Image)
	if len(m.Alternates) > 0 {
		alternates := make([]Alternate, len(m.Alternates))
		for i, alt := range m.Alternates {
			alt.Href = absolute(d.BaseURL, alt.Href)
			alternates[i] = alt
		}
		m.Alternates = alternates
	}
	if len(m.Links) > 0 {
		links := make([]Link, len(m.Links))
		for i, link := range m.Links {
			link.Href = absolute(d.BaseURL, link.Href)
			links[i] = link
		}
		m.Links = links
	}

	switch {
	case d.NoIndex:
		m.Robots = "noindex,nofollow"
	case m.NoIndex:
		m.Robots = "noindex,follow"
	case m.Robots == "":
		m.Robots = "index,follow"
	}
	return m
}

// absolute resolves a path against the base URL. An already-absolute value is
// left alone, so a CDN image URL survives.
func absolute(base, value string) string {
	if value == "" || base == "" {
		return value
	}
	if strings.HasPrefix(value, "http://") || strings.HasPrefix(value, "https://") {
		return value
	}
	return strings.TrimRight(base, "/") + "/" + strings.TrimLeft(value, "/")
}

// Render returns the <head> fragment.
//
// It returns template.HTML, so html/template will not escape it — the content
// of every attribute is escaped individually on the way in, which is the
// correct boundary. Returning a plain string and marking it safe at the call
// site would put that decision in every template instead of here.
func (m Meta) Render() template.HTML {
	var b strings.Builder

	if m.Title != "" {
		b.WriteString("<title>" + escape(m.Title) + "</title>\n")
	}
	writeMeta(&b, "name", "description", m.Description)
	writeMeta(&b, "name", "robots", m.Robots)
	if m.Canonical != "" {
		b.WriteString(`<link rel="canonical" href="` + escape(m.Canonical) + `">` + "\n")
	}
	for _, alt := range m.Alternates {
		if alt.Hreflang == "" || alt.Href == "" {
			continue
		}
		b.WriteString(`<link rel="alternate" hreflang="` + escape(alt.Hreflang) + `" href="` + escape(alt.Href) + `">` + "\n")
	}
	for _, link := range m.Links {
		if link.Rel == "" || link.Href == "" {
			continue
		}
		b.WriteString(`<link rel="` + escape(link.Rel) + `"`)
		if link.Type != "" {
			b.WriteString(` type="` + escape(link.Type) + `"`)
		}
		if link.Title != "" {
			b.WriteString(` title="` + escape(link.Title) + `"`)
		}
		if link.Hreflang != "" {
			b.WriteString(` hreflang="` + escape(link.Hreflang) + `"`)
		}
		b.WriteString(` href="` + escape(link.Href) + `">` + "\n")
	}

	writeMeta(&b, "property", "og:type", m.Type)
	writeMeta(&b, "property", "og:title", m.Title)
	writeMeta(&b, "property", "og:description", m.Description)
	writeMeta(&b, "property", "og:url", m.Canonical)
	writeMeta(&b, "property", "og:site_name", m.SiteName)
	writeMeta(&b, "property", "og:locale", m.Locale)
	writeMeta(&b, "property", "og:image", m.Image)
	if m.Image != "" {
		writeMeta(&b, "property", "og:image:width", positive(m.ImageWidth))
		writeMeta(&b, "property", "og:image:height", positive(m.ImageHeight))
	}
	writeMeta(&b, "property", "og:image:alt", m.ImageAlt)
	if m.Type == "article" {
		writeMeta(&b, "property", "article:published_time", isoTime(m.PublishedTime))
		writeMeta(&b, "property", "article:modified_time", isoTime(m.ModifiedTime))
	}

	writeMeta(&b, "name", "twitter:card", m.TwitterCard)
	writeMeta(&b, "name", "twitter:site", m.TwitterSite)
	writeMeta(&b, "name", "twitter:title", m.Title)
	writeMeta(&b, "name", "twitter:description", m.Description)
	writeMeta(&b, "name", "twitter:image", m.Image)
	if m.Image != "" {
		writeMeta(&b, "name", "twitter:image:alt", m.ImageAlt)
	}

	for _, tag := range m.Extra {
		if tag.Name != "" {
			writeMeta(&b, "name", tag.Name, tag.Content)
		} else if tag.Property != "" {
			writeMeta(&b, "property", tag.Property, tag.Content)
		}
	}

	for _, value := range m.JSONLD {
		if script, err := jsonLD(value); err == nil {
			b.WriteString(string(script) + "\n")
		}
	}

	return template.HTML(b.String())
}

func writeMeta(b *strings.Builder, attr, key, content string) {
	if content == "" {
		return
	}
	b.WriteString(`<meta ` + attr + `="` + escape(key) + `" content="` + escape(content) + `">` + "\n")
}

// positive formats a size, omitting zero and anything below it.
func positive(n int) string {
	if n <= 0 {
		return ""
	}
	return strconv.Itoa(n)
}

// isoTime formats a time as ISO 8601 with its offset, omitting the zero
// time rather than claiming year 1.
func isoTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Format(time.RFC3339)
}

// escape escapes an attribute value. html/template's HTMLEscapeString covers
// the five characters that matter in an attribute context.
func escape(s string) string {
	return template.HTMLEscapeString(s)
}

// sameLanguage reports whether two og:locale values name the same language,
// ignoring the territory.
func sameLanguage(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	return language(a) == language(b)
}

func language(locale string) string {
	if i := strings.IndexAny(locale, "_-"); i >= 0 {
		return locale[:i]
	}
	return locale
}
