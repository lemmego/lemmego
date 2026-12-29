package seo

import (
	"context"
	"strings"

	"lemmego.org/app"
	"lemmego.org/inertia"
)

// TemplateKey is the root-template variable the rendered head is published
// under. Add it to the Inertia root template, above {{ .inertiaHead }}:
//
//	{{ .seoHead }}
//	{{ .inertiaHead }}
const TemplateKey = "seoHead"

// Share renders the metadata in Go and publishes it to the root template.
//
// Why Go rather than a <Head> component in the page: Inertia falls back to
// the client-rendered container on any SSR error, and on that path the head
// it would have produced is empty. So metadata emitted by the page component
// vanishes exactly when the SSR process is down — while the page still
// answers 200 and still looks correct to a person. Only a crawler notices,
// and only weeks later.
//
// Rendering here makes the head independent of that process: correct on a
// cold boot, with SSR down, during a deploy, and with Node not installed at
// all. Leave the page component owning document.title for client-side
// navigation, and nothing else.
//
// Call it immediately before inertia.Respond. A later call replaces an
// earlier one, so a handler's Share replaces the defaults Middleware shared.
func Share(c app.Context, m Meta) {
	st := stateOf(c)
	st.meta = m
	st.shared = true
	publish(c, st)
}

// publish renders the request's Meta against its defaults and hands the
// result to the root template.
func publish(c app.Context, st *requestState) {
	m := st.meta
	if m.Locale == "" {
		m.Locale = OpenGraphLocale(c.Locale())
	}
	if st.noIndex {
		m.NoIndex = true
	}
	rendered := requestDefaults(c).apply(m).Render()
	c.SetRequest(c.Request().WithContext(
		inertia.SetTemplateDatum(c.RequestContext(), TemplateKey, rendered),
	))
}

// requestDefaults is the *Defaults the provider published, as they apply to
// this request.
func requestDefaults(c app.Context) Defaults {
	var defaults Defaults
	if resolved, ok := c.Services().Lookup[*Defaults](); ok && resolved != nil {
		defaults = *resolved
	}
	return defaults.ForRequest(c.Request())
}

// AbsoluteURL resolves a path against this request's base URL — the one its
// canonical is resolved against, Defaults.PerRequest's when it sets one — and
// leaves an absolute URL alone. Use it for the URLs inside JSON-LD and feeds,
// which nothing resolves for you.
func AbsoluteURL(c app.Context, path string) string {
	return absolute(requestDefaults(c).BaseURL, path)
}

// Middleware shares the site-wide defaults for every page, so a handler that
// forgets to call Share still emits a title, a canonical URL and the right
// robots directive rather than nothing.
//
// Register it after the session middleware and before the routes.
func Middleware() app.Handler {
	return func(c app.Context) error {
		Share(c, Meta{Canonical: c.Request().URL.Path})
		return c.Next()
	}
}

// NoIndex is route middleware that keeps the route's pages out of search
// results while their links are still followed: robots "noindex,follow" in
// the head, whatever the handler's Meta says, and an X-Robots-Tag header for
// the responses that have no head — a JSON answer, a file, a redirect.
//
//	a.Router().Get("/login", auth.ShowLogin).UseBefore(seo.NoIndex())
//	a.Router().Group("/reset-password").UseBefore(seo.NoIndex())
//
// Sign-in, sign-up, password-reset, email-verification and unsubscribe pages
// want it: they are worth nothing in a search result, and one with a token in
// its URL is worse than nothing. Defaults.NoIndex still wins, so outside
// production the head says noindex,nofollow.
func NoIndex() app.Handler {
	return func(c app.Context) error {
		MarkNoIndex(c)
		return c.Next()
	}
}

// MarkNoIndex is NoIndex for one request, from a handler that decides
// itself: an empty listing, a search results page, a tenant that has not
// opted in to search. A head already shared is rendered again with the
// directive, and one shared afterwards carries it too.
func MarkNoIndex(c app.Context) {
	st := stateOf(c)
	st.noIndex = true
	c.SetHeader("X-Robots-Tag", "noindex")
	if st.shared {
		publish(c, st)
	}
}

// requestState is what Share and MarkNoIndex keep on a request: the Meta last
// shared, before defaults, so that a later MarkNoIndex can render it again.
type requestState struct {
	meta    Meta
	shared  bool
	noIndex bool
}

type stateKey struct{}

// stateOf returns the request's state, attaching a new one the first time.
// It is a pointer on the context, so every handler after the one that
// attached it shares it.
func stateOf(c app.Context) *requestState {
	if st, ok := c.RequestContext().Value(stateKey{}).(*requestState); ok {
		return st
	}
	st := &requestState{}
	c.SetRequest(c.Request().WithContext(context.WithValue(c.RequestContext(), stateKey{}, st)))
	return st
}

// OpenGraphLocale converts a BCP 47 language tag to the form og:locale wants.
//
// Open Graph asks for language_TERRITORY with an underscore — "en_US", not
// "en-US" — which is the one place in this module where the tag a request
// negotiated is not the tag that gets emitted. A hyphen there is not a
// validation error anybody reports; the scraper simply ignores it.
//
// An empty tag stays empty, so the per-page value falls through to
// Defaults.Locale and then to no tag at all. That matters because Defaults is
// a boot-time value in the container, shared by every request: it can only
// ever carry the site's one fallback language, which is why a per-request
// locale has to be resolved here instead.
func OpenGraphLocale(tag string) string {
	return strings.ReplaceAll(tag, "-", "_")
}
