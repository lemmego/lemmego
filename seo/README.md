# lemmego/seo

Meta tags, JSON-LD, sitemaps, robots.txt, RSS and Atom feeds, redirects for
moved pages and slugs for Lemmego applications — with the document head
rendered **in Go**, so it survives an SSR outage.

```go
import "lemmego.org/seo"

func Show(c app.Context) error {
    user := …
    seo.Share(c, seo.Meta{
        Title:       user.Name + " (@" + user.Handle + ")",
        Description: user.Headline,
        Canonical:   "/@" + user.Handle,
        Type:        "profile",
        Image:       user.AvatarURL,
        JSONLD:      []any{personFor(user)},
    })
    return inertia.Respond(c, "Profiles/Show", props)
}
```

## The one idea worth understanding

**Metadata emitted by a page component disappears exactly when you cannot see
that it has.**

Inertia falls back to the client-rendered container on any SSR error. On that
path the head it would have produced is empty — so a `<Head>` in your React
page renders nothing, while the page still answers **200** and still looks
correct to a person. Only a crawler notices, and only weeks later.

Rendering the head in Go makes it independent of the Node process: correct on
a cold boot, with SSR down, during a deploy, and with Node not installed at
all. Leave the page component owning `document.title` for client-side
navigation, and nothing else.

This has been demonstrated rather than asserted: with the SSR process killed,
a profile page's body degrades to client rendering while the title, the
canonical URL and the `Person` block all survive.

## Install

```bash
go get lemmego.org/seo
```

Two steps. Register the provider:

```go
// app.Lazy builds the provider once APP_URL has been read.
app.Lazy(func(c *app.ConfigContext) app.Provider {
    return &seo.Provider{
        Sitemap: &seo.Sitemap{
            CacheTTL: time.Hour,
            Robots: seo.Robots{
                SitemapURL: c.App().URL + "/sitemap.xml",
                Disallow:   []string{"/settings", "/api/"},
            },
        },
        Sources: func(a app.App) []seo.Source {
            return []seo.Source{profiles.NewSource(a), launches.NewSource(a)}
        },
    }
}),
```

The defaults come from the application's configuration in the configure phase:
`BaseURL` is `APP_URL`, `SiteName` is `APP_NAME`, and `NoIndex` is on unless
`APP_ENV` is `production`. A non-empty field of `Provider.Defaults` replaces
one, and `Provider.Configure` — `func(d *seo.Defaults, c *app.ConfigContext)` —
has the last word. The result is published as `*seo.Defaults`.

And add one line to the Inertia root template, **above** `{{ .inertiaHead }}`:

```gohtml
{{ .seoHead }}
{{ .inertiaHead }}
```

Then register `seo.Middleware()` after the session middleware, so a handler
that forgets to call `Share` still emits a title, a canonical URL and the
right robots directive rather than nothing.

## `Defaults` fills what a page leaves empty

The zero `Meta` still renders a title, a canonical URL and a robots
directive. That is the point — a handler that sets nothing should produce a
page a crawler reads correctly, not one with no canonical and an accidental
`index` in staging.

**Set `NoIndex: true` in every environment that is not production.** A staging
deploy indexed alongside production splits its own ranking and is tedious to
undo.

`Canonical` may be a path; `BaseURL` is prepended. A relative canonical is
ignored by some crawlers and a wrong absolute one is worse than none.

## A base URL per request

A multi-tenant application serves each tenant on its own host —
`acme.example.com`, `feedback.acme.com` — and a canonical resolved against
`APP_URL` sends every tenant's pages to the platform's host. `PerRequest`
adjusts a copy of the defaults for each request:

```go
&seo.Provider{Configure: func(d *seo.Defaults, _ *app.ConfigContext) {
    d.PerRequest = func(r *http.Request, d *seo.Defaults) {
        if t, ok := tenants.FromRequest(r); ok {
            d.BaseURL = t.PrimaryURL() // the verified custom domain, if any
            d.SiteName = t.Name
            d.NoIndex = d.NoIndex || !t.Indexable
        }
    }
}}
```

`Share`, `Middleware`, `seo.AbsoluteURL(c, path)` and — when `Sitemap.BaseURL`
is not set — the sitemap and `robots.txt` all read the adjusted copy.

The request's own `Host` is **not** used by default. It is whatever the client
sent, so copying it into a canonical lets anybody choose your canonical host.
Set `BaseURL` to a host your application knows it serves.

## Keeping a page out of search

```go
a.Router().Get("/login", auth.ShowLogin).UseBefore(seo.NoIndex())
a.Router().Group("/reset-password").UseBefore(seo.NoIndex())
```

`seo.NoIndex()` makes the head say `noindex,follow` whatever the handler's
`Meta` asks for, and sets `X-Robots-Tag: noindex` for responses that have no
head. `seo.MarkNoIndex(c)` does the same from inside a handler, and
`Meta{NoIndex: true}` for one `Share`. Sign-in, sign-up, password-reset,
verification and unsubscribe pages want it. `Defaults.NoIndex` still wins, so
outside production every page is `noindex,nofollow`.

## Languages, feeds and articles

```go
seo.Share(c, seo.Meta{
    Title:     article.Title,
    Canonical: "/de/hilfe/" + article.Slug,
    Alternates: []seo.Alternate{
        {Hreflang: "en", Href: "/en/help/" + article.SlugEN},
        {Hreflang: "de", Href: "/de/hilfe/" + article.Slug},
        {Hreflang: "x-default", Href: "/en/help/" + article.SlugEN},
    },
    Links: []seo.Link{{Rel: "alternate", Type: "application/atom+xml",
        Title: "Changelog", Href: "/changelog.atom"}},
    Type:          "article",
    PublishedTime: article.PublishedAt,
    ModifiedTime:  article.UpdatedAt,
    Image:         article.Cover, ImageWidth: 1200, ImageHeight: 630,
    ImageAlt:      article.CoverAlt,
    SiteName:      workspace.Name,
    Locale:        "de_DE",
})
```

`Alternates` become `<link rel="alternate" hreflang>`; list every language,
this page's own included, and `x-default`, because hreflang that is not
reciprocated is ignored. A sitemap `URL` takes the same `Alternates` and
writes them as `xhtml:link`. `article:published_time` and
`article:modified_time` are written only when `Type` is `"article"`. Every
href is made absolute like `Canonical`, and every attribute is escaped.

## JSON-LD without a schema.org model

```go
seo.Meta{JSONLD: []any{
    map[string]any{
        "@context": "https://schema.org",
        "@type":    "Person",
        "name":     user.Name,
        "url":      baseURL + "/@" + user.Handle,
    },
}}
```

Each value is marshalled into its own `<script type="application/ld+json">`.
This package does **not** model schema.org — pass your own structs or a map,
so a new schema type never waits on a release here.

`JSONLD` escapes so a value cannot break out of the script element — there is
a test named for exactly that, because `</script>` inside a string is the one
way this becomes an XSS hole rather than a formatting bug.

For the types most public pages need there are small builders, which marshal
to a complete object, `@context` included, through the same escaping:

```go
JSONLD: []any{
    seo.Breadcrumbs([]seo.Crumb{
        {Name: "Help", URL: seo.AbsoluteURL(c, "/help")},
        {Name: topic.Name, URL: seo.AbsoluteURL(c, "/help/"+topic.Slug)},
        {Name: article.Title},
    }),
    seo.Article{Type: "TechArticle", Headline: article.Title, URL: canonical,
        Published: article.PublishedAt, Modified: article.UpdatedAt,
        Authors: []seo.Person{{Name: author.Name}}},
}
```

`Organization`, `WebSite` (with a `SearchURL` for the site search box),
`Article` (`Type` `"TechArticle"`, `"BlogPosting"`, `"NewsArticle"`),
`DiscussionForumPosting` (votes and replies), `ItemList` and `Person`. Each has
`Extra` for a property it does not name. Make their URLs absolute —
`seo.AbsoluteURL(c, path)` resolves against the request's base.

Attribute values are escaped too. A name containing a quote produces a
correct tag, not a broken one.

## Sitemaps that do not load your table into memory

```go
type Source interface {
    Name() string                                              // "profiles"
    Count(ctx context.Context) (int, error)
    Page(ctx context.Context, offset, limit int) ([]URL, error)
}
```

Paginating rather than returning a slice is the whole contract: a sitemap for
a million profiles must not become a million-element slice, and the
50,000-URL limit per file means it never has to.

What gets served:

| Path | Contents |
|---|---|
| `/sitemap.xml` | Every URL while they fit in one file, an index of shards once they do not |
| `/sitemap/profiles-1.xml` | One shard of one source |
| `/robots.txt` | `Robots`, rendered |

The shards keep serving whether or not the index names them, so a crawler
that fetched one before the site changed shape is never sent to a 404.

An empty source serves an **empty sitemap, not a 404** — a source with nothing
in it yet is a normal state, and a 404 on a submitted sitemap URL is reported
as an error for as long as it lasts.

`CacheTTL` bounds staleness. Leave it zero in development, where a cached
sitemap is only confusing.

### `robots.txt`

```go
Robots: seo.Robots{
    Disallow: []string{"/admin", "/api/"},
    Allow:    []string{"/api/public"},
    Groups:   []seo.RobotsGroup{{UserAgents: []string{"GPTBot", "CCBot"}, Disallow: []string{"/"}}},
    PerRequest: func(r *http.Request, robots *seo.Robots) {
        if !indexable(r.Host) {
            robots.DisallowAll = true
        }
    },
},
```

A crawler obeys only the most specific group that names it, so a group
replaces the `*` rules for its agents rather than adding to them. `DisallowAll`
leaves the groups out, because a group naming Googlebot would otherwise let it
back into a host that is meant to be closed. `PerRequest` works on a copy.

### Mounting the routes behind your own middleware

`Provider.Sitemap` mounts the three routes with no route middleware. When a
source needs something a middleware sets up — the tenant a request is for, a
transaction bound to it — leave `Provider.Sitemap` nil and mount the handlers
yourself:

```go
sitemap := &seo.Sitemap{Sources: storefrontSources(a), Robots: robots}
h := sitemap.Handlers(a)
a.Router().Get(seo.RobotsPath, site, h.Robots)
a.Router().Get(seo.SitemapPath, site, live, h.Sitemap)
a.Router().Get(seo.ShardPath, site, live, h.Shard)
```

Each handler reads the request as the middleware before it left it, so a
source's `ctx` carries what they bound, and a middleware that answers keeps the
handler from running. Give `robots.txt` fewer middleware than the sitemap: a
host that is closed should still answer it, with `DisallowAll` from
`Robots.PerRequest`, because a crawler reads a missing `robots.txt` as
permission for everything. A host `PerRequest` closes names no sitemap of its
own; a `DisallowAll` set on the `Robots` itself keeps each host's line.

**`Sources` is a function, not a field**, because a source almost always needs
a repository, a repository needs a connection, and neither exists where a
provider literal is written — `LoadProviders` runs before anything is
registered. Assign `Sitemap.Sources` directly only for a source that needs
nothing, like a fixed list of static pages.

## Slugs

```go
seo.Slugify("Hello, World!", 60)          // "hello-world"

slug, err := seo.UniqueSlug(ctx, title, "launch", 60,
    func(ctx context.Context, s string) (bool, error) {
        return repo.SlugTaken(ctx, s)
    })
```

`Slugify` truncates on a **word boundary**, so a long title becomes a
readable slug rather than one ending mid-word.

`UniqueSlug` appends a suffix until the `taken` callback says the slug is
free, is **bounded** so a broken callback cannot loop forever, propagates a
lookup error rather than guessing, and falls back to the supplied word when a
title yields nothing — which happens for a title that is entirely emoji or
entirely punctuation.

Make `taken` return true for **reserved** slugs as well as taken ones. A slug
is derived rather than typed, so no validator can reject it, and a reserved
word reaches the database as a constraint violation at insert time — long
after the person has finished writing.

## Feeds: `seo/feed`

```go
a.Router().Get("/changelog.atom", feed.Atom(func(c app.Context) (feed.Feed, error) {
    f := feed.Feed{
        Title:   workspace.Name + " changelog",
        Link:    seo.AbsoluteURL(c, "/changelog"),
        FeedURL: seo.AbsoluteURL(c, "/changelog.atom"),
    }
    for _, e := range entries {
        f.Items = append(f.Items, feed.Item{Title: e.Title, Link: seo.AbsoluteURL(c, "/changelog/"+e.Slug),
            Published: e.PublishedAt, Updated: e.UpdatedAt, Content: e.HTML})
    }
    return f, nil
}))
```

`feed.RSS` and `feed.Atom` serve one `Feed` as RSS 2.0
(`application/rss+xml`) or Atom 1.0 (`application/atom+xml`); `Feed.RSS()` and
`Feed.Atom()` return the bytes. Every value is escaped by `encoding/xml`, HTML
content included, and a character XML cannot carry is replaced rather than
written. An item's `ID` must never change, or readers show it again as new —
it defaults to its `Link`. Announce the feed with a `Meta.Links` entry.

## Redirects for moved pages

```go
a.Router().Use(seo.Redirects(func(ctx context.Context, host, path string) (string, bool) {
    return slugHistory.Lookup(ctx, host, path) // your table
}))
```

`Redirects` answers **301** when a GET or HEAD would otherwise be a 404 and the
lookup knows where the path went — a renamed slug, an article moved to another
topic. It runs after routing rather than before, so a route that answers is
never looked up (the lookup costs nothing on a request that succeeds, and a
new page reusing an old path wins over its history), and it watches the
response rather than the routing table, so a matched route whose handler
answers `c.NotFound()` is covered as well as a path no route matches. `host`
is lower-case without a port, the query string is carried over, and a target
equal to the request's path is ignored. The application owns the history; this
package adds no table.

## Checking that pages render on the server

`inertia.SSRPageCheck` is an opt-in health check that requests a real page
through the application and reports **degraded** when the document lacks
`data-server-rendered="true"` — the fallback that answers 200:

```go
a.HealthChecker().RegisterCheck("ssr:help",
    inertia.SSRPageCheck(a, inertia.SSRPage{Path: "/help", Host: "acme.example.com"}))
```

## Reading somebody else's metadata: `seo/opengraph`

The rest of this module emits Open Graph tags for your pages. This reads them
from theirs, so a submitted link can be shown as a card rather than as a URL:

```go
fetcher := opengraph.New(opengraph.Options{})
preview, err := fetcher.Fetch(ctx, submittedURL)
// preview.Title, .Description, .Image, .SiteName, .Type, and .URL after redirects
```

A page with no metadata returns an empty `Preview` and **no error** — that is
an ordinary page, and the caller shows the URL it would have shown anyway.

### Fetching a URL somebody typed

Fetching a URL somebody typed means making a request from inside your network
to a destination they chose. Four things, and the first is the one most
implementations get wrong:

- **The address is checked at dial time, not before.** A hostname is not a
  destination. Resolving a name, checking the result, and then handing the
  *name* to a dialer leaves a window in which the dialer's own lookup returns
  something else — a DNS rebind. The check runs in `net.Dialer.Control`, after
  resolution and before connect, on the address the socket will actually use,
  so there is no second lookup to race.
- **Every redirect hop is checked**, because each one dials again. A public
  URL that redirects to `http://169.254.169.254` is the ordinary shape of this
  attack, and that address returns cloud credentials on AWS, GCP, Azure and
  DigitalOcean.
- **Connections are not pooled.** A reused connection was checked when it was
  first dialled, and the next fetch to that host would skip `Control`
  entirely.
- **`http` and `https` only**, with a byte cap, a timeout and a redirect cap —
  a URL that streams forever is as effective as one that reaches somewhere
  private.

Blocked: loopback, private, link-local, unspecified, multicast, CGNAT, NAT64,
the reserved and documentation ranges, and IPv4-mapped IPv6 forms of all of
them — `::ffff:127.0.0.1` is loopback, and every `Is…` predicate answers false
for it until it is unmapped.

`AllowPrivateAddresses` turns the guard off, and exists so this package's own
tests can reach an `httptest` server. There is no way to allow a single
address, because then the dangerous setting would be the one you reach by
narrowing a safe one.

### What it does not do

It does not run JavaScript, so a page that writes its own meta tags from a
script unfurls to whatever is in the served HTML — which is what every other
unfurler sees, and why sites that care ship the tags server-side.

It adds **no modules**: `golang.org/x/net` was already in this module's graph,
and the parser is a tokenizer that stops at `</head>` rather than a tree.

## Limitations

No OG image generation, no locale-prefixed routing, no IndexNow, no AMP. Each
is a project rather than a feature. Hreflang is declared (`Meta.Alternates`,
`URL.Alternates`) but which pages are translations of which is the
application's to know.

## Testing

```bash
go test ./...
GOWORK=off go test ./...   # as a published module
```

Notable cases: metadata escapes its attribute values, JSON-LD cannot break
out of the script element, `NoIndex` overrides whatever a page asks for, a
canonical follows the request's base and never its raw `Host`, an empty source
is not a 404, shards appear at the limit, an unknown source or page is refused
rather than served empty, a closed host's `robots.txt` lets no group back in,
feeds parse back to the values they were given, and a redirect is looked up
only for a 404.
