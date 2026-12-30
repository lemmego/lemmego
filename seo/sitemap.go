package seo

import (
	"context"
	"encoding/xml"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"lemmego.org/app"
)

// URL is one entry in a sitemap.
type URL struct {
	Loc        string
	LastMod    time.Time
	ChangeFreq string
	Priority   float64
	// Alternates are the same page in other languages, written as
	// <xhtml:link rel="alternate" hreflang="…"> inside the entry. List every
	// version including this one, as Meta.Alternates does; Href may be a
	// path, made absolute like Loc.
	Alternates []Alternate
}

// Source yields the URLs of one kind of page, a page at a time.
//
// Paginating rather than returning a slice is the whole contract: a sitemap
// for a million profiles must not become a million-element slice in memory,
// and the 50,000-URL limit per file means it never needs to.
type Source interface {
	// Name appears in the shard URLs: "profiles" gives
	// /sitemap-profiles-1.xml.
	Name() string
	Count(ctx context.Context) (int, error)
	Page(ctx context.Context, offset, limit int) ([]URL, error)
}

// Sitemap serves /sitemap.xml, its shards, and /robots.txt.
type Sitemap struct {
	Sources []Source
	// MaxPerFile defaults to 50000, the limit in the sitemap protocol.
	MaxPerFile int
	// CacheTTL bounds how stale a shard may be. Zero disables caching, which
	// is what you want in development.
	CacheTTL time.Duration
	// Robots is served at /robots.txt.
	Robots Robots
	// BaseURL, when set, gives the base each request's sitemap is built
	// against, in place of Defaults.BaseURL. A multi-tenant application
	// serves one sitemap per host, and a URL made absolute against the
	// boot-time base would send every tenant's crawler to the same site.
	// It also names that base's /sitemap.xml in robots.txt when
	// Robots.SitemapURL is empty. An empty result falls back to the
	// default base.
	//
	// When it is nil and Defaults.PerRequest is set, the base PerRequest
	// gives is used the same way, so one hook serves canonicals and
	// sitemaps alike.
	BaseURL func(c app.Context) string
}

// Robots is the robots.txt body.
type Robots struct {
	// DisallowAll blocks everything, for every crawler: Groups are left out,
	// because a group naming Googlebot would otherwise let it back in. Set
	// it outside production: a staging deploy indexed alongside production
	// splits its own ranking.
	DisallowAll bool
	// Allow and Disallow are the rules for every crawler (User-agent: *).
	// A crawler applies the longest matching path, so an Allow can open a
	// path inside a disallowed one.
	Allow    []string
	Disallow []string
	// Groups are rules for particular crawlers, each written after the
	// rules for every crawler. A crawler obeys only the most specific group
	// that names it, so a group replaces the * rules for its agents rather
	// than adding to them — repeat the paths it should still avoid.
	//
	//	Groups: []seo.RobotsGroup{{UserAgents: []string{"GPTBot", "CCBot"}, Disallow: []string{"/"}}}
	Groups []RobotsGroup
	// SitemapURL should be absolute. Crawlers accept a relative one
	// inconsistently.
	SitemapURL string

	// PerRequest adjusts the rules for one request, on a copy, before they
	// are rendered: a host that should not be crawled at all (a tenant that
	// has not opted in, a preview domain) sets DisallowAll, and a host can
	// add paths of its own.
	//
	//	PerRequest: func(r *http.Request, robots *seo.Robots) {
	//	    if !indexable(r.Host) {
	//	        robots.DisallowAll = true
	//	    }
	//	}
	//
	// The slices are copies, so appending to them changes this request
	// only. Render ignores it; the /robots.txt route applies it.
	PerRequest func(r *http.Request, robots *Robots)
}

// RobotsGroup is the rules for one or more named crawlers.
type RobotsGroup struct {
	UserAgents []string
	Allow      []string
	// Disallow empty and Allow empty means the agents may crawl everything.
	Disallow []string
}

// Render returns the robots.txt body.
func (r Robots) Render() []byte {
	var b strings.Builder
	b.WriteString("User-agent: *\n")
	if r.DisallowAll {
		b.WriteString("Disallow: /\n")
	} else {
		writeRules(&b, r.Allow, r.Disallow)
		for _, group := range r.Groups {
			agents := 0
			for _, agent := range group.UserAgents {
				if agent = robotsValue(agent); agent != "" {
					if agents == 0 {
						b.WriteString("\n")
					}
					b.WriteString("User-agent: " + agent + "\n")
					agents++
				}
			}
			if agents > 0 {
				writeRules(&b, group.Allow, group.Disallow)
			}
		}
	}
	if sitemap := robotsValue(r.SitemapURL); sitemap != "" {
		b.WriteString("\nSitemap: " + sitemap + "\n")
	}
	return []byte(b.String())
}

// writeRules writes one group's Allow and Disallow lines, and an empty
// Disallow when it has neither, which is how robots.txt says "everything".
func writeRules(b *strings.Builder, allow, disallow []string) {
	rules := 0
	for _, path := range allow {
		if path = robotsValue(path); path != "" {
			b.WriteString("Allow: " + path + "\n")
			rules++
		}
	}
	for _, path := range disallow {
		if path = robotsValue(path); path != "" {
			b.WriteString("Disallow: " + path + "\n")
			rules++
		}
	}
	if rules == 0 {
		b.WriteString("Disallow:\n")
	}
}

// robotsValue keeps a value on its own line: a newline in a path or an agent
// name would otherwise start a rule nobody wrote.
func robotsValue(s string) string {
	return strings.TrimSpace(strings.NewReplacer("\r", "", "\n", "").Replace(s))
}

func (s *Sitemap) maxPerFile() int {
	if s.MaxPerFile > 0 {
		return s.MaxPerFile
	}
	return 50000
}

// shards returns how many files a source needs. Always at least one, so a
// source with no rows yet still appears in the index and the URL does not
// 404 the first time a crawler tries it.
func (s *Sitemap) shards(ctx context.Context, source Source) (int, error) {
	count, err := source.Count(ctx)
	if err != nil {
		return 0, err
	}
	shards := (count + s.maxPerFile() - 1) / s.maxPerFile()
	if shards < 1 {
		shards = 1
	}
	return shards, nil
}

// total counts every URL across every source.
//
// Cheap because Count is a COUNT(*) per source and there are a handful of
// them — and it is only asked once per request for /sitemap.xml, which is
// cached when CacheTTL says so.
func (s *Sitemap) total(ctx context.Context) (int, error) {
	total := 0
	for _, source := range s.Sources {
		count, err := source.Count(ctx)
		if err != nil {
			return 0, err
		}
		total += count
	}
	return total, nil
}

// everything collects every URL from every source into one file.
//
// Only called when total has already said they fit, so the slice is bounded
// by maxPerFile — the paging contract the Source interface exists for is
// still honoured, a page at a time, rather than asking a source for all of
// its rows at once.
func (s *Sitemap) everything(ctx context.Context, base string) (urlSet, error) {
	set := urlSet{XMLNS: sitemapNS}
	limit := s.maxPerFile()
	for _, source := range s.Sources {
		for offset := 0; ; offset += limit {
			page, err := source.Page(ctx, offset, limit)
			if err != nil {
				return urlSet{}, err
			}
			if len(page) == 0 {
				break
			}
			for _, u := range page {
				// Absolute, the same way the shard handler writes them.
				// A sitemap carrying relative URLs is rejected outright.
				set.URLs = append(set.URLs, entry(base, u))
			}
			if len(page) < limit {
				break
			}
		}
	}
	set.declareXHTML()
	return set, nil
}

// newest is the most recent LastMod in one shard, for the index entry.
//
// It reads the shard it is describing rather than keeping a separate record,
// which costs a page read per shard on a sitemap large enough to be sharded.
// That is the trade: an index entry with no lastmod tells a crawler nothing,
// and a wrong one is worse than none.
func (s *Sitemap) newest(ctx context.Context, source Source, shard int) (time.Time, error) {
	limit := s.maxPerFile()
	page, err := source.Page(ctx, (shard-1)*limit, limit)
	if err != nil {
		return time.Time{}, err
	}
	var newest time.Time
	for _, u := range page {
		if u.LastMod.After(newest) {
			newest = u.LastMod
		}
	}
	return newest, nil
}

type sitemapIndex struct {
	XMLName  xml.Name          `xml:"sitemapindex"`
	XMLNS    string            `xml:"xmlns,attr"`
	Sitemaps []sitemapIndexRef `xml:"sitemap"`
}

type sitemapIndexRef struct {
	Loc string `xml:"loc"`
	// LastMod is what tells a crawler which shard is worth re-fetching. An
	// index without it says only that nine files exist, so a crawler holding
	// the previous copy learns nothing and has to guess.
	LastMod string `xml:"lastmod,omitempty"`
}

type urlSet struct {
	XMLName xml.Name `xml:"urlset"`
	XMLNS   string   `xml:"xmlns,attr"`
	// XHTML declares the prefix of the alternates, and only when an entry
	// has one, so a sitemap without them is byte-for-byte what it was.
	XHTML string       `xml:"xmlns:xhtml,attr,omitempty"`
	URLs  []sitemapURL `xml:"url"`
}

// declareXHTML declares the xhtml namespace when any entry uses it.
func (set *urlSet) declareXHTML() {
	for _, u := range set.URLs {
		if len(u.Alternates) > 0 {
			set.XHTML = xhtmlNS
			return
		}
	}
}

type sitemapURL struct {
	Loc        string           `xml:"loc"`
	LastMod    string           `xml:"lastmod,omitempty"`
	ChangeFreq string           `xml:"changefreq,omitempty"`
	Priority   string           `xml:"priority,omitempty"`
	Alternates []sitemapXHTMLLn `xml:"xhtml:link"`
}

type sitemapXHTMLLn struct {
	Rel      string `xml:"rel,attr"`
	Hreflang string `xml:"hreflang,attr"`
	Href     string `xml:"href,attr"`
}

// entry is one URL as the sitemap writes it, made absolute against base.
func entry(base string, u URL) sitemapURL {
	out := sitemapURL{
		Loc:        absolute(base, u.Loc),
		LastMod:    formatLastMod(u.LastMod),
		ChangeFreq: u.ChangeFreq,
		Priority:   formatPriority(u.Priority),
	}
	for _, alt := range u.Alternates {
		if alt.Hreflang == "" || alt.Href == "" {
			continue
		}
		out.Alternates = append(out.Alternates, sitemapXHTMLLn{
			Rel: "alternate", Hreflang: alt.Hreflang, Href: absolute(base, alt.Href),
		})
	}
	return out
}

const (
	sitemapNS = "http://www.sitemaps.org/schemas/sitemap/0.9"
	xhtmlNS   = "http://www.w3.org/1999/xhtml"
)

// The paths the sitemap handlers answer, for an application that mounts
// them itself with Handlers. ShardPath's {shard} is the one path parameter
// the shard handler reads.
const (
	RobotsPath  = "/robots.txt"
	SitemapPath = "/sitemap.xml"
	ShardPath   = "/sitemap/{shard}"
)

// Routes registers /sitemap.xml, its shards (/sitemap/{name}-{n}.xml) and
// /robots.txt.
//
// All three bypass Inertia: they are not pages, they must be byte-exact, and
// they must keep working when the SSR process does not.
//
// They are mounted with no route middleware. An application whose Sources
// need something a middleware sets up — the tenant a request is for, a
// transaction bound to it — leaves Provider.Sitemap nil and mounts Handlers
// behind its own middleware instead.
func (s *Sitemap) Routes(a app.App) {
	h := s.Handlers(a)
	a.Router().Get(RobotsPath, h.Robots)
	a.Router().Get(SitemapPath, h.Sitemap)
	a.Router().Get(ShardPath, h.Shard)
}

// SitemapHandlers are the handlers Routes mounts, one per path.
type SitemapHandlers struct {
	Robots  app.Handler // RobotsPath
	Sitemap app.Handler // SitemapPath
	Shard   app.Handler // ShardPath; reads c.Param("shard")
}

// Handlers returns the sitemap's handlers without mounting them, for an
// application that mounts each behind route middleware of its own:
//
//	h := sitemap.Handlers(a)
//	a.Router().Get(seo.RobotsPath, site, h.Robots)
//	a.Router().Get(seo.SitemapPath, site, live, h.Sitemap)
//	a.Router().Get(seo.ShardPath, site, live, h.Shard)
//
// Each handler reads its sources, Robots.PerRequest and the per-request base
// from the request as the middleware before it left it, so a Source can use
// the request's context — a tenant transaction bound to it, say — and a
// middleware that answers the request itself keeps the handler from running
// at all. robots.txt usually takes fewer middleware than the sitemap: a host
// that is closed should still answer it, with DisallowAll from PerRequest,
// since a crawler reads a missing robots.txt as permission for everything.
func (s *Sitemap) Handlers(a app.App) SitemapHandlers {
	fallback := strings.TrimRight(baseURL(a), "/")
	var h SitemapHandlers

	h.Robots = func(c app.Context) error {
		c.SetHeader("Content-Type", "text/plain; charset=utf-8")
		_, err := c.Write(s.robotsFor(c.Request(), s.requestBase(c, fallback), s.perRequestBase(c)))
		return err
	}

	// Flat while the whole site fits in one file, an index once it does not.
	//
	// Changing shape as the site grows is safe: /sitemap.xml keeps its own
	// URL either way, and the shard routes below go on serving whether or not
	// the index still references them, so nothing a crawler already holds
	// stops working.
	//
	// Staying an index at every size would cost legibility, which matters
	// more than it sounds. On a site with eighteen URLs, /sitemap.xml would
	// show nine file names and not one page — so the obvious check, "is my
	// new article in the sitemap?", answers no for anyone who looks. A format
	// nobody can read is one nobody audits.
	h.Sitemap = func(c app.Context) error {
		base := s.requestBase(c, fallback)
		total, err := s.total(c.RequestContext())
		if err != nil {
			return err
		}
		if total <= s.maxPerFile() {
			set, err := s.everything(c.RequestContext(), base)
			if err != nil {
				return err
			}
			return writeXML(c, set)
		}

		index := sitemapIndex{XMLNS: sitemapNS}
		for _, source := range s.Sources {
			shards, err := s.shards(c.RequestContext(), source)
			if err != nil {
				return err
			}
			for n := 1; n <= shards; n++ {
				ref := sitemapIndexRef{
					Loc: fmt.Sprintf("%s/sitemap/%s-%d.xml", base, source.Name(), n),
				}
				if newest, err := s.newest(c.RequestContext(), source, n); err == nil {
					ref.LastMod = formatLastMod(newest)
				}
				index.Sitemaps = append(index.Sitemaps, ref)
			}
		}
		return writeXML(c, index)
	}

	// The shards serve whether or not /sitemap.xml currently references
	// them. A small site is served flat and never mentions these, but a
	// crawler that fetched one before the site shrank — or before this
	// changed shape — keeps a working URL rather than finding a 404.
	//
	// The shard is one path segment — "profiles-1.xml" — rather than
	// /sitemap-{name}-{n}.xml, because net/http.ServeMux requires a wildcard
	// to occupy a whole segment: "Wildcards must be full path segments". A
	// pattern mixing a literal and a wildcard in one segment panics at
	// registration.
	h.Shard = func(c app.Context) error {
		base := s.requestBase(c, fallback)
		name, page, ok := parseShard(c.Param("shard"))
		if !ok {
			return c.NotFound()
		}

		for _, source := range s.Sources {
			if source.Name() != name {
				continue
			}
			limit := s.maxPerFile()
			urls, err := source.Page(c.RequestContext(), (page-1)*limit, limit)
			if err != nil {
				return err
			}
			set := urlSet{XMLNS: sitemapNS}
			for _, u := range urls {
				set.URLs = append(set.URLs, entry(base, u))
			}
			set.declareXHTML()
			return writeXML(c, set)
		}
		return c.NotFound()
	}
	return h
}

// requestBase is the base this request's sitemap is built against: the
// BaseURL hook's answer when there is one, else Defaults.PerRequest's, else
// the boot-time default.
func (s *Sitemap) requestBase(c app.Context, fallback string) string {
	if s.BaseURL != nil {
		if base := strings.TrimRight(s.BaseURL(c), "/"); base != "" {
			return base
		}
		return fallback
	}
	if c != nil {
		if d := requestDefaults(c); d.PerRequest != nil {
			if base := strings.TrimRight(d.BaseURL, "/"); base != "" {
				return base
			}
		}
	}
	return fallback
}

// perRequestBase reports whether the base can differ from one request to
// the next, which is when robots.txt names the host's own sitemap.
func (s *Sitemap) perRequestBase(c app.Context) bool {
	if s.BaseURL != nil {
		return true
	}
	if defaults, ok := c.Services().Lookup[*Defaults](); ok && defaults != nil {
		return defaults.PerRequest != nil
	}
	return false
}

// robotsFor renders robots.txt for one request: Robots.PerRequest applied to
// a copy, and, with a per-request base and no explicit SitemapURL, that
// base's sitemap named, so each host points crawlers at its own — unless
// PerRequest closed the host.
func (s *Sitemap) robotsFor(r *http.Request, base string, perRequestBase bool) []byte {
	robots := s.Robots
	closedAtBoot := robots.DisallowAll
	if robots.PerRequest != nil && r != nil {
		robots.Allow = slices.Clone(robots.Allow)
		robots.Disallow = slices.Clone(robots.Disallow)
		robots.Groups = slices.Clone(robots.Groups)
		for i := range robots.Groups {
			robots.Groups[i].UserAgents = slices.Clone(robots.Groups[i].UserAgents)
			robots.Groups[i].Allow = slices.Clone(robots.Groups[i].Allow)
			robots.Groups[i].Disallow = slices.Clone(robots.Groups[i].Disallow)
		}
		robots.PerRequest(r, &robots)
	}
	// A host PerRequest closed names no sitemap of its own: its sitemap is
	// usually closed too, and a Sitemap line sends crawlers to it anyway. A
	// DisallowAll set on the Robots itself — every host outside production,
	// say — keeps the line, as it always has, and a SitemapURL the
	// application set is left as it set it.
	closedHere := robots.DisallowAll && !closedAtBoot
	if robots.SitemapURL == "" && perRequestBase && base != "" && !closedHere {
		robots.SitemapURL = base + "/sitemap.xml"
	}
	return robots.Render()
}

// parseShard splits "profiles-12.xml" into its source name and page number.
// The name may itself contain hyphens, so the split is on the last one.
func parseShard(shard string) (name string, page int, ok bool) {
	trimmed, found := strings.CutSuffix(shard, ".xml")
	if !found {
		return "", 0, false
	}
	idx := strings.LastIndexByte(trimmed, '-')
	if idx <= 0 || idx == len(trimmed)-1 {
		return "", 0, false
	}
	page, err := strconv.Atoi(trimmed[idx+1:])
	if err != nil || page < 1 {
		return "", 0, false
	}
	return trimmed[:idx], page, true
}

func writeXML(c app.Context, value any) error {
	encoded, err := xml.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	c.SetHeader("Content-Type", "application/xml; charset=utf-8")
	if _, err := c.Write([]byte(xml.Header)); err != nil {
		return err
	}
	_, err = c.Write(encoded)
	return err
}

// formatLastMod emits W3C datetime in UTC. A zero time is omitted rather than
// published as the Go epoch, which would tell a crawler the page was last
// changed in year 1.
func formatLastMod(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// formatPriority omits the default. A sitemap where every URL declares 0.5 is
// a sitemap that has said nothing.
func formatPriority(p float64) string {
	if p <= 0 || p == 0.5 {
		return ""
	}
	if p > 1 {
		p = 1
	}
	return strconv.FormatFloat(p, 'f', 1, 64)
}

func baseURL(a app.App) string {
	if defaults, ok := app.Lookup[*Defaults](a); ok && defaults != nil {
		return defaults.BaseURL
	}
	return ""
}
