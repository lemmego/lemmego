package seo

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"lemmego.org/apptest"
)

// Groups name particular crawlers after the rules for every crawler, with
// Allow lines where they are given.
func TestRobotsRendersPerAgentGroups(t *testing.T) {
	body := string(Robots{
		Allow:    []string{"/api/public"},
		Disallow: []string{"/api/"},
		Groups: []RobotsGroup{
			{UserAgents: []string{"GPTBot", "CCBot"}, Disallow: []string{"/"}},
			{UserAgents: []string{"Googlebot-Image"}},
		},
		SitemapURL: "https://example.com/sitemap.xml",
	}.Render())

	want := "User-agent: *\n" +
		"Allow: /api/public\n" +
		"Disallow: /api/\n" +
		"\n" +
		"User-agent: GPTBot\n" +
		"User-agent: CCBot\n" +
		"Disallow: /\n" +
		"\n" +
		"User-agent: Googlebot-Image\n" +
		"Disallow:\n" +
		"\n" +
		"Sitemap: https://example.com/sitemap.xml\n"
	if body != want {
		t.Fatalf("robots.txt =\n%s\nwant\n%s", body, want)
	}
}

// DisallowAll leaves the groups out: a group naming Googlebot would
// otherwise let Googlebot back into a host that is meant to be closed.
func TestDisallowAllLeavesNoGroupToGetBackIn(t *testing.T) {
	body := string(Robots{
		DisallowAll: true,
		Groups:      []RobotsGroup{{UserAgents: []string{"Googlebot"}, Allow: []string{"/"}}},
	}.Render())
	if body != "User-agent: *\nDisallow: /\n" {
		t.Fatalf("robots.txt =\n%s", body)
	}
}

// A newline inside a value cannot start a rule nobody wrote.
func TestRobotsValuesStayOnTheirLine(t *testing.T) {
	body := string(Robots{
		Disallow: []string{"/a\nAllow: /secret"},
		Groups:   []RobotsGroup{{UserAgents: []string{"Bot\r\nDisallow:"}}},
	}.Render())
	if strings.Contains(body, "\nAllow: /secret") || strings.Contains(body, "\nDisallow:\nDisallow:") {
		t.Fatalf("a value broke onto a line of its own:\n%s", body)
	}
}

// Robots.PerRequest closes one host and leaves the others open — a tenant
// that has not opted in to search, a preview domain — on a copy, so the
// next request starts from the shared rules again.
func TestRobotsDisallowsAllForOneHost(t *testing.T) {
	sitemap := &Sitemap{Robots: Robots{
		Disallow: []string{"/admin"},
		Groups:   []RobotsGroup{{UserAgents: []string{"GPTBot"}, Disallow: []string{"/"}}},
		PerRequest: func(r *http.Request, robots *Robots) {
			switch r.Host {
			case "closed.example.com":
				robots.DisallowAll = true
			case "extra.example.com":
				robots.Disallow = append(robots.Disallow, "/drafts")
				robots.Groups[0].Disallow = append(robots.Groups[0].Disallow, "/private")
			}
		},
	}}
	a := apptest.New(t, apptest.WithProviders(&Provider{Defaults: Defaults{BaseURL: "https://example.com"}, Sitemap: sitemap}))

	closed := a.Get("/robots.txt").Host("closed.example.com").Send().AssertStatus(200).Text()
	if closed != "User-agent: *\nDisallow: /\n" {
		t.Errorf("the closed host's robots.txt =\n%s", closed)
	}

	a.Get("/robots.txt").Host("extra.example.com").Send().AssertStatus(200).
		AssertSee("Disallow: /drafts\n").AssertSee("Disallow: /private\n")

	open := a.Get("/robots.txt").Host("open.example.com").Send().AssertStatus(200).Text()
	if !strings.Contains(open, "Disallow: /admin\n") || !strings.Contains(open, "User-agent: GPTBot\n") {
		t.Errorf("the open host lost its rules:\n%s", open)
	}
	for _, leaked := range []string{"Disallow: /\nUser", "/drafts", "/private"} {
		if strings.Contains(open, leaked) {
			t.Errorf("another host's rules (%q) leaked into the next request:\n%s", leaked, open)
		}
	}
}

// Each sitemap entry carries its language versions as xhtml:link, and the
// namespace is declared only when one does.
func TestSitemapEntriesCarryTheirAlternates(t *testing.T) {
	sitemap := &Sitemap{Sources: []Source{&fixedSource{name: "help", urls: []URL{
		{Loc: "/en/installing", LastMod: time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC), Alternates: []Alternate{
			{Hreflang: "en", Href: "/en/installing"},
			{Hreflang: "de", Href: "/de/installieren"},
			{Hreflang: "x-default", Href: "/en/installing"},
		}},
		{Loc: "/en/billing"},
	}}}}
	a := apptest.New(t, apptest.WithProviders(&Provider{Defaults: Defaults{BaseURL: "https://help.acme.com"}, Sitemap: sitemap}))

	for _, path := range []string{"/sitemap.xml", "/sitemap/help-1.xml"} {
		a.Get(path).Send().AssertStatus(200).
			AssertSee(`xmlns:xhtml="http://www.w3.org/1999/xhtml"`).
			AssertSee(`<xhtml:link rel="alternate" hreflang="de" href="https://help.acme.com/de/installieren"></xhtml:link>`).
			AssertSee(`<xhtml:link rel="alternate" hreflang="x-default" href="https://help.acme.com/en/installing"></xhtml:link>`).
			AssertSee("<loc>https://help.acme.com/en/billing</loc>")
	}

	plain := &Sitemap{Sources: []Source{&fixedSource{name: "p", urls: []URL{{Loc: "/a"}}}}}
	b := apptest.New(t, apptest.WithProviders(&Provider{Defaults: Defaults{BaseURL: "https://x.com"}, Sitemap: plain}))
	b.Get("/sitemap.xml").Send().AssertStatus(200).AssertDontSee("xhtml")
}
