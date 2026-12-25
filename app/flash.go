package app

import (
	"context"
	"log/slog"
	"maps"
	"net/http"
	"strings"
	"sync"

	"lemmego.org/session"
)

// FlashSessionKey is the session key flashed values wait under for the next
// request.
const FlashSessionKey = session.FlashKey

// flashBag is the flash of the request being served: what the previous
// request flashed, and what this one added with FlashNow.
type flashBag struct {
	mu     sync.Mutex
	values map[string]any
}

type flashBagKey struct{}

func bagOf(ctx context.Context) *flashBag {
	bag, _ := ctx.Value(flashBagKey{}).(*flashBag)
	return bag
}

// withFlash moves what the previous request flashed out of the session and
// onto this request, so a flash lasts exactly one request — the one a
// redirect lands on — whether or not that request reads it. Inside
// LoadAndSave, so the session is loaded; a session with nothing flashed costs
// one lookup in its already-loaded data.
//
// A request a browser makes for a sub-resource — an image, a stylesheet, a
// favicon — or a prefetch leaves the flash where it is: fetched between a
// redirect and the page it lands on, it would take the message that page was
// going to show.
func withFlash(sess *session.Session, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if keepsFlash(r) {
			next.ServeHTTP(w, r)
			return
		}
		if flashed := sess.TakeFlash(r.Context()); flashed != nil {
			r = r.WithContext(context.WithValue(r.Context(), flashBagKey{}, &flashBag{values: flashed}))
		}
		next.ServeHTTP(w, r)
	})
}

// keepsFlash reports a request that does not take the flash: a browser's
// sub-resource fetch (Sec-Fetch-Dest other than a document, a frame or the
// fetch an Inertia visit makes) or a prefetch. A client sending neither header
// takes it, as a page does.
func keepsFlash(r *http.Request) bool {
	if strings.EqualFold(r.Header.Get("Purpose"), "prefetch") || strings.Contains(strings.ToLower(r.Header.Get("Sec-Purpose")), "prefetch") {
		return true
	}
	if r.Header.Get("X-Inertia") != "" {
		return false
	}
	switch r.Header.Get("Sec-Fetch-Dest") {
	case "", "document", "empty", "iframe", "frame", "object", "embed":
		return false
	}
	return true
}

// Flash keeps value under key for the next request, and only that one:
//
//	c.Flash("success", "Post saved")
//	return c.RedirectRoute("posts.index")
//
// The request the redirect lands on reads it with c.Flashed; an Inertia page
// receives it as page.flash, and a template rendered with res as .flash. A
// value is gob-encoded into the session, so it is a string, a number, a bool,
// a map[string]any or a type registered with gob.Register.
func (c *Ctx) Flash(key string, value any) {
	if err := FlashTo(c.Request().Context(), key, value); err != nil {
		slog.Error("app: c.Flash", "key", key, "error", err)
	}
}

// FlashTo is Flash for code holding a context rather than a *Ctx — an
// Inertia flash provider, a middleware below the router. It fails when the
// application has no session, or the context belongs to no request the
// session loaded.
func FlashTo(ctx context.Context, key string, value any) error {
	sess, err := flashSession(ctx)
	if err != nil {
		return err
	}
	return sess.Flash(ctx, key, value)
}

// FlashPending reports whether key is already flashed for the next request.
func FlashPending(ctx context.Context, key string) bool {
	sess, err := flashSession(ctx)
	return err == nil && sess.FlashPending(ctx, key)
}

type flashError string

func (e flashError) Error() string { return string(e) }

const (
	errNoSession        = flashError("app: flash needs a session: add the session provider to the providers")
	errNoRequestSession = flashError("app: flash needs a request served by the application")
)

func flashSession(ctx context.Context) (*session.Session, error) {
	a, ok := FromContext(ctx)
	if !ok {
		return nil, errNoRequestSession
	}
	sess, ok := Lookup[*session.Session](a)
	if !ok || sess == nil {
		return nil, errNoSession
	}
	return sess, nil
}

// FlashNow puts value under key in this request's flash, where c.Flashed and
// the page rendered for this request read it, and keeps it from the next.
// It is for a handler that renders rather than redirects.
func (c *Ctx) FlashNow(key string, value any) {
	bag := bagOf(c.Request().Context())
	if bag == nil {
		bag = &flashBag{}
		c.mu.Lock()
		c.request = c.request.WithContext(context.WithValue(c.request.Context(), flashBagKey{}, bag))
		c.mu.Unlock()
	}
	bag.mu.Lock()
	if bag.values == nil {
		bag.values = make(map[string]any, 1)
	} else {
		// The map came out of the session, which may still hold it.
		bag.values = maps.Clone(bag.values)
	}
	bag.values[key] = value
	bag.mu.Unlock()
}

// Flashed returns the value the previous request flashed under key — or this
// one put there with FlashNow — as a T:
//
//	notice, ok := c.Flashed[string]("success")
//
// It may be read any number of times during the request; the next request no
// longer has it.
func (c *Ctx) Flashed[T any](key string) (T, bool) {
	var zero T
	bag := bagOf(c.Request().Context())
	if bag == nil {
		return zero, false
	}
	bag.mu.Lock()
	value, ok := bag.values[key]
	bag.mu.Unlock()
	if !ok {
		return zero, false
	}
	typed, ok := value.(T)
	return typed, ok
}

// Flashes returns a copy of the flash of the request ctx belongs to: what the
// previous request flashed and what this one added with FlashNow. It is nil
// when there is none. Inertia shares it as page.flash and res as .flash.
func Flashes(ctx context.Context) map[string]any {
	bag := bagOf(ctx)
	if bag == nil {
		return nil
	}
	bag.mu.Lock()
	defer bag.mu.Unlock()
	if len(bag.values) == 0 {
		return nil
	}
	return maps.Clone(bag.values)
}

// Reflash keeps this request's flash for the next request too, as when a
// request that received a flash redirects again before anything shows it.
// A value the next request was already flashed under the same key is kept.
func (c *Ctx) Reflash() {
	ctx := c.Request().Context()
	for key, value := range Flashes(ctx) {
		if FlashPending(ctx, key) {
			continue
		}
		c.Flash(key, value)
	}
}
