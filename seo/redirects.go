package seo

import (
	"bytes"
	"context"
	"net"
	"net/http"
	"net/url"
	"strings"

	"lemmego.org/app"
)

// RedirectLookup finds where a path that no longer exists has gone: an old
// slug's new URL. host is the request's host in lower case without its port,
// so a multi-tenant application can keep one history per tenant; path is the
// request's path. target may be a path ("/f/new-slug") or an absolute URL on
// another host. ok false means there is nothing to redirect to.
type RedirectLookup func(ctx context.Context, host, path string) (target string, ok bool)

// Redirects answers 301 Moved Permanently for a path that has moved — a
// renamed slug, an article moved to another topic — so its links and its
// ranking follow it instead of ending at a 404.
//
// It asks lookup only when the request would otherwise be a 404, after
// routing: a route that answers is never looked up, so the lookup costs
// nothing on the requests that succeed, and a new page that reuses an old
// path wins over its history. That covers both a path no route matches and
// a route whose handler answers c.NotFound() — the slug in /posts/{slug}
// that names nothing any more — because it watches the response rather than
// the routing table.
//
// Register it as HTTP middleware, which wraps every route and the catch-all:
//
//	a.Router().Use(seo.Redirects(func(ctx context.Context, host, path string) (string, bool) {
//	    return slugs.Moved(ctx, host, path) // your table, your query
//	}))
//
// The application owns the history: this package adds no table. Only GET
// and HEAD are redirected; the query string is carried over to a target
// that has none; a target equal to the request's own path is ignored, so a
// stale row cannot make a page redirect to itself. The 404 page, when there
// is no redirect, is sent exactly as it was written.
func Redirects(lookup RedirectLookup) app.HTTPMiddleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if lookup == nil || (r.Method != http.MethodGet && r.Method != http.MethodHead) {
				next.ServeHTTP(w, r)
				return
			}
			watch := &notFoundWatcher{ResponseWriter: w}
			next.ServeHTTP(watch, r)
			if !watch.held {
				return
			}
			if target, ok := lookup(r.Context(), requestHost(r), r.URL.Path); ok {
				if target = redirectTarget(r, target); target != "" {
					header := w.Header()
					header.Del("Content-Type")
					header.Del("Content-Length")
					header.Del("Content-Encoding")
					http.Redirect(w, r, target, http.StatusMovedPermanently)
					return
				}
			}
			watch.release()
		})
	}
}

// redirectTarget is where to send r, or "" when target would not move it.
func redirectTarget(r *http.Request, target string) string {
	target = strings.TrimSpace(target)
	if target == "" {
		return ""
	}
	parsed, err := url.Parse(target)
	if err != nil {
		return ""
	}
	sameHost := parsed.Host == "" || strings.EqualFold(parsed.Hostname(), requestHost(r))
	if sameHost && parsed.Path == r.URL.Path {
		return ""
	}
	if parsed.RawQuery == "" && !parsed.ForceQuery && r.URL.RawQuery != "" {
		parsed.RawQuery = r.URL.RawQuery
	}
	return parsed.String()
}

// requestHost is r's host in lower case, without its port or a trailing dot.
func requestHost(r *http.Request) string {
	host := r.Host
	if stripped, _, err := net.SplitHostPort(host); err == nil {
		host = stripped
	}
	return strings.ToLower(strings.TrimSuffix(host, "."))
}

// notFoundWatcher holds back a 404 until Redirects has decided whether to
// send it, and passes every other response straight through.
type notFoundWatcher struct {
	http.ResponseWriter
	decided bool
	held    bool
	status  int
	body    bytes.Buffer
}

func (w *notFoundWatcher) WriteHeader(status int) {
	if w.decided {
		if !w.held {
			w.ResponseWriter.WriteHeader(status)
		}
		return
	}
	w.decided = true
	if status == http.StatusNotFound {
		w.held, w.status = true, status
		return
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *notFoundWatcher) Write(b []byte) (int, error) {
	if !w.decided {
		w.WriteHeader(http.StatusOK)
	}
	if w.held {
		return w.body.Write(b)
	}
	return w.ResponseWriter.Write(b)
}

// Flush passes through unless a 404 is being held, which is never streamed.
// A flush before any status sends 200, as net/http does, so a stream (an
// event source) is decided then and its later writes pass straight through.
func (w *notFoundWatcher) Flush() {
	if w.held {
		return
	}
	w.decided = true
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Unwrap lets http.ResponseController reach the writer underneath.
func (w *notFoundWatcher) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// release sends the held 404 as it was written.
func (w *notFoundWatcher) release() {
	w.ResponseWriter.WriteHeader(w.status)
	_, _ = w.ResponseWriter.Write(w.body.Bytes())
}
