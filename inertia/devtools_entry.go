package inertia

import (
	"bytes"
	"encoding/json"
	"mime"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

// The entry the protocol defines. Every required field is emitted, as null
// or its empty form when there is nothing to say: the panel needs each key.

type devToolsEntry struct {
	Meta          devToolsMeta            `json:"__meta"`
	HTTP          devToolsHTTP            `json:"http"`
	Props         map[string]devToolsProp `json:"props"`
	PropValues    map[string]any          `json:"propValues"`
	Route         devToolsRoute           `json:"route"`
	RenderSource  *devToolsSource         `json:"renderSource"`
	ComponentPath *string                 `json:"componentPath"`
}

type devToolsMeta struct {
	ID               string   `json:"id"`
	TabUUID          *string  `json:"tabUuid"`
	BatchID          *string  `json:"batchId"`
	Timestamp        string   `json:"timestamp"`
	Utime            float64  `json:"utime"`
	Method           string   `json:"method"`
	URL              string   `json:"url"`
	Component        *string  `json:"component"`
	RequestType      string   `json:"requestType"`
	Status           int      `json:"status"`
	RedirectLocation *string  `json:"redirectLocation"`
	ServerTimingMs   *float64 `json:"serverTimingMs"`
	VisitID          *string  `json:"visitId"`
}

type devToolsHTTP struct {
	RequestHeaders  map[string]string `json:"requestHeaders"`
	ResponseHeaders map[string]string `json:"responseHeaders"`
	RequestBody     devToolsBody      `json:"requestBody"`
	ResponseBody    devToolsBody      `json:"responseBody"`
}

// devToolsBody is the protocol's BodyCapture: empty, present with a value,
// or omitted with a reason.
type devToolsBody struct {
	Status string `json:"status"`
	Value  any    `json:"value,omitempty"`
	Reason string `json:"reason,omitempty"`
}

type devToolsProp struct {
	InertiaType    string `json:"inertiaType,omitempty"`
	Shared         bool   `json:"shared"`
	DeferGroup     string `json:"deferGroup,omitempty"`
	Reset          bool   `json:"reset,omitempty"`
	MergeDirection string `json:"mergeDirection,omitempty"`
	DeepMerge      bool   `json:"deepMerge,omitempty"`
}

type devToolsRoute struct {
	Name   *string `json:"name"`
	URI    string  `json:"uri"`
	Action *string `json:"action"`
}

type devToolsSource struct {
	File string `json:"file"`
	Line int    `json:"line"`
}

const devToolsRedacted = "[REDACTED]"

// rawBodyLimit is the largest raw request or response body kept in an entry.
const rawBodyLimit = 256_000

func emptyBody() devToolsBody                { return devToolsBody{Status: "empty"} }
func presentBody(value any) devToolsBody     { return devToolsBody{Status: "present", Value: value} }
func omittedBody(reason string) devToolsBody { return devToolsBody{Status: "omitted", Reason: reason} }

// inertiaPage is the part of the page object an entry reads.
type inertiaPage struct {
	Component      string              `json:"component"`
	Props          map[string]any      `json:"props"`
	DeferredProps  map[string][]string `json:"deferredProps"`
	MergeProps     []string            `json:"mergeProps"`
	PrependProps   []string            `json:"prependProps"`
	DeepMergeProps []string            `json:"deepMergeProps"`
	OnceProps      map[string]any      `json:"onceProps"`
	ScrollProps    map[string]struct {
		Reset bool `json:"reset"`
	} `json:"scrollProps"`
}

// requestType derives the protocol's request type; the first rule that
// matches wins.
func requestType(r *http.Request, renderedPage bool) string {
	switch {
	case r.Header.Get("Precognition") != "":
		return "precognition"
	case !IsInertiaRequest(r) && renderedPage:
		return "initial"
	case !IsInertiaRequest(r):
		return "http"
	case r.Header.Get(HeaderDevToolsDeferred) != "":
		return "deferred"
	case r.Header.Get(HeaderDevToolsPoll) != "":
		return "poll"
	case r.Header.Get("X-Inertia-Partial-Component") != "":
		return "partial"
	case isPrefetch(r):
		return "prefetch"
	}
	return "navigate"
}

func isPrefetch(r *http.Request) bool {
	return strings.EqualFold(r.Header.Get("Purpose"), "prefetch")
}

// headerValue reads a protocol header, treating an empty value as absent.
func headerValue(h http.Header, name string) *string {
	if value := h.Get(name); value != "" {
		return &value
	}
	return nil
}

// pageScriptPattern finds the page object gonertia writes into the first
// HTML response.
var pageScriptPattern = regexp.MustCompile(`(?s)<script[^>]* data-page="[^"]*"[^>]*>(.*?)</script>`)

// parsePage reads the page object from a response: the JSON body of an
// Inertia response, or the data-page script of the first HTML load.
func parsePage(header http.Header, body []byte) (*inertiaPage, []byte) {
	var raw []byte
	contentType := strings.ToLower(header.Get("Content-Type"))
	switch {
	case header.Get("X-Inertia") != "" && strings.Contains(contentType, "json"):
		raw = body
	case strings.Contains(contentType, "text/html"):
		match := pageScriptPattern.FindSubmatch(body)
		if match == nil {
			return nil, nil
		}
		raw = match[1]
	default:
		return nil, nil
	}
	var page inertiaPage
	if err := json.Unmarshal(raw, &page); err != nil || page.Component == "" {
		return nil, nil
	}
	return &page, raw
}

// classifyProps describes each top-level prop: whether it was shared, and
// how the client treats it. Deferred props are listed too, though their
// values arrive in a later request.
func classifyProps(page *inertiaPage, shared map[string]bool) map[string]devToolsProp {
	props := make(map[string]devToolsProp, len(page.Props))
	for key := range page.Props {
		props[key] = devToolsProp{Shared: shared[key]}
	}
	if _, ok := props["errors"]; ok {
		props["errors"] = devToolsProp{InertiaType: "always", Shared: true}
	}
	for group, keys := range page.DeferredProps {
		for _, key := range keys {
			props[key] = devToolsProp{InertiaType: "defer", DeferGroup: group, Shared: shared[topLevelKey(key)]}
		}
	}
	mark := func(keys []string, apply func(*devToolsProp)) {
		for _, key := range keys {
			prop, ok := props[topLevelKey(key)]
			if !ok {
				continue
			}
			apply(&prop)
			props[topLevelKey(key)] = prop
		}
	}
	mark(page.MergeProps, func(p *devToolsProp) { p.InertiaType, p.MergeDirection = "merge", "append" })
	mark(page.PrependProps, func(p *devToolsProp) { p.InertiaType, p.MergeDirection = "merge", "prepend" })
	mark(page.DeepMergeProps, func(p *devToolsProp) {
		p.InertiaType, p.MergeDirection, p.DeepMerge = "merge", "append", true
	})
	for key := range page.OnceProps {
		mark([]string{key}, func(p *devToolsProp) { p.InertiaType = "once" })
	}
	for key, scroll := range page.ScrollProps {
		mark([]string{key}, func(p *devToolsProp) { p.InertiaType, p.Reset = "scroll", scroll.Reset })
	}
	return props
}

// redact replaces the values of sensitive keys, at any depth.
func (d *devTools) redact(value any) any {
	switch v := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, inner := range v {
			if d.redactKeys[strings.ToLower(key)] {
				out[key] = devToolsRedacted
			} else {
				out[key] = d.redact(inner)
			}
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, inner := range v {
			out[i] = d.redact(inner)
		}
		return out
	}
	return value
}

// headers flattens and redacts a header map, with lower-case names and
// repeated values joined by ", ".
func (d *devTools) headers(h http.Header) map[string]string {
	out := make(map[string]string, len(h))
	for name, values := range h {
		lower := strings.ToLower(name)
		if d.redactHeaders[lower] {
			out[lower] = devToolsRedacted
			continue
		}
		out[lower] = strings.Join(values, ", ")
	}
	return out
}

// redactURL replaces sensitive query parameters, so a reset link's token is
// not kept in the url an entry shows.
func (d *devTools) redactURL(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.RawQuery == "" {
		return raw
	}
	query := parsed.Query()
	changed := false
	for key := range query {
		if d.redactKeys[strings.ToLower(key)] {
			query[key] = []string{devToolsRedacted}
			changed = true
		}
	}
	if !changed {
		return raw
	}
	parsed.RawQuery = query.Encode()
	return parsed.String()
}

// requestURL is the absolute URL the request was made to.
func requestURL(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	if forwarded := r.Header.Get("X-Forwarded-Proto"); forwarded != "" {
		scheme, _, _ = strings.Cut(forwarded, ",")
		scheme = strings.TrimSpace(scheme)
	}
	return scheme + "://" + r.Host + r.URL.RequestURI()
}

// requestBody captures what the client sent. A write that was not an
// Inertia visit — a form post, a webhook — is omitted, as the reference
// adapter does: its body is not part of any page.
func (d *devTools) requestBody(r *http.Request, body []byte, truncated bool) devToolsBody {
	write := r.Method == http.MethodPost || r.Method == http.MethodPut ||
		r.Method == http.MethodPatch || r.Method == http.MethodDelete
	if write && !IsInertiaRequest(r) {
		return omittedBody("non-inertia-request")
	}
	if truncated {
		return omittedBody("too-large")
	}
	if len(body) == 0 {
		if query := r.URL.Query(); len(query) > 0 {
			return presentBody(d.redact(formValues(query)))
		}
		return emptyBody()
	}
	mediaType, params, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	switch {
	case strings.Contains(mediaType, "json"):
		var value any
		if json.Unmarshal(body, &value) == nil {
			return presentBody(d.redact(value))
		}
	case mediaType == "application/x-www-form-urlencoded":
		if values, err := url.ParseQuery(string(body)); err == nil {
			return presentBody(d.redact(formValues(values)))
		}
	case mediaType == "multipart/form-data":
		if fields, ok := multipartSummary(body, params["boundary"]); ok {
			return presentBody(d.redact(fields))
		}
	}
	return textBody(body)
}

// formValues turns form values into a JSON value: a lone value as a string,
// repeated ones as a list.
func formValues(values url.Values) map[string]any {
	out := make(map[string]any, len(values))
	for key, list := range values {
		if len(list) == 1 {
			out[key] = list[0]
		} else {
			out[key] = list
		}
	}
	return out
}

// multipartSummary reads a multipart body's fields, describing an uploaded
// file by name, size and type rather than including it.
func multipartSummary(body []byte, boundary string) (map[string]any, bool) {
	if boundary == "" {
		return nil, false
	}
	reader := multipart.NewReader(bytes.NewReader(body), boundary)
	fields := map[string]any{}
	for {
		part, err := reader.NextPart()
		if err != nil {
			return fields, err.Error() == "EOF"
		}
		content := new(bytes.Buffer)
		size, _ := content.ReadFrom(part)
		if part.FileName() != "" {
			fields[part.FormName()] = map[string]any{
				"name": part.FileName(), "size": size, "mimeType": part.Header.Get("Content-Type"),
			}
		} else {
			fields[part.FormName()] = content.String()
		}
	}
}

// textBody keeps a raw body as a string when it is text.
func textBody(body []byte) devToolsBody {
	if len(body) == 0 {
		return emptyBody()
	}
	if !utf8.Valid(body) {
		return omittedBody("binary")
	}
	return presentBody(string(body))
}

// responseBody captures what the server sent: the page object for an
// Inertia response, otherwise the raw body when it is small text.
func (d *devTools) responseBody(header http.Header, body []byte, pageJSON []byte, captured captureState) devToolsBody {
	if pageJSON != nil {
		var value any
		if json.Unmarshal(pageJSON, &value) == nil {
			return presentBody(d.redact(value))
		}
		return omittedBody("unserializable")
	}
	contentType := strings.ToLower(header.Get("Content-Type"))
	if !isTextual(contentType) {
		if captured.size == 0 {
			return emptyBody()
		}
		return omittedBody("non-textual")
	}
	switch {
	case captured.streamed:
		return omittedBody("streamed")
	case captured.truncated:
		return omittedBody("too-large")
	case len(body) == 0:
		return emptyBody()
	}
	if strings.Contains(contentType, "json") {
		var value any
		if json.Unmarshal(body, &value) == nil {
			return presentBody(d.redact(value))
		}
	}
	return textBody(body)
}

func isTextual(contentType string) bool {
	for _, needle := range []string{"json", "text/", "xml", "javascript"} {
		if strings.Contains(contentType, needle) {
			return true
		}
	}
	return false
}

// redirectLocation is where a redirect, or an Inertia location response,
// sends the client.
func redirectLocation(header http.Header, status int) *string {
	if location := header.Get("X-Inertia-Location"); location != "" {
		return &location
	}
	if status < 300 || status >= 400 {
		return nil
	}
	return headerValue(header, "Location")
}

// componentPath finds the page component's source file by the conventional
// layouts, for the panel's "open in editor" link. Nil when none exists.
func componentPath(component string) *string {
	if component == "" || strings.Contains(component, "..") {
		return nil
	}
	for _, dir := range []string{"resources/js/pages", "resources/js/Pages"} {
		for _, ext := range []string{".tsx", ".jsx", ".vue", ".svelte", ".ts", ".js"} {
			candidate := dir + "/" + component + ext
			if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
				return &candidate
			}
		}
	}
	return nil
}

// buildEntry assembles the entry for one recorded request.
func (d *devTools) buildEntry(rec *devToolsRecording) devToolsEntry {
	page, pageJSON := parsePage(rec.header, rec.body)
	elapsed := float64(rec.finished.Sub(rec.started).Microseconds()) / 1000
	meta := devToolsMeta{
		ID:               rec.id,
		TabUUID:          headerValue(rec.request.Header, HeaderDevToolsTab),
		BatchID:          rec.batchID,
		Timestamp:        rec.started.UTC().Format("2006-01-02T15:04:05.000Z"),
		Utime:            float64(rec.started.UnixNano()) / float64(time.Second),
		Method:           rec.request.Method,
		URL:              d.redactURL(requestURL(rec.request)),
		RequestType:      requestType(rec.request, page != nil),
		Status:           rec.status,
		RedirectLocation: redirectLocation(rec.header, rec.status),
		ServerTimingMs:   &elapsed,
		VisitID:          headerValue(rec.request.Header, HeaderDevToolsVisit),
	}
	if meta.RedirectLocation != nil {
		redacted := d.redactURL(*meta.RedirectLocation)
		meta.RedirectLocation = &redacted
	}
	entry := devToolsEntry{
		Meta: meta,
		HTTP: devToolsHTTP{
			RequestHeaders:  d.headers(rec.request.Header),
			ResponseHeaders: d.headers(rec.header),
			RequestBody:     d.requestBody(rec.request, rec.requestBody, rec.requestTruncated),
			ResponseBody:    d.responseBody(rec.header, rec.body, pageJSON, rec.captured),
		},
		Props:      map[string]devToolsProp{},
		PropValues: map[string]any{},
		Route:      devToolsRoute{URI: ""},
	}
	if page != nil {
		entry.Meta.Component = &page.Component
		entry.Props = classifyProps(page, rec.probe.sharedKeys)
		if values, ok := d.redact(page.Props).(map[string]any); ok {
			entry.PropValues = values
		}
		entry.ComponentPath = componentPath(page.Component)
	}
	if route := rec.probe.route; route != nil {
		entry.Route.URI = routeURI(route.Path)
		if route.Handler != "" {
			action := route.Handler
			entry.Route.Action = &action
		}
	}
	return entry
}

// routeURI is a route's path without the method a pattern may carry.
func routeURI(path string) string {
	if _, rest, ok := strings.Cut(path, " "); ok && !strings.HasPrefix(path, "/") {
		return rest
	}
	return path
}
