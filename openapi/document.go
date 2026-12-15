// Package openapi describes an application's HTTP API as an OpenAPI 3.1
// document built from the routes it registered, and serves it with a
// browsable page.
//
// The document is structural: every path, method and path parameter the
// router knows, an operation per route named after its handler, and tags
// from the path. It does not guess request or response bodies — Go handlers
// do not declare them — so it never documents a shape the code does not
// have. Describe adds what the route table cannot know.
package openapi

import (
	"regexp"
	"sort"
	"strings"
	"unicode"

	"lemmego.org/app"
)

// Document is an OpenAPI 3.1 document: the subset this package writes.
type Document struct {
	OpenAPI    string              `json:"openapi"`
	Info       Info                `json:"info"`
	Servers    []Server            `json:"servers,omitempty"`
	Paths      map[string]PathItem `json:"paths"`
	Tags       []Tag               `json:"tags,omitempty"`
	Components map[string]any      `json:"components,omitempty"`
	Security   []map[string][]any  `json:"security,omitempty"`
}

type Info struct {
	Title       string `json:"title"`
	Version     string `json:"version"`
	Description string `json:"description,omitempty"`
}

type Server struct {
	URL string `json:"url"`
}

type Tag struct {
	Name string `json:"name"`
}

// PathItem maps a lowercase HTTP method to its operation.
type PathItem map[string]*Operation

type Operation struct {
	OperationID string              `json:"operationId,omitempty"`
	Summary     string              `json:"summary,omitempty"`
	Description string              `json:"description,omitempty"`
	Tags        []string            `json:"tags,omitempty"`
	Parameters  []Parameter         `json:"parameters,omitempty"`
	RequestBody any                 `json:"requestBody,omitempty"`
	Responses   map[string]Response `json:"responses"`
}

type Parameter struct {
	Name        string `json:"name"`
	In          string `json:"in"`
	Required    bool   `json:"required"`
	Description string `json:"description,omitempty"`
	Schema      Schema `json:"schema"`
}

type Schema struct {
	Type string `json:"type"`
}

type Response struct {
	Description string `json:"description"`
	Content     any    `json:"content,omitempty"`
}

// wildcard matches a ServeMux path segment wildcard: {name} or {name...}.
var wildcard = regexp.MustCompile(`\{([A-Za-z_][A-Za-z0-9_]*)(\.\.\.)?\}`)

// Build describes the routes whose paths start with one of prefixes (every
// route when none are given). HEAD, OPTIONS and the "{$}" end anchor are left
// out: they are how the router matches, not operations a client calls.
func Build(info Info, routes []app.RouteInfo, prefixes ...string) Document {
	doc := Document{OpenAPI: "3.1.0", Info: info, Paths: map[string]PathItem{}}
	tags := map[string]bool{}
	for _, route := range routes {
		method := strings.ToLower(route.Method)
		if method == "" || method == "head" || method == "options" || !hasPrefix(route.Path, prefixes) {
			continue
		}
		path := strings.TrimSuffix(route.Path, "{$}")
		if path == "" {
			path = "/"
		}
		path = wildcard.ReplaceAllString(path, "{$1}")
		item := doc.Paths[path]
		if item == nil {
			item = PathItem{}
			doc.Paths[path] = item
		}
		tag := pathTag(path, prefixes)
		if tag != "" {
			tags[tag] = true
		}
		op := operation(method, path, route.Handler, tag)
		if spec, ok := described(route.Method, route.Path); ok {
			op.apply(spec)
		}
		item[method] = op
	}
	for name := range tags {
		doc.Tags = append(doc.Tags, Tag{Name: name})
	}
	sort.Slice(doc.Tags, func(i, j int) bool { return doc.Tags[i].Name < doc.Tags[j].Name })
	return doc
}

func operation(method, path, handler, tag string) *Operation {
	op := &Operation{
		OperationID: operationID(method, path, handler),
		Summary:     summary(handler),
		Responses:   map[string]Response{"200": {Description: "OK"}},
	}
	if tag != "" {
		op.Tags = []string{tag}
	}
	for _, match := range wildcard.FindAllStringSubmatch(path, -1) {
		op.Parameters = append(op.Parameters, Parameter{Name: match[1], In: "path", Required: true, Schema: Schema{Type: "string"}})
	}
	return op
}

func hasPrefix(path string, prefixes []string) bool {
	if len(prefixes) == 0 {
		return true
	}
	for _, prefix := range prefixes {
		prefix = strings.TrimRight(prefix, "/")
		if path == prefix || strings.HasPrefix(path, prefix+"/") {
			return true
		}
	}
	return false
}

// pathTag groups an operation by the first meaningful segment after the
// documented prefix, skipping version segments: /api/v1/admin/boards is
// "admin", /api/v1/widgets/support/messages is "widgets".
func pathTag(path string, prefixes []string) string {
	rest := path
	for _, prefix := range prefixes {
		prefix = strings.TrimRight(prefix, "/")
		if strings.HasPrefix(path, prefix+"/") {
			rest = strings.TrimPrefix(path, prefix)
			break
		}
	}
	for _, segment := range strings.Split(strings.Trim(rest, "/"), "/") {
		if segment == "" || strings.HasPrefix(segment, "{") || isVersion(segment) {
			continue
		}
		return segment
	}
	return ""
}

func isVersion(segment string) bool {
	if len(segment) < 2 || (segment[0] != 'v' && segment[0] != 'V') {
		return false
	}
	for _, r := range segment[1:] {
		if !unicode.IsDigit(r) && r != '.' {
			return false
		}
	}
	return true
}

// operationID is the handler's name, which a reader can search the code for;
// a closure, or a handler serving several routes, falls back to method and
// path so every operation stays unique.
func operationID(method, path, handler string) string {
	name := handlerName(handler)
	if name == "" || strings.Contains(name, ".func") {
		return method + strings.NewReplacer("/", "_", "{", "", "}", "").Replace(path)
	}
	return name + "_" + method
}

func handlerName(handler string) string {
	if slash := strings.LastIndexByte(handler, '/'); slash >= 0 {
		handler = handler[slash+1:]
	}
	if dot := strings.IndexByte(handler, '.'); dot >= 0 {
		handler = handler[dot+1:]
	}
	return handler
}

// summary turns AdminBoardStoreHandler into "Admin board store".
func summary(handler string) string {
	name := handlerName(handler)
	if name == "" || strings.Contains(name, ".func") {
		return ""
	}
	for _, suffix := range []string{"InvokeHandler", "Handler"} {
		name = strings.TrimSuffix(name, suffix)
	}
	var words []string
	start := 0
	runes := []rune(name)
	for i := 1; i < len(runes); i++ {
		if unicode.IsUpper(runes[i]) && !unicode.IsUpper(runes[i-1]) {
			words = append(words, string(runes[start:i]))
			start = i
		}
	}
	words = append(words, string(runes[start:]))
	sentence := strings.ToLower(strings.Join(words, " "))
	if sentence == "" {
		return ""
	}
	return strings.ToUpper(sentence[:1]) + sentence[1:]
}
