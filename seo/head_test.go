package seo

import (
	"strings"
	"testing"
	"time"
)

// Every language version of a page is a <link rel="alternate" hreflang>,
// x-default included, made absolute like the canonical; a feed is a <link>
// of its own.
func TestAlternatesAndLinksAreRendered(t *testing.T) {
	head := string(Defaults{BaseURL: "https://help.acme.com"}.apply(Meta{
		Title:     "Installing",
		Canonical: "/de/installieren",
		Alternates: []Alternate{
			{Hreflang: "en", Href: "/en/installing"},
			{Hreflang: "de", Href: "/de/installieren"},
			{Hreflang: "x-default", Href: "https://help.acme.com/en/installing"},
			{Hreflang: "", Href: "/nowhere"},
		},
		Links: []Link{
			{Rel: "alternate", Type: "application/atom+xml", Title: "Changelog", Href: "/changelog.atom"},
			{Rel: "", Href: "/no-rel"},
		},
	}).Render())

	for _, want := range []string{
		`<link rel="alternate" hreflang="en" href="https://help.acme.com/en/installing">`,
		`<link rel="alternate" hreflang="de" href="https://help.acme.com/de/installieren">`,
		`<link rel="alternate" hreflang="x-default" href="https://help.acme.com/en/installing">`,
		`<link rel="alternate" type="application/atom+xml" title="Changelog" href="https://help.acme.com/changelog.atom">`,
	} {
		if !strings.Contains(head, want) {
			t.Errorf("head is missing %s\ngot:\n%s", want, head)
		}
	}
	for _, unwanted := range []string{"/nowhere", "/no-rel"} {
		if strings.Contains(head, unwanted) {
			t.Errorf("an incomplete alternate or link was rendered (%s):\n%s", unwanted, head)
		}
	}
}

// A value in an alternate or a link cannot close its attribute.
func TestAlternatesAndLinksAreEscaped(t *testing.T) {
	head := string(Meta{
		Alternates: []Alternate{{Hreflang: `de" onload="alert(1)`, Href: `https://x.test/"><script>alert(1)</script>`}},
		Links:      []Link{{Rel: "alternate", Title: `"><script>alert(2)</script>`, Href: "https://x.test/feed"}},
		Extra:      []Tag{{Name: `x" onload="alert(3)`, Content: "y"}},
	}.Render())
	for _, unwanted := range []string{`onload="alert`, "<script>"} {
		if strings.Contains(head, unwanted) {
			t.Errorf("an attribute was broken out of (%s):\n%s", unwanted, head)
		}
	}
	if !strings.Contains(head, `hreflang="de&#34; onload=&#34;alert(1)"`) {
		t.Errorf("the hreflang was not escaped in place:\n%s", head)
	}
}

// An article says when it was published and changed; its image says its
// size and what it shows; the site name and locale are the page's own.
func TestArticleMetaIsRendered(t *testing.T) {
	published := time.Date(2026, 12, 1, 9, 30, 0, 0, time.FixedZone("+06", 6*3600))
	modified := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	head := string(Defaults{BaseURL: "https://example.com", SiteName: "Platform", Locale: "en_US"}.apply(Meta{
		Title:         "Release 2.0",
		Type:          "article",
		PublishedTime: published,
		ModifiedTime:  modified,
		Image:         "/og/release.png",
		ImageWidth:    1200,
		ImageHeight:   630,
		ImageAlt:      "The 2.0 dashboard",
		SiteName:      "Acme",
		Locale:        "de_DE",
	}).Render())

	for _, want := range []string{
		`<meta property="og:type" content="article">`,
		`<meta property="article:published_time" content="2026-12-01T09:30:00+06:00">`,
		`<meta property="article:modified_time" content="2026-12-20T12:00:00Z">`,
		`<meta property="og:image:width" content="1200">`,
		`<meta property="og:image:height" content="630">`,
		`<meta property="og:image:alt" content="The 2.0 dashboard">`,
		`<meta name="twitter:image:alt" content="The 2.0 dashboard">`,
		`<meta property="og:site_name" content="Acme">`,
		`<meta property="og:locale" content="de_DE">`,
	} {
		if !strings.Contains(head, want) {
			t.Errorf("head is missing %s\ngot:\n%s", want, head)
		}
	}
	if strings.Contains(head, `content="Platform"`) {
		t.Errorf("the default site name was not overridden:\n%s", head)
	}
}

// article:* belongs to og:type article only, and a size with no image says
// nothing.
func TestArticleTimesAreOnlyForArticles(t *testing.T) {
	head := string((Defaults{}).apply(Meta{
		Title:         "Home",
		PublishedTime: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		ImageWidth:    1200,
		ImageHeight:   630,
	}).Render())
	for _, unwanted := range []string{"article:published_time", "og:image:width", "og:image:height"} {
		if strings.Contains(head, unwanted) {
			t.Errorf("%s was rendered on a website with no image:\n%s", unwanted, head)
		}
	}
	if strings.Contains(string((Defaults{}).apply(Meta{Type: "article"}).Render()), "article:published_time") {
		t.Error("an article with no time rendered a zero one")
	}
}
