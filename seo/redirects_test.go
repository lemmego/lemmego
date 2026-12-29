package seo

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"lemmego.org/app"
	"lemmego.org/apptest"
)

// history is an application's slug history: per host, an old path and where
// it went.
var history = map[string]map[string]string{
	"acme.example.com": {
		"/f/old-name":       "/f/new-name",
		"/help/en/a/moved":  "/help/en/b/moved",
		"/gone-elsewhere":   "https://feedback.acme.com/f/new-name",
		"/f/points-at-self": "/f/points-at-self",
		"/f/live":           "/f/somewhere-else",
	},
}

func redirectApp(t *testing.T, lookups *atomic.Int32) *apptest.App {
	t.Helper()
	lookup := func(_ context.Context, host, path string) (string, bool) {
		lookups.Add(1)
		target, ok := history[host][path]
		return target, ok
	}
	return apptest.New(t,
		apptest.WithoutCSRFToken(),
		apptest.WithHTTPMiddlewares(Redirects(lookup)),
		apptest.WithRoutes(func(a app.App) {
			// A handler whose slug names nothing answers 404 itself.
			a.Router().Get("/f/{slug}", func(c app.Context) error {
				if c.Param("slug") == "new-name" || c.Param("slug") == "live" {
					return c.Text([]byte("post " + c.Param("slug")))
				}
				return c.NotFound()
			})
			a.Router().Post("/f/{slug}", func(c app.Context) error { return c.NotFound() })
		}),
	)
}

// An old slug answers 301 to its new URL, whether its route still matches
// and the handler answers 404 or no route matches at all; the query string
// comes along, and another host's history is never consulted.
func TestRedirectsSendAMovedPathToItsNewURL(t *testing.T) {
	var lookups atomic.Int32
	a := redirectApp(t, &lookups)

	a.Get("/f/old-name").Host("acme.example.com").Send().
		AssertStatus(301).AssertRedirect("/f/new-name")
	a.Get("/f/old-name?ref=portal").Host("acme.example.com:8443").Send().
		AssertStatus(301).AssertRedirect("/f/new-name?ref=portal")
	a.Get("/help/en/a/moved").Host("ACME.example.com").Send().
		AssertStatus(301).AssertRedirect("/help/en/b/moved")
	a.Get("/gone-elsewhere").Host("acme.example.com").Send().
		AssertStatus(301).AssertRedirect("https://feedback.acme.com/f/new-name")

	// The same path on another tenant is that tenant's 404.
	a.Get("/f/old-name").Host("other.example.com").Send().AssertStatus(404)
}

// A route that answers is never looked up, so a page reusing an old path
// wins over the history and the lookup costs nothing on a request that
// succeeds; with no history entry the 404 is sent as it was written.
func TestRedirectsOnlyLookUpA404(t *testing.T) {
	var lookups atomic.Int32
	a := redirectApp(t, &lookups)

	a.Get("/f/live").Host("acme.example.com").Send().AssertStatus(200).AssertSee("post live")
	a.Get("/f/new-name").Host("acme.example.com").Send().AssertStatus(200)
	if n := lookups.Load(); n != 0 {
		t.Fatalf("%d lookups for requests that were answered", n)
	}

	a.Get("/f/never-existed").Host("acme.example.com").Send().AssertStatus(404)
	a.Get("/nothing/here").Host("acme.example.com").Send().AssertStatus(404)
	if n := lookups.Load(); n != 2 {
		t.Fatalf("%d lookups for two 404s, want 2", n)
	}

	// A row pointing at its own path is ignored rather than looping.
	a.Get("/f/points-at-self").Host("acme.example.com").Send().AssertStatus(404)

	// Only GET and HEAD move: a POST to an old URL keeps its 404 and is
	// not looked up.
	before := lookups.Load()
	a.Post("/f/old-name").Host("acme.example.com").Send().AssertStatus(404)
	if lookups.Load() != before {
		t.Fatal("a POST was looked up")
	}
}

// streamWriter is a ResponseWriter that, like net/http's, sends a 200 when
// it is flushed before any status, and counts a status written after that.
type streamWriter struct {
	header      http.Header
	sent        bool
	superfluous int
}

func (w *streamWriter) Header() http.Header { return w.header }
func (w *streamWriter) Write(b []byte) (int, error) {
	w.sent = true
	return len(b), nil
}
func (w *streamWriter) WriteHeader(int) {
	if w.sent {
		w.superfluous++
	}
	w.sent = true
}
func (w *streamWriter) Flush() { w.sent = true }

// A stream that flushes before it writes — an event source — goes straight
// through: flushing decides the response, so no second status follows it.
func TestRedirectsPassAStreamThrough(t *testing.T) {
	stream := Redirects(func(context.Context, string, string) (string, bool) { return "/elsewhere", true })(
		http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.(http.Flusher).Flush()
			_, _ = w.Write([]byte("data: hello\n\n"))
		}))
	w := &streamWriter{header: http.Header{}}
	stream.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/events", nil))
	if w.superfluous != 0 {
		t.Fatalf("%d status lines written after the stream was flushed", w.superfluous)
	}
	if w.header.Get("Location") != "" {
		t.Fatal("a stream was redirected")
	}
}
