package seo

import (
	"context"
	"errors"
	"html/template"
	"net/http"
	"strings"
	"testing"

	"lemmego.org/app"
	"lemmego.org/apptest"
	"lemmego.org/inertia"
)

// tenantBase is a PerRequest hook as a multi-tenant application writes one:
// a host it knows gets its own base and name, anything else keeps the
// boot-time defaults.
func tenantBase(r *http.Request, d *Defaults) {
	switch r.Host {
	case "acme.example.com":
		d.BaseURL = "https://feedback.acme.com"
		d.SiteName = "Acme"
		d.Locale = "de_DE"
	}
}

// headProbe answers with the head the request's Share calls left for the
// root template.
func headProbe(c app.Context) error {
	head, _ := inertia.GetTemplateData(c.RequestContext())[TemplateKey].(template.HTML)
	return c.JSON(app.M{"head": string(head)})
}

func headOf(t *testing.T, res *apptest.Response) string {
	t.Helper()
	head, _ := res.JSONValue("head").(string)
	return head
}

// A page that never calls Share still gets the canonical of the host it was
// served on, as the application names that host — not APP_URL's. This was
// FeatureShark's login page on every tenant: canonical to the platform's
// host, so a crawler folded every tenant's copy into one URL nobody served.
func TestTheCanonicalIsResolvedAgainstTheRequestsBase(t *testing.T) {
	a := apptest.New(t,
		apptest.WithProviders(&Provider{
			Defaults: Defaults{BaseURL: "https://platform.example.com", SiteName: "Platform", PerRequest: tenantBase},
		}),
		apptest.WithMiddlewares(Middleware()),
		apptest.WithRoutes(func(a app.App) {
			a.Router().Get("/login", headProbe)
			a.Router().Get("/posts/{slug}", func(c app.Context) error {
				Share(c, Meta{Title: "A post", Canonical: "/posts/" + c.Param("slug"), Image: "/og/post.png",
					Alternates: []Alternate{{Hreflang: "en", Href: "/posts/a"}}})
				return headProbe(c)
			})
			a.Router().Get("/absolute", func(c app.Context) error {
				return c.JSON(app.M{"url": AbsoluteURL(c, "/changelog")})
			})
		}),
	)

	tenant := headOf(t, a.Get("/login").Host("acme.example.com").Send().AssertStatus(200))
	for _, want := range []string{
		`<link rel="canonical" href="https://feedback.acme.com/login">`,
		`<meta property="og:site_name" content="Acme">`,
		`<meta property="og:locale" content="de_DE">`,
	} {
		if !strings.Contains(tenant, want) {
			t.Errorf("the tenant's head is missing %s\ngot:\n%s", want, tenant)
		}
	}
	if strings.Contains(tenant, "platform.example.com") {
		t.Errorf("the tenant's head names the platform's host:\n%s", tenant)
	}

	post := headOf(t, a.Get("/posts/a").Host("acme.example.com").Send().AssertStatus(200))
	for _, want := range []string{
		`href="https://feedback.acme.com/posts/a"`,
		`<meta property="og:image" content="https://feedback.acme.com/og/post.png">`,
		`<link rel="alternate" hreflang="en" href="https://feedback.acme.com/posts/a">`,
	} {
		if !strings.Contains(post, want) {
			t.Errorf("a page's own Share is missing %s\ngot:\n%s", want, post)
		}
	}

	// A host the application does not know keeps the boot-time base: the
	// request's own Host is never copied in.
	unknown := headOf(t, a.Get("/login").Host("evil.example.net").Send().AssertStatus(200))
	if !strings.Contains(unknown, `<link rel="canonical" href="https://platform.example.com/login">`) ||
		strings.Contains(unknown, "evil.example.net") {
		t.Errorf("an unknown host's head:\n%s", unknown)
	}

	a.Get("/absolute").Host("acme.example.com").Send().AssertStatus(200).
		AssertJSONPath("url", "https://feedback.acme.com/changelog")
}

// PerRequest works on a copy: one request's tenant never leaks into the
// defaults the next request starts from.
func TestPerRequestAdjustsACopy(t *testing.T) {
	d := Defaults{BaseURL: "https://platform.example.com", PerRequest: tenantBase}
	r, _ := http.NewRequest(http.MethodGet, "/", nil)
	r.Host = "acme.example.com"
	if got := d.ForRequest(r).BaseURL; got != "https://feedback.acme.com" {
		t.Fatalf("ForRequest.BaseURL = %q", got)
	}
	if d.BaseURL != "https://platform.example.com" {
		t.Fatalf("the shared defaults were changed to %q", d.BaseURL)
	}
	// And the provider carries the hook through from code.
	if got := (Defaults{}).merge(Defaults{PerRequest: tenantBase}); got.PerRequest == nil {
		t.Fatal("merge dropped PerRequest")
	}
}

// The sitemap and robots.txt follow the same hook when Sitemap.BaseURL is
// not set, so one hook serves canonicals and sitemaps.
func TestTheSitemapFollowsPerRequestWithoutItsOwnHook(t *testing.T) {
	a := apptest.New(t,
		apptest.WithProviders(&Provider{
			Defaults: Defaults{BaseURL: "https://platform.example.com", PerRequest: tenantBase},
			Sitemap:  &Sitemap{Sources: []Source{&fixedSource{name: "posts", urls: []URL{{Loc: "/posts/a"}}}}},
		}),
	)
	a.Get("/sitemap.xml").Host("acme.example.com").Send().AssertStatus(200).
		AssertSee("<loc>https://feedback.acme.com/posts/a</loc>")
	a.Get("/robots.txt").Host("acme.example.com").Send().AssertStatus(200).
		AssertSee("Sitemap: https://feedback.acme.com/sitemap.xml")
	a.Get("/sitemap.xml").Host("other.example.com").Send().AssertStatus(200).
		AssertSee("<loc>https://platform.example.com/posts/a</loc>")
}

// A route behind NoIndex says noindex,follow in its head and in a header,
// whether the head was shared before the middleware ran (seo.Middleware) or
// after it (the handler's own Share).
func TestNoIndexKeepsARouteOutOfSearch(t *testing.T) {
	a := apptest.New(t,
		apptest.WithEnv(map[string]string{"APP_ENV": "production"}),
		apptest.WithProviders(&Provider{Defaults: Defaults{BaseURL: "https://example.com"}}),
		apptest.WithMiddlewares(Middleware()),
		apptest.WithRoutes(func(a app.App) {
			a.Router().Get("/login", headProbe).UseBefore(NoIndex())
			a.Router().Get("/reset/{token}", func(c app.Context) error {
				Share(c, Meta{Title: "Reset your password", Robots: "index,follow"})
				return headProbe(c)
			}).UseBefore(NoIndex())
			a.Router().Get("/search", func(c app.Context) error {
				Share(c, Meta{Title: "Search"})
				MarkNoIndex(c)
				return headProbe(c)
			})
			a.Router().Get("/thanks", func(c app.Context) error {
				Share(c, Meta{Title: "Thanks", NoIndex: true})
				return headProbe(c)
			})
			a.Router().Get("/about", headProbe)
		}),
	)

	for _, path := range []string{"/login", "/reset/abc", "/search", "/thanks"} {
		res := a.Get(path).Send().AssertStatus(200)
		head := headOf(t, res)
		if !strings.Contains(head, `<meta name="robots" content="noindex,follow">`) {
			t.Errorf("%s: the head is not noindex,follow:\n%s", path, head)
		}
		if path != "/thanks" {
			res.AssertHeader("X-Robots-Tag", "noindex")
		}
	}
	if head := headOf(t, a.Get("/about").Send().AssertStatus(200)); !strings.Contains(head, `content="index,follow"`) {
		t.Errorf("a route without NoIndex is not indexable:\n%s", head)
	}
}

// Outside production Defaults.NoIndex still wins: noindex,nofollow, never the
// weaker noindex,follow.
func TestDefaultsNoIndexWinsOverAPagesNoIndex(t *testing.T) {
	if got := (Defaults{NoIndex: true}).apply(Meta{NoIndex: true}).Robots; got != "noindex,nofollow" {
		t.Fatalf("Robots = %q, want noindex,nofollow", got)
	}
	if got := (Defaults{}).apply(Meta{NoIndex: true, Robots: "index,follow"}).Robots; got != "noindex,follow" {
		t.Fatalf("Robots = %q, want noindex,follow", got)
	}
}

type siteKey struct{}

// siteSource is a Source that, like a tenant's real one, can only answer
// inside the request a middleware bound to its site.
type siteSource struct{}

func (siteSource) Name() string { return "products" }
func (siteSource) Count(ctx context.Context) (int, error) {
	if _, ok := ctx.Value(siteKey{}).(string); !ok {
		return 0, errors.New("no site bound")
	}
	return 1, nil
}
func (siteSource) Page(ctx context.Context, offset, limit int) ([]URL, error) {
	site, ok := ctx.Value(siteKey{}).(string)
	if !ok {
		return nil, errors.New("no site bound")
	}
	if offset > 0 {
		return nil, nil
	}
	return []URL{{Loc: "/products/" + site + "-mug"}}, nil
}

// An application whose sources need the request's site mounts the handlers
// behind its own middleware: each handler reads the request as the
// middleware left it, a middleware that answers stops it, and robots.txt can
// take fewer middleware than the sitemap — a closed host still answers it,
// with DisallowAll, rather than with the gate's 404, which a crawler reads
// as permission for everything. This is ZedCommerce's storefronts: one site
// per host, its sitemap read inside the site's transaction, and a store that
// is not live closed to crawlers.
func TestTheSitemapHandlersRunBehindTheApplicationsMiddleware(t *testing.T) {
	sites := map[string]string{"acme.example.com": "acme", "closed.example.com": "closed"}
	sitemap := &Sitemap{
		Sources: []Source{siteSource{}},
		Robots: Robots{PerRequest: func(r *http.Request, robots *Robots) {
			if r.Context().Value(siteKey{}) == "closed" {
				robots.DisallowAll = true
			}
		}},
	}
	bind := func(c app.Context) error {
		site, ok := sites[c.Request().Host]
		if !ok {
			return c.NotFound()
		}
		c.SetRequest(c.Request().WithContext(context.WithValue(c.RequestContext(), siteKey{}, site)))
		return c.Next()
	}
	live := func(c app.Context) error {
		if c.RequestContext().Value(siteKey{}) == "closed" {
			return c.NotFound()
		}
		return c.Next()
	}
	perSite := func(r *http.Request, d *Defaults) {
		if site, ok := r.Context().Value(siteKey{}).(string); ok {
			d.BaseURL = "https://" + site + ".example.com"
		}
	}
	a := apptest.New(t,
		apptest.WithProviders(&Provider{Defaults: Defaults{BaseURL: "https://platform.example.com", PerRequest: perSite}}),
		apptest.WithRoutes(func(a app.App) {
			h := sitemap.Handlers(a)
			a.Router().Get(RobotsPath, bind, h.Robots)
			a.Router().Get(SitemapPath, bind, live, h.Sitemap)
			a.Router().Get(ShardPath, bind, live, h.Shard)
		}),
	)

	a.Get("/sitemap.xml").Host("acme.example.com").Send().AssertStatus(200).
		AssertSee("<loc>https://acme.example.com/products/acme-mug</loc>")
	a.Get("/sitemap/products-1.xml").Host("acme.example.com").Send().AssertStatus(200).
		AssertSee("<loc>https://acme.example.com/products/acme-mug</loc>")
	a.Get("/robots.txt").Host("acme.example.com").Send().AssertStatus(200).
		AssertSee("Sitemap: https://acme.example.com/sitemap.xml")

	a.Get("/sitemap.xml").Host("closed.example.com").Send().AssertStatus(404)
	a.Get("/sitemap/products-1.xml").Host("closed.example.com").Send().AssertStatus(404)
	if closed := a.Get("/robots.txt").Host("closed.example.com").Send().AssertStatus(200).Text(); closed != "User-agent: *\nDisallow: /\n" {
		t.Errorf("the closed site's robots.txt =\n%s", closed)
	}
	a.Get("/sitemap.xml").Host("unknown.example.com").Send().AssertStatus(404)
}

// DisallowAll set on the Robots itself — every host outside production —
// still names each host's sitemap, as it always has: only a host
// Robots.PerRequest closes leaves the Sitemap line out.
func TestABootTimeDisallowAllKeepsEachHostsSitemapLine(t *testing.T) {
	a := apptest.New(t, apptest.WithProviders(&Provider{
		Defaults: Defaults{BaseURL: "https://platform.example.com", PerRequest: tenantBase},
		Sitemap:  &Sitemap{Robots: Robots{DisallowAll: true}},
	}))
	robots := a.Get("/robots.txt").Host("acme.example.com").Send().AssertStatus(200).Text()
	if robots != "User-agent: *\nDisallow: /\n\nSitemap: https://feedback.acme.com/sitemap.xml\n" {
		t.Errorf("robots.txt with DisallowAll set at boot =\n%q", robots)
	}
}
