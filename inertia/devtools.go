package inertia

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"lemmego.org/app"
)

// Inertia DevTools is a browser extension that records every Inertia visit
// and pairs what the browser saw with what the server did. The server half is
// a small protocol — https://inertiajs.com/docs/devtools-protocol — which
// this file implements:
//
//   - every recorded response carries X-Inertia-Devtools-Id, and the first
//     HTML page also a <script data-inertia-devtools-id> holding it;
//   - X-Inertia-Devtools-Parent-Out tells the client which entry its next
//     partial reload, deferred-props or poll request belongs under;
//   - GET /_inertia/devtools/entries/{id} returns the recorded entry, and
//     GET /_inertia/devtools/entries a tab's history.
//
// It is on in development and off in production unless INERTIA_DEVTOOLS_ENABLED
// or DevToolsOptions.Enabled says otherwise. An entry holds request and
// response headers and the page's props, so sensitive keys and headers are
// redacted before it is stored, and outside development the read endpoints
// answer only to whoever DevToolsOptions.Authorize allows.

// EnvDevTools turns the recorder on or off, overriding the environment's
// default: on in development, off in production.
const EnvDevTools = "INERTIA_DEVTOOLS_ENABLED"

// Protocol headers.
const (
	HeaderDevToolsID        = "X-Inertia-Devtools-Id"
	HeaderDevToolsParentOut = "X-Inertia-Devtools-Parent-Out"
	HeaderDevToolsParent    = "X-Inertia-Devtools-Parent"
	HeaderDevToolsTab       = "X-Inertia-Devtools-Tab"
	HeaderDevToolsVisit     = "X-Inertia-Devtools-Visit"
	HeaderDevToolsDeferred  = "X-Inertia-Devtools-Deferred"
	HeaderDevToolsPoll      = "X-Inertia-Devtools-Poll"
)

// devToolsEntriesPath is where the extension reads entries. The protocol
// fixes it below the application's base path, and a Lemmego application is
// served from the root.
const devToolsEntriesPath = "/_inertia/devtools/entries"

// DevToolsOptions configures the Inertia DevTools recorder. The zero value is
// the protocol's defaults: on in development, off in production, Laravel's
// redaction lists, 100 entries per browser tab kept for a day.
type DevToolsOptions struct {
	// Enabled forces the recorder on or off. Nil leaves it to
	// INERTIA_DEVTOOLS_ENABLED, and then to the environment: on unless
	// app.env is production or test.
	Enabled *bool

	// Authorize decides who may read entries outside development, from the
	// signed-in user on the context. Nil refuses everybody there, so turning
	// the recorder on in a shared environment does not publish its entries.
	// In development every request is allowed.
	Authorize func(c app.Context) bool

	// Except lists request paths that are not recorded. A trailing "*"
	// matches a prefix. The DevTools endpoints themselves are never recorded.
	Except []string

	// RedactKeys are prop, body and query keys whose values are replaced with
	// "[REDACTED]", compared without regard to case. Nil means the defaults:
	// passwords, tokens and secrets.
	RedactKeys []string

	// RedactHeaders are request and response headers whose values are
	// replaced. Nil means the defaults: cookies, authorization and CSRF tokens.
	RedactHeaders []string

	// Limit is how many entries are kept for each browser tab, and TTL how
	// long any entry is kept. Zero means 100 and 24 hours.
	Limit int
	TTL   time.Duration
}

var (
	defaultDevToolsRedactKeys = []string{
		"password", "password_confirmation", "current_password", "token", "_token",
		"access_token", "refresh_token", "secret", "client_secret", "api_key",
	}
	defaultDevToolsRedactHeaders = []string{
		"cookie", "set-cookie", "authorization", "proxy-authorization", "x-xsrf-token", "x-csrf-token",
	}
)

// devTools is the installed recorder: its options, resolved once, and the
// entries it has recorded.
type devTools struct {
	opts          DevToolsOptions
	development   bool
	redactKeys    map[string]bool
	redactHeaders map[string]bool
	store         *devToolsStore
	now           func() time.Time
}

// devToolsEnabled reports whether the recorder runs, from the options, the
// environment variable and the application's environment, in that order.
func devToolsEnabled(opts DevToolsOptions, env string) bool {
	if opts.Enabled != nil {
		return *opts.Enabled
	}
	if raw := strings.TrimSpace(os.Getenv(EnvDevTools)); raw != "" {
		value, err := strconv.ParseBool(raw)
		if err == nil {
			return value
		}
		slog.Warn("inertia: INERTIA_DEVTOOLS_ENABLED could not be read as a boolean, so DevTools follows the environment",
			"value", raw)
	}
	return isDevelopmentEnv(env)
}

// isDevelopmentEnv is every environment but production and test. Tests are
// left out so a suite does not record every request it makes.
func isDevelopmentEnv(env string) bool {
	switch strings.ToLower(strings.TrimSpace(env)) {
	case "production", "prod", "test", "testing":
		return false
	}
	return true
}

func newDevTools(opts DevToolsOptions, env string) *devTools {
	if opts.Limit <= 0 {
		opts.Limit = 100
	}
	if opts.TTL <= 0 {
		opts.TTL = 24 * time.Hour
	}
	keys, headers := opts.RedactKeys, opts.RedactHeaders
	if keys == nil {
		keys = defaultDevToolsRedactKeys
	}
	if headers == nil {
		headers = defaultDevToolsRedactHeaders
	}
	return &devTools{
		opts:          opts,
		development:   isDevelopmentEnv(env),
		redactKeys:    lowerSet(keys),
		redactHeaders: lowerSet(headers),
		store:         newDevToolsStore(opts.Limit, opts.TTL),
		now:           time.Now,
	}
}

// install records requests and serves the read endpoints. The recorder is
// listed before the Inertia middleware so it sees the response that
// middleware produces, and times the whole request.
func (d *devTools) install(a app.App) {
	a.Router().Use(d.record)
	a.Router().Get(devToolsEntriesPath, d.index)
	a.Router().Get(devToolsEntriesPath+"/{id}", d.show)
	slog.Info("inertia: DevTools recording is on", "entries", devToolsEntriesPath)
}

// excluded reports a request that is not recorded: the DevTools endpoints, a
// path the application listed, and a browser's sub-resource fetch — an image
// or a stylesheet the application serves itself, which would bury every visit
// under its assets.
func (d *devTools) excluded(r *http.Request) bool {
	path := r.URL.Path
	if strings.HasPrefix(path, "/_inertia/devtools") || isSubresourceRequest(r) {
		return true
	}
	for _, pattern := range d.opts.Except {
		if prefix, ok := strings.CutSuffix(pattern, "*"); ok {
			if strings.HasPrefix(path, prefix) {
				return true
			}
		} else if path == pattern {
			return true
		}
	}
	return false
}

// authorized lets every request through in development and asks Authorize
// everywhere else.
func (d *devTools) authorized(c app.Context) bool {
	if d.development {
		return true
	}
	return d.opts.Authorize != nil && d.opts.Authorize(c)
}

func devToolsForbidden(c app.Context) error {
	return c.SetStatus(http.StatusForbidden).JSON(app.M{"message": "Forbidden."})
}

// entryIDPattern is what an entry id may be: the protocol allows any string
// of 1 to 256 characters, and this recorder mints ULIDs, so anything outside
// a conservative alphabet is a 404 without a lookup.
var entryIDPattern = regexp.MustCompile(`^[0-9A-Za-z_-]{1,256}$`)

// show returns one entry, or 404.
func (d *devTools) show(c app.Context) error {
	if !d.authorized(c) {
		return devToolsForbidden(c)
	}
	id := c.Param("id")
	if !entryIDPattern.MatchString(id) {
		return c.SetStatus(http.StatusNotFound).JSON(app.M{"message": "Not found."})
	}
	body, ok := d.store.get(id, d.now())
	if !ok {
		return c.SetStatus(http.StatusNotFound).JSON(app.M{"message": "Not found."})
	}
	return devToolsJSON(c, body)
}

// index returns entry summaries, newest first: the protocol's optional
// listing, filtered by component, type and exclude, and paged by offset and
// limit.
func (d *devTools) index(c app.Context) error {
	if !d.authorized(c) {
		return devToolsForbidden(c)
	}
	query := c.Request().URL.Query()
	filter := devToolsFilter{
		component: query.Get("component"),
		include:   splitList(query.Get("type")),
		exclude:   splitList(query.Get("exclude")),
	}
	if offset, err := strconv.Atoi(query.Get("offset")); err == nil && offset > 0 {
		filter.offset = offset
	}
	if limit, err := strconv.Atoi(query.Get("limit")); err == nil {
		filter.limit = max(1, limit)
	}
	body, err := json.Marshal(d.store.summaries(filter, d.now()))
	if err != nil {
		return err
	}
	return devToolsJSON(c, body)
}

func devToolsJSON(c app.Context, body []byte) error {
	w := c.ResponseWriter()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, err := w.Write(body)
	return err
}

func splitList(raw string) []string {
	var list []string
	for _, item := range strings.Split(raw, ",") {
		if item = strings.TrimSpace(item); item != "" {
			list = append(list, item)
		}
	}
	return list
}

func lowerSet(values []string) map[string]bool {
	set := make(map[string]bool, len(values))
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			set[strings.ToLower(value)] = true
		}
	}
	return set
}

// --- The render probe -------------------------------------------------------

type devToolsProbeKey struct{}

// devToolsProbe is filled in while the request runs, with what only the
// inside of the request knows: the route the router matched, and which props
// of the rendered page were shared rather than the handler's own.
type devToolsProbe struct {
	route      *app.RouteInfo
	sharedKeys map[string]bool
}

func withDevToolsProbe(ctx context.Context, probe *devToolsProbe) context.Context {
	ctx = context.WithValue(ctx, devToolsProbeKey{}, probe)
	return app.ObserveRoute(ctx, func(route app.RouteInfo) { probe.route = &route })
}

// noteRendered records the shared prop keys of a page being rendered, when
// DevTools is recording the request. Called from the render path.
func noteRendered(ctx context.Context, shared ...map[string]any) {
	probe, ok := ctx.Value(devToolsProbeKey{}).(*devToolsProbe)
	if !ok || probe == nil {
		return
	}
	if probe.sharedKeys == nil {
		probe.sharedKeys = make(map[string]bool)
	}
	for _, props := range shared {
		for key := range props {
			probe.sharedKeys[topLevelKey(key)] = true
		}
	}
}

func topLevelKey(key string) string {
	head, _, _ := strings.Cut(key, ".")
	return head
}
