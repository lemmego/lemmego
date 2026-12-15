package openapi

import (
	"encoding/json"
	"html/template"
	"net/http"
	"os"
	"strings"

	"lemmego.org/app"
)

// Provider serves the application's API description: the OpenAPI document
// at DocsPath+".json" and a page to browse it at DocsPath.
//
//	&openapi.Provider{
//	    Info:     openapi.Info{Title: "Productshore API", Version: "1.0.0"},
//	    Prefixes: []string{"/api"},
//	}
//
// The document lists every route, so it is closed by default outside a
// development environment: Authorize decides, and without one only an
// APP_ENV of local, development, dev or testing is let in — as Laravel's
// Scramble restricted its docs to the local environment.
type Provider struct {
	Info Info
	// Prefixes limits the document to routes under these paths. Empty
	// documents every route.
	Prefixes []string
	// DocsPath is where the page is served; the document is at
	// DocsPath+".json". Defaults to /docs/api.
	DocsPath string
	// Authorize, when set, decides who may read the docs.
	Authorize func(c app.Context) bool
	// Servers are the base URLs the API is called at. ServersFor, when
	// set, gives them per request: an API on each tenant's own host.
	Servers    []Server
	ServersFor func(c app.Context) []Server
	// BearerAuth documents every operation as taking an
	// Authorization: Bearer token, with BearerDescription saying what it is.
	BearerAuth        bool
	BearerDescription string
}

func (p *Provider) Provide(*app.ProviderContext) error { return nil }

func (p *Provider) AddRoutes() app.RouteCallback {
	return func(a app.App) {
		path := p.docsPath()
		a.Router().Get(path+".json", func(c app.Context) error {
			if !p.allowed(c) {
				return c.SetStatus(http.StatusForbidden).JSON(app.M{"message": "Forbidden."})
			}
			// Built on request: the route table is complete only once every
			// route callback has run, which is after this one.
			doc := Build(p.Info, a.Router().Routes(), p.Prefixes...)
			// The docs are not operations of the API they describe.
			delete(doc.Paths, path)
			delete(doc.Paths, path+".json")
			doc.Servers = p.Servers
			if p.ServersFor != nil {
				doc.Servers = p.ServersFor(c)
			}
			if p.BearerAuth {
				scheme := map[string]any{"type": "http", "scheme": "bearer"}
				if p.BearerDescription != "" {
					scheme["description"] = p.BearerDescription
				}
				doc.Components = map[string]any{"securitySchemes": map[string]any{"bearerAuth": scheme}}
				doc.Security = []map[string][]any{{"bearerAuth": {}}}
			}
			encoded, err := json.MarshalIndent(doc, "", "  ")
			if err != nil {
				return err
			}
			c.SetHeader("Content-Type", "application/json; charset=utf-8")
			_, err = c.Write(encoded)
			return err
		})
		a.Router().Get(path, func(c app.Context) error {
			if !p.allowed(c) {
				return c.SetStatus(http.StatusForbidden).JSON(app.M{"message": "Forbidden."})
			}
			c.SetHeader("Content-Type", "text/html; charset=utf-8")
			return docsPage.Execute(c.ResponseWriter(), map[string]string{"Title": p.title(), "Document": path + ".json"})
		})
	}
}

func (p *Provider) docsPath() string {
	if p.DocsPath == "" {
		return "/docs/api"
	}
	return "/" + strings.Trim(p.DocsPath, "/")
}

func (p *Provider) title() string {
	if p.Info.Title == "" {
		return "API"
	}
	return p.Info.Title
}

func (p *Provider) allowed(c app.Context) bool {
	if p.Authorize != nil {
		return p.Authorize(c)
	}
	return DevelopmentEnvironment(os.Getenv("APP_ENV"))
}

// DevelopmentEnvironment reports whether an APP_ENV value names a place the
// docs may be open without an Authorize hook.
func DevelopmentEnvironment(env string) bool {
	switch strings.ToLower(strings.TrimSpace(env)) {
	case "local", "development", "dev", "testing", "test":
		return true
	}
	return false
}

// docsPage renders the document with Stoplight Elements, the viewer Laravel's
// Scramble used, pinned to a version.
var docsPage = template.Must(template.New("docs").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{.Title}}</title>
<script src="https://unpkg.com/@stoplight/elements@9.0.29/web-components.min.js"></script>
<link rel="stylesheet" href="https://unpkg.com/@stoplight/elements@9.0.29/styles.min.css">
<style>html,body{height:100%;margin:0}</style>
</head>
<body>
<elements-api apiDescriptionUrl="{{.Document}}" router="hash" layout="sidebar"></elements-api>
</body>
</html>
`))
