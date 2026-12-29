package inertia

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"lemmego.org/app"
)

// SSRPage names a page CheckSSRPage requests.
type SSRPage struct {
	// Path is the page's path and query, "/" when empty. Choose a public
	// page that renders with nothing signed in and changes little: the home
	// page, a help centre's index.
	Path string
	// Host is the Host the page is requested on. A multi-tenant application
	// names one of its tenants' hosts here, because the platform's own host
	// may serve a different page or none.
	Host string
	// Header is added to the request: an Accept-Language, a cookie.
	Header http.Header
}

// maxSSRPageBody bounds how much of the document CheckSSRPage reads. The
// marker is on the root element, near the top of the body.
const maxSSRPageBody = 4 << 20

// CheckSSRPage requests page from h as a browser would — a GET for the
// document, not an Inertia visit — and reports whether the document that
// came back was rendered on the server.
//
// It is the end-to-end form of CheckSSR. CheckSSR asks the renderer a
// question directly; this asks the application for a real page, through its
// routes, its middleware, the page's own props and the root template, so it
// fails for every reason a visitor's page would: the renderer down, the
// bundle broken, or this one page throwing during render. A page that falls
// back still answers 200 in production, so the status is not the answer:
// the document must contain data-server-rendered="true".
//
// The error says which: an answer other than 200 (outside production a
// fallback is a 500), a document without the marker, or server-side
// rendering turned off.
func CheckSSRPage(ctx context.Context, h http.Handler, page SSRPage) error {
	if h == nil {
		return errors.New("inertia: no handler to request the page from")
	}
	path := page.Path
	if path == "" {
		path = "/"
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, path, nil)
	if err != nil {
		return fmt.Errorf("inertia: requesting %s: %w", path, err)
	}
	request.RequestURI = path
	request.RemoteAddr = "127.0.0.1:0"
	for name, values := range page.Header {
		for _, value := range values {
			request.Header.Add(name, value)
		}
	}
	if request.Header.Get("Accept") == "" {
		request.Header.Set("Accept", "text/html")
	}
	if request.Header.Get("User-Agent") == "" {
		request.Header.Set("User-Agent", "lemmego-ssr-check")
	}
	if page.Host != "" {
		request.Host = page.Host
	}

	recorder := &pageRecorder{header: http.Header{}}
	h.ServeHTTP(recorder, request)
	status := recorder.status
	if status == 0 {
		status = http.StatusOK
	}
	where := path
	if page.Host != "" {
		where = page.Host + path
	}
	if status != http.StatusOK {
		return fmt.Errorf("inertia: %s answered %d, so it was not served as a page", where, status)
	}
	if !bytes.Contains(recorder.body.Bytes(), []byte(ServerRenderedMarker)) {
		return fmt.Errorf("inertia: %s answered 200 without %s, so it fell back to client rendering "+
			"and a crawler sees an empty document", where, ServerRenderedMarker)
	}
	return nil
}

// SSRPageCheck is a health check that runs CheckSSRPage against the
// application's own handler. It is not critical, so a page that falls back
// makes the application "degraded" rather than "unhealthy": the site still
// works for people, and an orchestrator should not restart it over this.
//
// It is opt-in. Register it for the pages worth watching:
//
//	a.HealthChecker().RegisterCheck("ssr:home", inertia.SSRPageCheck(a, inertia.SSRPage{Path: "/"}))
//
// from a provider's Provide or a route callback. With server-side rendering
// turned off in configuration it fails saying so, since nothing is
// server-rendered — register it where rendering is on. Each run is a real
// request through the application, with its middleware and queries, so keep
// it to a page or two, and let the health checker's cache space the runs.
func SSRPageCheck(a app.App, page SSRPage) app.HealthCheck {
	where := page.Path
	if where == "" {
		where = "/"
	}
	if page.Host != "" {
		where = page.Host + where
	}
	return app.HealthCheck{
		Name:        "ssr " + where,
		Description: "the page " + where + " is rendered on the server",
		Timeout:     10 * time.Second,
		CheckFunc: func(ctx context.Context) error {
			if in, ok := app.Lookup[*Inertia](a); ok && in != nil && in.cfg != nil && !in.cfg.SSREnabled {
				return errors.New("inertia: server-side rendering is turned off, so no page is rendered on the server")
			}
			h, err := handlerOf(a)
			if err != nil {
				return err
			}
			return CheckSSRPage(ctx, h, page)
		},
	}
}

// handlerOf finds the http.Handler a booted application serves.
func handlerOf(a app.App) (http.Handler, error) {
	if pc, ok := a.(*app.ProviderContext); ok {
		a = pc.App
	}
	engine, ok := a.(interface{ Handler() http.Handler })
	if !ok {
		return nil, errors.New("inertia: this App does not expose its handler, so the page cannot be requested")
	}
	var (
		h        http.Handler
		panicked any
	)
	func() {
		defer func() { panicked = recover() }()
		h = engine.Handler()
	}()
	if panicked != nil {
		return nil, fmt.Errorf("inertia: the application cannot serve: %v", panicked)
	}
	return h, nil
}

// pageRecorder is the response CheckSSRPage reads: its status and the start
// of its body.
type pageRecorder struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (r *pageRecorder) Header() http.Header { return r.header }

func (r *pageRecorder) WriteHeader(status int) {
	if r.status == 0 {
		r.status = status
	}
}

func (r *pageRecorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	if room := maxSSRPageBody - r.body.Len(); room > 0 {
		if len(b) > room {
			r.body.Write(b[:room])
		} else {
			r.body.Write(b)
		}
	}
	return len(b), nil
}
