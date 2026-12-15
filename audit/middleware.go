package audit

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"lemmego.org/app"
)

// DefaultRedact matches the form fields Middleware leaves out of an entry.
var DefaultRedact = regexp.MustCompile(`(?i)password|secret|token|api_?key|card|cvc|otp`)

// DefaultMaxBody is the most of a request body Middleware reads to keep its
// fields. A larger body, or a file upload, is recorded without them.
const DefaultMaxBody = 16 << 10

// MiddlewareOptions configures Middleware.
type MiddlewareOptions struct {
	// StoreFor is the store to append to, resolved per application, as a
	// test that boots several applications needs. Required.
	StoreFor func(app.App) (Store, error)
	// Scope is the request's scope, usually its tenant; false skips the
	// request. Nil records everything in the empty scope.
	Scope func(app.Context) (string, bool)
	// Actor is who made the request, after the handler and its route's
	// authentication ran. Nil records a "system" actor.
	Actor func(app.Context) Actor
	// Paths are the path prefixes recorded; empty records every path.
	Paths []string
	// Skip matches route patterns not worth recording, such as marking a
	// message read.
	Skip *regexp.Regexp
	// Redact matches field names left out. DefaultRedact when nil.
	Redact *regexp.Regexp
	// MaxBody bounds the body read for fields. DefaultMaxBody when zero.
	MaxBody int64
	// IP is the client's address. The connection's when nil; behind a
	// proxy, give the one the application trusts.
	IP func(app.Context) string
}

// Middleware records every successful change, as an application's
// auditable surface (an admin) is changed: a POST, PUT, PATCH or DELETE
// whose handler returned no error and set no 4xx or 5xx status. The action
// is named after the matched route (see ActionName), the subject is the
// route's last param, and the metadata keeps the route and the JSON or form
// fields it was sent, redacted. Recording never fails the request; a store
// error is logged.
//
// Being named after routes, a new route is recorded without anyone having
// to remember to.
func Middleware(opts MiddlewareOptions) app.Handler {
	redact := opts.Redact
	if redact == nil {
		redact = DefaultRedact
	}
	maxBody := opts.MaxBody
	if maxBody <= 0 {
		maxBody = DefaultMaxBody
	}
	return func(c app.Context) error {
		r := c.Request()
		if !changes(r.Method) || !underPaths(r.URL.Path, opts.Paths) {
			return c.Next()
		}
		fields := requestFields(r, maxBody, redact)
		if err := c.Next(); err != nil {
			return err
		}
		if c.Status() >= 400 {
			return nil
		}
		method, pattern, found := strings.Cut(r.Pattern, " ")
		if !found || (opts.Skip != nil && opts.Skip.MatchString(pattern)) {
			return nil
		}
		scope := ""
		if opts.Scope != nil {
			var ok bool
			if scope, ok = opts.Scope(c); !ok {
				return nil
			}
		}
		actor := Actor{Kind: "system"}
		if opts.Actor != nil {
			actor = opts.Actor(c)
		}
		subject := routeSubject(r, pattern)
		for _, key := range []string{"name", "title", "label"} {
			if label, ok := fields[key].(string); ok && subject.Label == "" {
				subject.Label = label
			}
		}
		metadata := map[string]any{"route": method + " " + pattern}
		if len(fields) > 0 {
			metadata["fields"] = fields
		}
		ip := remoteIP(r)
		if opts.IP != nil {
			ip = opts.IP(c)
		}
		entry := &Entry{Scope: scope, Actor: actor, Action: ActionName(method, pattern), Subject: subject,
			Metadata: metadata, IP: ip, UserAgent: r.UserAgent()}
		store, err := opts.StoreFor(c.App())
		if err == nil {
			err = store.Append(r.Context(), entry)
		}
		if err != nil {
			slog.Warn("audit: record", "route", r.Pattern, "error", err)
		}
		return nil
	}
}

func changes(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	}
	return false
}

func underPaths(path string, prefixes []string) bool {
	if len(prefixes) == 0 {
		return true
	}
	for _, prefix := range prefixes {
		if strings.HasPrefix(path, prefix) {
			return true
		}
	}
	return false
}

// ActionName is the action a route records: its path's words after an
// /api/v1 and /admin prefix, params dropped. A path ending in a param, or
// with none, takes the method's verb: "DELETE /admin/boards/{board}" is
// boards.delete. One ending in a word after a param names its own action:
// "POST /admin/conversations/{conversation}/close" is conversations.close.
func ActionName(method, pattern string) string {
	path := strings.TrimPrefix(strings.TrimPrefix(pattern, "/api/v1"), "/admin")
	var words []string
	afterParam, endsInParam := false, false
	for _, segment := range strings.Split(strings.Trim(path, "/"), "/") {
		switch {
		case segment == "":
		case strings.HasPrefix(segment, "{"):
			afterParam, endsInParam = true, true
		default:
			endsInParam = false
			words = append(words, strings.ReplaceAll(segment, "-", "_"))
		}
	}
	name := strings.Join(words, ".")
	if afterParam && !endsInParam {
		return name
	}
	verb := map[string]string{"POST": "create", "PUT": "update", "PATCH": "update", "DELETE": "delete"}[method]
	if name == "" {
		return verb
	}
	return name + "." + verb
}

// routeSubject is the record a route names: its last param, typed by the
// param's own name ({category} is a category) or, for a generic one like
// {slug} or {id}, by the word before it, singular ("feedback/{slug}" is a
// feedback, "statuses/{id}" a status).
func routeSubject(r *http.Request, pattern string) Subject {
	segments := strings.Split(pattern, "/")
	for i := len(segments) - 1; i >= 0; i-- {
		segment := segments[i]
		if !strings.HasPrefix(segment, "{") || !strings.HasSuffix(segment, "}") {
			continue
		}
		name := strings.TrimSuffix(strings.TrimSuffix(strings.TrimPrefix(segment, "{"), "}"), "...")
		kind := name
		if genericParams[name] && i > 0 && !strings.HasPrefix(segments[i-1], "{") {
			kind = singular(strings.ReplaceAll(segments[i-1], "-", "_"))
		}
		return Subject{Type: kind, ID: r.PathValue(name)}
	}
	return Subject{}
}

// genericParams are param names that say nothing about the record.
var genericParams = map[string]bool{"id": true, "slug": true, "uuid": true, "ulid": true, "key": true}

// singular is a collection word's singular, by the common English endings:
// categories is category, statuses status, boxes box, boards board.
func singular(word string) string {
	switch {
	case strings.HasSuffix(word, "ies") && len(word) > 3:
		return strings.TrimSuffix(word, "ies") + "y"
	case strings.HasSuffix(word, "ses"), strings.HasSuffix(word, "xes"), strings.HasSuffix(word, "ches"), strings.HasSuffix(word, "shes"):
		return strings.TrimSuffix(word, "es")
	case strings.HasSuffix(word, "s") && !strings.HasSuffix(word, "ss"):
		return strings.TrimSuffix(word, "s")
	}
	return word
}

// requestFields is a JSON or form body's fields, redacted, with the body
// restored for the handler.
func requestFields(r *http.Request, max int64, redact *regexp.Regexp) map[string]any {
	contentType := r.Header.Get("Content-Type")
	if r.Body == nil || r.ContentLength > max || strings.HasPrefix(contentType, "multipart/") {
		return nil
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, max+1))
	r.Body = io.NopCloser(io.MultiReader(bytes.NewReader(body), r.Body))
	if err != nil || len(body) == 0 || int64(len(body)) > max {
		return nil
	}
	fields := map[string]any{}
	switch {
	case strings.HasPrefix(contentType, "application/json"):
		if json.Unmarshal(body, &fields) != nil {
			return nil
		}
	case strings.HasPrefix(contentType, "application/x-www-form-urlencoded"):
		values, err := url.ParseQuery(string(body))
		if err != nil {
			return nil
		}
		for key, list := range values {
			if len(list) == 1 {
				fields[key] = list[0]
			} else {
				fields[key] = list
			}
		}
	default:
		return nil
	}
	for key := range fields {
		if redact.MatchString(key) || strings.HasPrefix(key, "_") {
			delete(fields, key)
		}
	}
	return fields
}

func remoteIP(r *http.Request) string {
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return host
	}
	return r.RemoteAddr
}
