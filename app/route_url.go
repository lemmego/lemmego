package app

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unsafe"
)

// ErrUnknownRoute is returned, wrapped with the name, when a URL is asked for
// a route name nothing registered.
var ErrUnknownRoute = errors.New("no route has that name")

// ErrRouteParams is returned, wrapped with what was wrong, when the values
// given for a route's placeholders do not fit it: too few or too many, an
// empty one, one of a type that has no URL form, or one its constraint
// refuses.
var ErrRouteParams = errors.New("route parameters do not fit")

// Query is the query string of a URL built from a route name, given as the
// last parameter:
//
//	c.URL("posts.index", app.Query{"page": 2, "tag": []string{"go", "web"}})
//	// http://localhost:8080/posts?page=2&tag=go&tag=web
//
// Values take the forms a placeholder takes, and a []string repeats its key.
// Keys are written sorted, so one Query always builds the same URL.
type Query map[string]any

// RouteKeyer is a value that says how it appears in a URL, such as a model
// identified by a slug rather than its id:
//
//	func (p *Post) RouteKey() string { return p.Slug }
//	c.URL("posts.show", post) // /posts/hello-world
type RouteKeyer interface {
	RouteKey() string
}

// routeTemplate is a route's path, split once into literal runs and
// placeholders, and shared by every URL built for the route.
type routeTemplate struct {
	segments []templateSegment
	params   []string
	literal  int // bytes of literal text, to size a builder
}

type templateSegment struct {
	literal string
	param   int  // index into params, or -1 for a literal run
	rest    bool // {name...}: the value may hold slashes
}

// compileTemplate splits a ServeMux path into its literal runs and its
// placeholders, {name}, {name...} and the {$} anchor, which builds nothing.
func compileTemplate(p string) (*routeTemplate, error) {
	t := &routeTemplate{}
	var lit strings.Builder
	flush := func() {
		if lit.Len() > 0 {
			t.segments = append(t.segments, templateSegment{literal: lit.String(), param: -1})
			t.literal += lit.Len()
			lit.Reset()
		}
	}
	parts := strings.Split(p, "/")
	for i, part := range parts {
		if i > 0 {
			lit.WriteByte('/')
		}
		if !strings.ContainsAny(part, "{}") {
			lit.WriteString(part)
			continue
		}
		if len(part) < 3 || part[0] != '{' || part[len(part)-1] != '}' {
			return nil, fmt.Errorf("placeholder in %q is not a whole path segment", part)
		}
		name := part[1 : len(part)-1]
		if name == "$" {
			if i != len(parts)-1 {
				return nil, fmt.Errorf("{$} is not the last segment")
			}
			continue
		}
		rest := strings.HasSuffix(name, "...")
		if rest {
			name = strings.TrimSuffix(name, "...")
			if i != len(parts)-1 {
				return nil, fmt.Errorf("{%s...} is not the last segment", name)
			}
		}
		if !validParamName(name) {
			return nil, fmt.Errorf("placeholder name %q is not a Go identifier", name)
		}
		if slices.Contains(t.params, name) {
			return nil, fmt.Errorf("placeholder {%s} appears twice", name)
		}
		flush()
		t.segments = append(t.segments, templateSegment{param: len(t.params), rest: rest})
		t.params = append(t.params, name)
	}
	flush()
	return t, nil
}

func validParamName(name string) bool {
	if name == "" {
		return false
	}
	for i, r := range name {
		switch {
		case r == '_', 'a' <= r && r <= 'z', 'A' <= r && r <= 'Z':
		case '0' <= r && r <= '9' && i > 0:
		default:
			return false
		}
	}
	return true
}

// Path builds the path of the route named name, with params filling its
// placeholders in order and an optional Query last:
//
//	r.Path("posts.show", 42)                       // /posts/42
//	r.Path("posts.index", app.Query{"page": 2})    // /posts?page=2
//
// A placeholder takes a string, any integer, a RouteKeyer or a fmt.Stringer;
// a value is escaped for its segment, and a {name...} value keeps its
// slashes. An unknown name wraps ErrUnknownRoute and a value that does not
// fit wraps ErrRouteParams.
func (r *HTTPRouter) Path(name string, params ...any) (string, error) {
	return r.build("", name, params)
}

func (r *HTTPRouter) build(prefix, name string, params []any) (string, error) {
	if r == nil {
		return "", fmt.Errorf("route %q: %w: the application has no router", name, ErrUnknownRoute)
	}
	route := r.named(name)
	if route == nil {
		return "", fmt.Errorf("route %q: %w", name, ErrUnknownRoute)
	}
	t, err := route.pathTemplate()
	if err != nil {
		return "", fmt.Errorf("route %q: %w", name, err)
	}
	return route.buildURL(t, prefix, params)
}

// named finds a route by name: from the index once the table is frozen, and
// by a walk over the routes before — a console command reading the table.
func (r *HTTPRouter) named(name string) *Route {
	if r.frozen {
		return r.names[name]
	}
	for _, route := range r.routes {
		if route.name == name {
			return route
		}
	}
	return nil
}

func (route *Route) buildURL(t *routeTemplate, prefix string, params []any) (string, error) {
	var query map[string]any
	n := len(params)
	if n > len(t.params) {
		switch q := params[n-1].(type) {
		case Query:
			query, n = q, n-1
		case url.Values:
			query = make(map[string]any, len(q))
			for k, v := range q {
				query[k] = []string(v)
			}
			n--
		}
	}
	if n != len(t.params) {
		return "", fmt.Errorf("route %q (%s) takes %d parameters %v, got %d: %w", route.name, route.Path, len(t.params), t.params, n, ErrRouteParams)
	}

	var b strings.Builder
	b.Grow(len(prefix) + t.literal + 12*n)
	b.WriteString(prefix)
	var num [24]byte
	for _, seg := range t.segments {
		if seg.param < 0 {
			b.WriteString(seg.literal)
			continue
		}
		value, ok := paramText(params[seg.param], num[:0])
		if !ok {
			return "", fmt.Errorf("route %q: {%s} cannot be %T; pass a string, an integer, a RouteKeyer or a fmt.Stringer: %w", route.name, t.params[seg.param], params[seg.param], ErrRouteParams)
		}
		if len(value) == 0 {
			return "", fmt.Errorf("route %q: {%s} is empty: %w", route.name, t.params[seg.param], ErrRouteParams)
		}
		if err := route.checkParam(t.params[seg.param], value); err != nil {
			return "", err
		}
		escapePathValue(&b, value, seg.rest)
	}
	if len(query) > 0 {
		if err := writeQuery(&b, query); err != nil {
			return "", fmt.Errorf("route %q: %w", route.name, err)
		}
	}
	return b.String(), nil
}

func (route *Route) checkParam(param string, value []byte) error {
	for _, c := range route.constraints {
		if c.param == param && c.check != nil && !c.check(string(value)) {
			return fmt.Errorf("route %q: {%s} = %q fails its constraint: %w", route.name, param, string(value), ErrRouteParams)
		}
	}
	return nil
}

// paramText is a parameter's URL text. An integer is formatted into buf, so
// it costs no allocation of its own.
func paramText(v any, buf []byte) ([]byte, bool) {
	switch v := v.(type) {
	case string:
		return unsafeBytes(v), true
	case int:
		return strconv.AppendInt(buf, int64(v), 10), true
	case int64:
		return strconv.AppendInt(buf, v, 10), true
	case int32:
		return strconv.AppendInt(buf, int64(v), 10), true
	case int16:
		return strconv.AppendInt(buf, int64(v), 10), true
	case int8:
		return strconv.AppendInt(buf, int64(v), 10), true
	case uint:
		return strconv.AppendUint(buf, uint64(v), 10), true
	case uint64:
		return strconv.AppendUint(buf, v, 10), true
	case uint32:
		return strconv.AppendUint(buf, uint64(v), 10), true
	case uint16:
		return strconv.AppendUint(buf, uint64(v), 10), true
	case uint8:
		return strconv.AppendUint(buf, uint64(v), 10), true
	case RouteKeyer:
		return unsafeBytes(v.RouteKey()), true
	case fmt.Stringer:
		return unsafeBytes(v.String()), true
	}
	return nil, false
}

// unsafeBytes views s as bytes without copying. Nothing writes to them.
func unsafeBytes(s string) []byte {
	return unsafe.Slice(unsafe.StringData(s), len(s))
}

// escapePathValue writes value escaped for a path segment: unreserved
// characters and RFC 3986's sub-delimiters, ':' and '@' as they are, the rest
// percent-encoded. A rest value keeps its slashes.
func escapePathValue(b *strings.Builder, value []byte, rest bool) {
	const hex = "0123456789ABCDEF"
	for _, c := range value {
		if pathSafe(c) || (rest && c == '/') {
			b.WriteByte(c)
			continue
		}
		b.WriteByte('%')
		b.WriteByte(hex[c>>4])
		b.WriteByte(hex[c&15])
	}
}

func pathSafe(c byte) bool {
	switch {
	case 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z', '0' <= c && c <= '9':
		return true
	}
	switch c {
	case '-', '.', '_', '~', '!', '$', '&', '\'', '(', ')', '*', '+', ',', ';', '=', ':', '@':
		return true
	}
	return false
}

func writeQuery(b *strings.Builder, query map[string]any) error {
	keys := make([]string, 0, len(query))
	for k := range query {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	sep := byte('?')
	var num [24]byte
	for _, k := range keys {
		var values []string
		switch v := query[k].(type) {
		case []string:
			values = v
		default:
			text, ok := paramText(v, num[:0])
			if !ok {
				return fmt.Errorf("query %q cannot be %T: %w", k, v, ErrRouteParams)
			}
			values = []string{string(text)}
		}
		for _, v := range values {
			b.WriteByte(sep)
			sep = '&'
			b.WriteString(url.QueryEscape(k))
			b.WriteByte('=')
			b.WriteString(url.QueryEscape(v))
		}
	}
	return nil
}

// URL builds the absolute URL of the route named name — APP_URL followed by
// the path Router.Path builds — for the application ctx belongs to. Any
// context the application hands out carries it: a request's, a job's, a
// command's, an event's.
//
//	link, err := app.URL(ctx, "newsletter.unsubscribe", sub.Token)
//
// In a handler, c.URL does the same.
func URL(ctx context.Context, name string, params ...any) (string, error) {
	if c, ok := ctx.(*Ctx); ok {
		return c.URL(name, params...)
	}
	a, ok := FromContext(ctx)
	if !ok {
		return "", fmt.Errorf("route %q: no application on this context; pass the request's, job's or command's context", name)
	}
	return a.Router().build(baseURL(a.Config()), name, params)
}

func baseURL(cfg *Config) string {
	if cfg == nil {
		return ""
	}
	return strings.TrimRight(cfg.URL, "/")
}

// URL builds the absolute URL of the route named name: APP_URL followed by
// the route's path, with params filling its placeholders in order and an
// optional Query last.
//
//	link, err := c.URL("posts.show", post.ID) // http://localhost:8080/posts/42
//
// See Router.Path for the values a placeholder takes, and RoutePath for the
// path alone.
func (c *Ctx) URL(name string, params ...any) (string, error) {
	return c.router().build(baseURL(c.Config()), name, params)
}

// RoutePath builds the path of the route named name, without scheme or host:
//
//	href, err := c.RoutePath("posts.edit", post.ID) // /posts/42/edit
func (c *Ctx) RoutePath(name string, params ...any) (string, error) {
	return c.router().build("", name, params)
}

// RedirectRoute redirects to the route named name, by its path, with the
// status set on the context or 302:
//
//	return c.RedirectRoute("posts.show", post.ID)
//
// A name or parameters that do not fit return the error, so the handler's
// error answers the request instead of a redirect to nowhere.
func (c *Ctx) RedirectRoute(name string, params ...any) error {
	target, err := c.RoutePath(name, params...)
	if err != nil {
		return err
	}
	return c.Redirect(target)
}

func (c *Ctx) router() *HTTPRouter {
	if c == nil || c.app == nil {
		return nil
	}
	return c.app.Router()
}
