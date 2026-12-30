---
title: SEO
type: docs
prev: docs/search/
next: docs/payments/
weight: 134
sidebar:
  open: true
---

`lemmego/seo` gives you meta tags, JSON-LD, sitemaps, `robots.txt`, RSS and
Atom feeds, redirects for moved pages and slugs. The document head is rendered
**in Go**, which is what keeps it correct when server-side rendering fails.

```go
func Show(c app.Context) error {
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

## Install

```shell
go get lemmego.org/seo
```

## Why the head is rendered in Go

{{< callout type="warning" >}}
**Metadata emitted by a page component disappears exactly when you cannot see
that it has.**

Inertia falls back to the client-rendered container on any SSR error. On that
path the head it would have produced is empty — so a `<Head>` in your React
page renders nothing, while the page still answers **200** and still looks
correct to a person. Only a crawler notices, and only weeks later.
{{< /callout >}}

Rendering the head in Go makes it independent of the Node process, so it is
correct on a cold boot, with SSR down, mid-deploy, and with Node not installed
at all. With the SSR process stopped, a page's body degrades to client
rendering while its title, canonical URL and JSON-LD all survive.

Leave your page component owning `document.title` for client-side navigation,
and nothing else.

## Register the provider

```go
// app.Lazy builds the provider once the application's configuration is
// read, so the sitemap's URL can come from APP_URL.
app.Lazy(func(c *app.ConfigContext) app.Provider {
    return &seo.Provider{
        Defaults: seo.Defaults{SiteName: "Example"},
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

The defaults start from the application's own configuration: `BaseURL` is
`APP_URL`, `SiteName` is `APP_NAME`, and `NoIndex` is on unless `APP_ENV` is
`production`. A non-empty field of `Provider.Defaults` replaces one of those,
and a `Configure` hook has the last word:

```go
&seo.Provider{
    Configure: func(d *seo.Defaults, c *app.ConfigContext) {
        d.TwitterSite = "@example"
    },
}
```

The result is published as `*seo.Defaults`; read it with
`app.Lookup[*seo.Defaults](a)`.

One line in the Inertia root template, **above** `{{ .inertiaHead }}`:

```gohtml
{{ .seoHead }}
{{ .inertiaHead }}
```

Then register `seo.Middleware()` after the session middleware, so a handler
that forgets to call `Share` still emits a title, a canonical URL and the
right robots directive rather than nothing.

## Defaults

The zero `Meta` still renders a title, a canonical URL and a robots directive,
so a handler that sets nothing produces a page a crawler reads correctly
rather than one with no canonical and an accidental `index` in staging.

{{< callout type="warning" >}}
**Set `NoIndex: true` in every environment that is not production.** A staging
deploy indexed alongside production splits its own ranking and is tedious to
undo.

One consequence for your tests: outside production every page reports
`noindex` whatever its `Meta` asked for, so assert `Meta` values where they
are set rather than against the rendered head.
{{< /callout >}}

`Canonical` may be a path; `BaseURL` is prepended. An already-absolute value is
left alone, so an image on a CDN domain survives.

## A base URL per host

A canonical URL tells a search engine which address is the real one for a
page. If you serve several hosts from one application — a subdomain per
customer, custom domains — a canonical resolved against `APP_URL` sends every
one of those pages to your platform's host, and the customer's own address
never ranks.

Give the defaults a `PerRequest` hook. It gets a copy of the defaults for each
request, and whatever you set applies to that request only:

```go
&seo.Provider{
    Configure: func(d *seo.Defaults, _ *app.ConfigContext) {
        d.PerRequest = func(r *http.Request, d *seo.Defaults) {
            tenant, ok := tenants.FromRequest(r)
            if !ok {
                return // the platform's own pages keep APP_URL
            }
            d.BaseURL = tenant.PrimaryURL() // "https://feedback.acme.com"
            d.SiteName = tenant.Name
        }
    },
}
```

Every page now gets a canonical, an `og:url` and an `og:site_name` for the
host it was served on, including the pages that never call `Share`. The
sitemap and `robots.txt` use the same base unless you set `Sitemap.BaseURL`.

When you need an absolute URL yourself — inside JSON-LD or a feed —
`seo.AbsoluteURL(c, "/changelog")` resolves it against the same base.

{{< callout type="warning" >}}
Don't copy `r.Host` into `BaseURL` without checking it. The `Host` header is
whatever the client sent, so anybody could choose your canonical host. Set the
base to a host your application knows it serves, and leave the default alone
otherwise.
{{< /callout >}}

## Keeping a page out of search

Some pages are worth nothing in a search result: sign-in, sign-up, password
reset, email verification, unsubscribe links. Put `seo.NoIndex()` in front of
their routes:

```go
a.Router().Get("/login", auth.ShowLogin).UseBefore(seo.NoIndex())
a.Router().Group("/reset-password").UseBefore(seo.NoIndex())
```

Their head says `noindex,follow` whatever the handler shares, so they stay out
of results while their links are still followed, and the response carries
`X-Robots-Tag: noindex` for answers that have no head at all.

If a handler decides for itself — an empty listing, a customer who has not
opted in to search — call `seo.MarkNoIndex(c)`, or set `NoIndex: true` on the
`Meta` you share. Outside production every page is `noindex,nofollow` anyway,
because `Defaults.NoIndex` wins.

## Languages, articles and images

If a page exists in several languages, list every version in `Alternates`,
this one included, plus `x-default` for readers whose language you don't
have. Search engines ignore an alternate that the other page doesn't list
back, so every version should share the same list:

```go
seo.Share(c, seo.Meta{
    Title:     article.Title,
    Canonical: "/de/hilfe/installieren",
    Alternates: []seo.Alternate{
        {Hreflang: "en", Href: "/en/help/installing"},
        {Hreflang: "de", Href: "/de/hilfe/installieren"},
        {Hreflang: "x-default", Href: "/en/help/installing"},
    },
    Locale: "de_DE",
})
```

Each one becomes `<link rel="alternate" hreflang="…">`, with its path made
absolute like the canonical. A sitemap entry takes the same list as
`seo.URL{Alternates: …}` and writes it as `xhtml:link`.

For an article, set `Type: "article"` and its dates, and describe its image so
a shared link shows it straight away:

```go
seo.Meta{
    Type:          "article",
    PublishedTime: post.PublishedAt,
    ModifiedTime:  post.UpdatedAt,
    Image:         post.CoverURL,
    ImageWidth:    1200,
    ImageHeight:   630,
    ImageAlt:      post.CoverAlt,
    SiteName:      workspace.Name,
}
```

`article:published_time` and `article:modified_time` are written only for
`Type: "article"`. `SiteName` and `Locale` on a `Meta` override the defaults
for that page.

`Links` adds any other `<link>`; announce a feed with it:

```go
Links: []seo.Link{{Rel: "alternate", Type: "application/atom+xml",
    Title: "Changelog", Href: "/changelog.atom"}},
```

## JSON-LD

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

This package does not model schema.org. Pass your own structs or a map, so a
schema type it has never heard of needs no release here.

Values are escaped so they cannot break out of the script element — a
`</script>` inside a string would otherwise be an XSS hole rather than a
formatting bug.

### Builders for common types

For the types most public pages need, you don't have to write the map. Each
builder produces a complete object, `@context` included, and goes through the
same escaping:

```go
seo.Meta{JSONLD: []any{
    seo.Breadcrumbs([]seo.Crumb{
        {Name: "Help", URL: seo.AbsoluteURL(c, "/help")},
        {Name: topic.Name, URL: seo.AbsoluteURL(c, "/help/"+topic.Slug)},
        {Name: article.Title}, // the current page needs no URL
    }),
    seo.Article{
        Type:      "TechArticle",
        Headline:  article.Title,
        URL:       seo.AbsoluteURL(c, "/help/"+topic.Slug+"/"+article.Slug),
        Published: article.PublishedAt,
        Modified:  article.UpdatedAt,
        Authors:   []seo.Person{{Name: author.Name}},
    },
}}
```

| Builder | Use it for |
|---|---|
| `seo.Breadcrumbs([]seo.Crumb)` | The trail search results show in place of the URL |
| `seo.Organization` | The business behind the site: name, logo, profiles elsewhere |
| `seo.WebSite` | The site itself; `SearchURL` with `{search_term_string}` offers a search box |
| `seo.Article` | `Type` `"Article"`, `"TechArticle"`, `"BlogPosting"` or `"NewsArticle"` |
| `seo.DiscussionForumPosting` | A post on a forum or a feedback board, with its votes and replies |
| `seo.ItemList` | An ordered list of things on one page |
| `seo.Person` | An author |

Each has an `Extra` map for a property it doesn't name. Write absolute URLs,
because nothing resolves a relative one inside structured data.

## Sitemaps

```go
type Source interface {
    Name() string                                              // "profiles"
    Count(ctx context.Context) (int, error)
    Page(ctx context.Context, offset, limit int) ([]URL, error)
}
```

`Page` paginates rather than returning a slice, so a sitemap for a million
profiles never becomes a million-element slice. The 50,000-URL limit per file
means it never needs to.

| Path | Contents |
|---|---|
| `/sitemap.xml` | Every URL while they fit in one file, an index of shards once they don't |
| `/sitemap/profiles-1.xml` | One shard of one source |
| `/robots.txt` | `Robots`, rendered |

The shards keep answering whether or not `/sitemap.xml` names them, so a
crawler that fetched one before your site changed shape never gets a 404.

An empty source serves an **empty sitemap rather than a 404**, because a
source with nothing in it yet is a normal state, and a 404 on a submitted
sitemap URL is reported as an error for as long as it lasts.

`Sources` is a function rather than a field because a source needs a
repository, a repository needs a connection, and neither exists where a
provider literal is written — `LoadProviders` runs before anything is
registered.

### A sitemap per host

A multi-tenant application serves one sitemap per host. Set `BaseURL` and
each request's sitemap is built against the base it returns, in place of
`Defaults.BaseURL`:

```go
Sitemap: &seo.Sitemap{
    BaseURL: func(c app.Context) string {
        tenant, ok := provider.Selected(c)
        if !ok {
            return "" // the boot-time base
        }
        return portalURL(tenant)
    },
},
```

A source can then return relative `Loc`s, such as `/posts/hello`, and each
request makes them absolute against its own host. `robots.txt` names that
host's `/sitemap.xml` unless `Robots.SitemapURL` is set. A source reads the
tenant from the context it is given, so `Count` and `Page` list only that
tenant's pages.

If you set `Defaults.PerRequest`, you don't need `Sitemap.BaseURL` as well: the
sitemap uses the base `PerRequest` gives.

### Behind your own middleware

`Provider.Sitemap` mounts its three routes with no route middleware. If your
sources need something a middleware sets up — the tenant a request is for, or
a transaction bound to it so that row-level security lets your queries see
that tenant's rows — leave `Provider.Sitemap` nil and mount the handlers
yourself:

```go
sitemap := &seo.Sitemap{Sources: storefrontSources(a), Robots: robots}
h := sitemap.Handlers(a)
a.Router().Get(seo.RobotsPath, site, h.Robots)
a.Router().Get(seo.SitemapPath, site, live, h.Sitemap)
a.Router().Get(seo.ShardPath, site, live, h.Shard)
```

Each handler sees the request as your middleware left it, so the `ctx` your
sources get carries what the middleware bound, and a middleware that answers
the request itself stops the handler from running. Give `robots.txt` fewer
middleware than the sitemap: a host you have closed should still answer it,
with `DisallowAll`, because a crawler reads a missing `robots.txt` as
permission for everything.

### `robots.txt`

`robots.txt` tells crawlers which paths to leave alone. Rules in `Disallow` and
`Allow` apply to every crawler; `Groups` give particular crawlers rules of their
own:

```go
Robots: seo.Robots{
    Disallow: []string{"/settings", "/api/"},
    Allow:    []string{"/api/docs"},
    Groups: []seo.RobotsGroup{
        {UserAgents: []string{"GPTBot", "CCBot"}, Disallow: []string{"/"}},
    },
},
```

A crawler follows only the most specific group that names it, so a group
replaces the rules for every crawler rather than adding to them. Repeat the
paths it should still avoid.

To close one host entirely — a customer who hasn't opted in, a preview
domain — set `DisallowAll` from `PerRequest`, which works on a copy for each
request:

```go
PerRequest: func(r *http.Request, robots *seo.Robots) {
    if !indexable(r.Host) {
        robots.DisallowAll = true
    }
},
```

`DisallowAll` leaves your groups out, because a group naming Googlebot would
otherwise let it back in. A host you close this way doesn't name its own
sitemap either, since that is usually closed too. A `SitemapURL` you set is
kept.

## Feeds

A feed is a list of your latest entries that a reader app checks for you.
`lemmego.org/seo/feed` writes RSS 2.0 and Atom 1.0 from one description, so
you can offer both:

```go
import "lemmego.org/seo/feed"

func changelogFeed(c app.Context) (feed.Feed, error) {
    entries, err := changelog.Latest(c.RequestContext(), 50)
    if err != nil {
        return feed.Feed{}, err
    }
    f := feed.Feed{
        Title:   "Changelog",
        Link:    seo.AbsoluteURL(c, "/changelog"),
        FeedURL: seo.AbsoluteURL(c, "/changelog.atom"),
    }
    for _, e := range entries {
        f.Items = append(f.Items, feed.Item{
            Title:     e.Title,
            Link:      seo.AbsoluteURL(c, "/changelog/"+e.Slug),
            Published: e.PublishedAt,
            Updated:   e.UpdatedAt,
            Content:   e.HTML,
        })
    }
    return f, nil
}

a.Router().Get("/changelog.atom", feed.Atom(changelogFeed))
a.Router().Get("/changelog.rss", feed.RSS(changelogFeed))
```

The handlers answer with `application/atom+xml` and `application/rss+xml`.
If you want the bytes instead, call `f.Atom()` or `f.RSS()`.

Every value is escaped, the HTML in `Content` and `Summary` included, and a
character XML can't carry is replaced rather than breaking the feed. Keep an
item's `ID` stable — it defaults to its `Link` — or readers show it again as
new. Then announce the feed on your pages with a `Meta.Links` entry.

## Redirecting a changed slug

When you rename a post or move an article to another topic, its old URL stops
working, and so do the links and the ranking it had. Keep a history of old
paths in your own table and give `seo.Redirects` a lookup over it:

```go
a.Router().Use(seo.Redirects(func(ctx context.Context, host, path string) (string, bool) {
    return slugHistory.Find(ctx, host, path) // "/posts/new-name", true
}))
```

When a `GET` or `HEAD` would answer 404 and your lookup knows where the path
went, the visitor gets a **301** to the new URL, with the query string carried
over. The target can be a path or an absolute URL on another host.

The lookup runs after routing, only for a 404, so it costs nothing on requests
that succeed, and a new page that reuses an old path wins over its history. It
covers a path no route matches and a route whose handler answers
`c.NotFound()` — the usual case for a renamed slug. `host` is lower case
without a port, so you can keep one history per customer. A row that points at
its own path is ignored rather than looping.

## Slugs

```go
seo.Slugify("Hello, World!", 60)          // "hello-world"

slug, err := seo.UniqueSlug(ctx, title, "launch", 60,
    func(ctx context.Context, s string) (bool, error) {
        return repo.SlugTaken(ctx, s)
    })
```

`Slugify` truncates on a **word boundary**, so a long title becomes a readable
slug rather than one ending mid-word.

`UniqueSlug` appends a suffix until the `taken` callback says the slug is free,
is **bounded** so a broken callback cannot loop forever, propagates a lookup
error rather than guessing, and falls back to the supplied word when a title
yields nothing.

{{< callout type="info" >}}
Make `taken` return true for **reserved** slugs as well as taken ones. A slug
is derived rather than typed, so no validator can reject it, and a reserved
word reaches the database as a constraint violation at insert time — long
after the person has finished writing.
{{< /callout >}}

## Unfurling a link: `seo/opengraph`

```go
fetcher := opengraph.New(opengraph.Options{})
preview, err := fetcher.Fetch(ctx, submittedURL)
// preview.Title, .Description, .Image, .SiteName, .Type, and .URL after redirects
```

A page with no metadata returns an empty `Preview` and no error, since that is
an ordinary page — show the URL you would have shown anyway.

### SSRF protections

Fetching a URL somebody typed means making a request from inside your network
to a destination they chose. These are the protections that make it safe, and
they are worth knowing if you ever write something similar yourself.

- **The address is checked at dial time, not before.** A hostname is not a
  destination. Resolving a name, checking the result, and then handing the
  *name* to a dialer leaves a window in which the dialer's own lookup returns
  something else — a DNS rebind. The check runs in `net.Dialer.Control`, after
  resolution and before connect.
- **Every redirect hop is checked**, because each one dials again. A public URL
  that redirects to `http://169.254.169.254` is the ordinary shape of this
  attack, and that address returns cloud credentials on AWS, GCP, Azure and
  DigitalOcean.
- **Connections are not pooled.** A reused connection was checked when it was
  first dialled, and the next fetch to that host would skip `Control` entirely.
- **`http` and `https` only**, with a byte cap, a timeout and a redirect cap.

Blocked: loopback, private, link-local, unspecified, multicast, CGNAT, NAT64,
the reserved and documentation ranges, and IPv4-mapped IPv6 forms of all of
them — `::ffff:127.0.0.1` is loopback, and every `Is…` predicate answers false
for it until it is unmapped.

It does not run JavaScript, so a page that writes its own meta tags from a
script unfurls to whatever is in the served HTML.

## Declaring the page's language

`og:locale` is emitted when it has a value. Set the site's fallback on the
provider:

```go
&seo.Provider{
    Defaults: seo.Defaults{
        BaseURL: "https://example.com",
        Locale:  "en_US",
    },
}
```

Open Graph wants `language_TERRITORY` with an underscore, not the hyphen a
language tag uses. `seo.OpenGraphLocale("en-US")` converts one for you.

If you have localized your application, you don't need to do anything else:
`Share` fills the per-page value from the request's own language, and your
default supplies the territory when it names the same language — so a reader
on `en` still gets `en_US`, and a reader on `fr` gets `fr`.

## Checking that pages render on the server

If server-side rendering fails in production, your pages still answer 200 and
look fine in a browser, but a crawler gets an empty document. Register a health
check for a public page or two and you'll see it as **degraded**:

```go
a.HealthChecker().RegisterCheck("ssr:help",
    inertia.SSRPageCheck(a, inertia.SSRPage{Path: "/help", Host: "acme.example.com"}))
```

See [watching a page in production](/docs/frontend/inertia#watching-a-page-in-production).

## Limitations

No Open Graph image generation, no locale-prefixed routing, no AMP.
`Alternates` declares which pages translate which, but knowing that is up to
your application.

## Next steps

- [Inertia](/docs/frontend/inertia) — where `{{ .seoHead }}` goes in the root
  template, and how SSR failure is detected.
- [Deployment](/docs/deployment/) — setting `APP_URL` so canonical URLs are
  right in production.
