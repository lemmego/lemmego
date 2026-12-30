package cli

import (
	"bytes"
	"html/template"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// The scaffold's error pages render on their own: lemmego.org/res parses each
// page and then the layout, and the result loads no stylesheet a project has
// to build first and no script nothing ships. They used to ask for
// /static/css/dist.css and /static/js/htmx.min.js, so a new project's 404
// rendered unstyled and fetched a script that did not exist.
func TestScaffoldErrorPagesAreSelfContained(t *testing.T) {
	dir := filepath.Join("_scaffold", "base", "templates")
	for status, heading := range map[int]string{
		401: "Sign in to continue", 403: "You can't open this page", 404: "Page not found",
		419: "Your session expired", 500: "Something went wrong",
	} {
		page := filepath.Join(dir, strconv.Itoa(status)+".page.gohtml")
		// The order res uses: the page, then the layouts beside it.
		tmpl, err := template.New(filepath.Base(page)).ParseFiles(page)
		if err != nil {
			t.Fatalf("%d: %v", status, err)
		}
		if tmpl, err = tmpl.ParseFiles(filepath.Join(dir, "base.layout.gohtml")); err != nil {
			t.Fatalf("%d: %v", status, err)
		}
		var out bytes.Buffer
		if err := tmpl.Execute(&out, map[string]any{"title": strconv.Itoa(status), "message": "Not Found", "status": status}); err != nil {
			t.Fatalf("%d: %v", status, err)
		}
		html := out.String()
		for _, want := range []string{"<h1>" + heading + "</h1>", "Error " + strconv.Itoa(status), "<style>", `href="/"`} {
			if !strings.Contains(html, want) {
				t.Errorf("%d page lacks %q", status, want)
			}
		}
		for _, banned := range []string{"<script", `rel="stylesheet"`, "htmx", "dist.css"} {
			if strings.Contains(html, banned) {
				t.Errorf("%d page still loads %q", status, banned)
			}
		}
	}
}

// No scaffold layout loads htmx. The templ layouts asked for
// /static/js/htmx.min.js, which no project is given and no scaffolded page
// uses, so every page made a request that answered 404.
func TestScaffoldTemplLayoutsLoadNoHTMX(t *testing.T) {
	layouts, err := filepath.Glob(filepath.Join("_scaffold", "overlays", "*", "templates", "base-layout.templ"))
	if err != nil || len(layouts) == 0 {
		t.Fatalf("no templ layouts found: %v", err)
	}
	for _, layout := range layouts {
		data, err := os.ReadFile(layout)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(strings.ToLower(string(data)), "htmx") {
			t.Errorf("%s still loads htmx", layout)
		}
	}
}
