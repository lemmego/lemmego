package cli

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"sync"
	"time"
)

// devProxy holds the application's address for the whole of `lemmego dev`
// and forwards each request to whichever build of the application is
// current.
//
// It is what lets a rebuild cost no downtime. Without it the address belongs
// to the running process, so a new build can start only once the previous
// one has let go of it: the application is unreachable from the moment the
// old process is signalled until the new one has booted, and a request in
// that gap is refused. With it, each build listens on a private loopback
// port; the new one boots while the old one keeps answering, the proxy
// switches to it the moment it accepts a connection, and only then is the
// old one stopped. A request that arrives while there is no application at
// all — the first build, or a restart that had to stop the old process first
// — waits for one rather than being refused.
type devProxy struct {
	mu       sync.Mutex
	upstream *url.URL
	// changed is closed and replaced whenever upstream or failure changes,
	// waking the requests waiting for an application.
	changed chan struct{}
	// failure, while there is no upstream, is why there is none: a request
	// then gets it at once instead of waiting.
	failure string
	wait    time.Duration
	proxy   *httputil.ReverseProxy
}

type devUpstreamKey struct{}

func newDevProxy() *devProxy {
	p := &devProxy{changed: make(chan struct{}), wait: time.Minute}
	p.proxy = &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(pr.In.Context().Value(devUpstreamKey{}).(*url.URL))
			// The application sees the address the browser used, as it would
			// without the proxy: redirects, absolute URLs and origin checks
			// are built from it.
			pr.Out.Host = pr.In.Host
			pr.SetXForwarded()
		},
		// Event streams and anything else written incrementally reach the
		// browser as they are written.
		FlushInterval: -1,
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if errors.Is(err, context.Canceled) {
				return
			}
			http.Error(w, "lemmego dev: the application did not answer: "+err.Error()+
				"\nSee the terminal running lemmego dev.", http.StatusBadGateway)
		},
	}
	return p
}

// set makes addr the application requests go to.
func (p *devProxy) set(addr string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.upstream = &url.URL{Scheme: "http", Host: addr}
	p.failure = ""
	close(p.changed)
	p.changed = make(chan struct{})
}

// hold leaves requests waiting until set is called: there is no application
// for the moment, but one is on its way.
func (p *devProxy) hold() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.upstream = nil
	p.failure = ""
	close(p.changed)
	p.changed = make(chan struct{})
}

// fail answers requests with reason until set is called: there is no
// application and none is coming until the next change.
func (p *devProxy) fail(reason string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.upstream != nil {
		return
	}
	p.failure = reason
	close(p.changed)
	p.changed = make(chan struct{})
}

// current waits for an application, up to p.wait.
func (p *devProxy) current(ctx context.Context) (*url.URL, string) {
	deadline := time.NewTimer(p.wait)
	defer deadline.Stop()
	for {
		p.mu.Lock()
		upstream, failure, changed := p.upstream, p.failure, p.changed
		p.mu.Unlock()
		if upstream != nil || failure != "" {
			return upstream, failure
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return nil, "the request was cancelled"
		case <-deadline.C:
			return nil, fmt.Sprintf("no application answered within %s", p.wait)
		}
	}
}

func (p *devProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	upstream, failure := p.current(r.Context())
	if upstream == nil {
		http.Error(w, "lemmego dev: "+failure+"\nSee the terminal running lemmego dev.", http.StatusServiceUnavailable)
		return
	}
	p.proxy.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), devUpstreamKey{}, upstream)))
}

// serve listens on addr and serves until ctx ends.
func (p *devProxy) serve(ctx context.Context, ln net.Listener) {
	srv := &http.Server{Handler: p, ReadHeaderTimeout: 30 * time.Second}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdown)
		_ = srv.Close()
	}()
	_ = srv.Serve(ln)
}

// freeLoopbackPort returns a loopback port nothing is listening on.
func freeLoopbackPort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port, nil
}
