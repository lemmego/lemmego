## When to use this skill

When a page needs a title, a description, Open Graph tags, JSON-LD, a sitemap,
a feed, a redirect for a changed slug, or a slug — or must stay out of search.

## Render the head in Go, not in the page component

**Metadata emitted by a page component disappears exactly when you cannot see
that it has.**

Inertia falls back to the client-rendered container on any SSR error. On that
path the head it would have produced is empty — so a `<Head>` in a React page
renders nothing, while the page still answers **200** and still looks correct
to a person. Only a crawler notices, and only weeks later.

Rendering the head in Go makes it independent of the Node process: correct on a
cold boot, with SSR down, during a deploy, and with Node not installed at all.

    seo.Share(c, seo.Meta{
        Title:       post.Title,
        Description: post.Excerpt,
        Canonical:   "/posts/" + post.Slug,
    })

Leave the page component owning `document.title` for client-side navigation,
and nothing else.

This is why `seo.Middleware()` and the `seoHead` template key exist. If you
find yourself adding a `<Head>` with the same values, delete one of them — and
delete the client-side one.

## `Defaults` fills what a page leaves empty

Set the site name, the fallback description and the default image once, and a
page supplies only what differs. A page that sets nothing still emits a
complete head rather than a partial one.

The provider resolves `*seo.Defaults` at boot from the application's own
configuration — `BaseURL` from `APP_URL`, `SiteName` from `APP_NAME`, `NoIndex`
outside production — then non-empty fields of `Provider.Defaults`, then
`Provider.Configure`. Do not read `APP_URL` yourself to fill them.

## One host per tenant: `Defaults.PerRequest`

A canonical resolved against `APP_URL` sends every tenant's pages to the
platform's host. Set `PerRequest` in `Configure` and fill the request's copy:

    d.PerRequest = func(r *http.Request, d *seo.Defaults) {
        if t, ok := tenantFor(r); ok {
            d.BaseURL, d.SiteName = t.PrimaryURL(), t.Name
        }
    }

When the sitemap's sources need the tenant's middleware (its lookup, a
transaction bound to it), leave `Provider.Sitemap` nil and mount
`sitemap.Handlers(a)` yourself — `seo.RobotsPath`, `seo.SitemapPath`,
`seo.ShardPath` — behind that middleware, with `robots.txt` behind fewer of it
so a closed host still answers `DisallowAll`.

Never copy `r.Host` in unchecked — it is whatever the client sent. `Share`,
`Middleware`, `seo.AbsoluteURL(c, path)` and the sitemap (when
`Sitemap.BaseURL` is nil) all read the adjusted copy. Build JSON-LD and feed
URLs with `seo.AbsoluteURL`, not by concatenating `APP_URL`.

## Pages that must not be indexed

`seo.NoIndex()` as route middleware (`.UseBefore(seo.NoIndex())`) on sign-in,
sign-up, password-reset, verification and unsubscribe routes: the head says
`noindex,follow` whatever the handler shares, and `X-Robots-Tag: noindex` is
set. `seo.MarkNoIndex(c)` from a handler that decides itself (an empty
listing, a tenant not opted in); `Meta{NoIndex: true}` for one page. A page
that does nothing is `index,follow` in production — the default, not a
decision.

## JSON-LD without a schema.org model

    seo.JSONLD(map[string]any{
        "@context": "https://schema.org",
        "@type":    "Person",
        "name":     user.Name,
    })

It returns `template.HTML` and escapes for a `<script>` context, which is not
the same as HTML escaping — a `</script>` inside a string value would
otherwise end the block. Do not build the JSON yourself with `fmt.Sprintf`.

For the common types there are small builders that marshal through the same
escaping, `@context` included: `seo.Breadcrumbs([]seo.Crumb{…})`,
`seo.Organization`, `seo.WebSite` (with `SearchURL`), `seo.Article` (`Type`:
`"TechArticle"`, `"BlogPosting"`), `seo.DiscussionForumPosting`,
`seo.ItemList`, `seo.Person`, each with `Extra`. For anything else pass a map:
the package does not model schema.org, and that is deliberate.

## Languages, articles, feeds

`Meta.Alternates` (hreflang, list every language and `x-default`),
`Meta.Links` (announce an RSS/Atom feed), `Type: "article"` with
`PublishedTime`/`ModifiedTime`, `ImageWidth`/`ImageHeight`/`ImageAlt`, and
`SiteName`/`Locale` per page. `seo.URL.Alternates` writes `xhtml:link` in the
sitemap. Feeds come from `lemmego.org/seo/feed`: `feed.Atom(build)` and
`feed.RSS(build)` handlers over one `feed.Feed`; never template XML by hand.

## robots.txt

`Robots.Groups` for named crawlers (a group replaces the `*` rules for its
agents), `Robots.PerRequest` to close one host (`robots.DisallowAll = true`).
`DisallowAll` drops the groups so none lets a crawler back in.

## Changed slugs

`a.Router().Use(seo.Redirects(lookup))` 301s a GET that would 404 when your
lookup knows where the path went. It runs after routing, so keep the history
in your own table and do not look it up in handlers.

## Sitemaps do not load the table into memory

Stream them. `NewPages(lastMod, paths...)` covers the static set; a large
dynamic set is produced by iterating rather than by building one slice, because
a sitemap of a million URLs is a million rows and the naive version is an
out-of-memory error on a cron job nobody watches.

## Slugs

    slug := seo.Slugify(title, 60)
    slug, err := seo.UniqueSlug(ctx, title, fallback, 60, exists)

`UniqueSlug` takes an existence check, so uniqueness is decided against your
table rather than guessed. `ErrNoSlug` means neither the title nor the fallback
yields anything usable — a title of only punctuation or only emoji — so handle
it rather than storing an empty string.

Store the slug. Re-deriving it on read means a renamed title silently breaks
every existing link.

## Server rendering

A page that falls back to client rendering answers 200 with an empty body for
crawlers. Register `inertia.SSRPageCheck(a, inertia.SSRPage{Path: "/"})` with
`a.HealthChecker().RegisterCheck` for a public page or two: it reports
degraded when the document lacks `data-server-rendered="true"`.

## Limits

No locale-prefixed routing (`/fr/...`): `i18n` resolves a locale without
redirects; a URL prefix needs every redirect in the application to re-prefix
itself, and a `Location` rewriter that mishandles a cross-origin target is an
open redirect. Hreflang alternates are declared, but which pages translate
which is the application's to know.

`seo/opengraph` reads **somebody else's** metadata, for link previews. Do not
confuse it with emitting your own.

## Check first

`search-docs` section `seo`, `module-api` on `seo`.
