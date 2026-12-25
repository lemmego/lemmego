package main

import (
	"log"
	"os"

	"lemmego.org/app"
	"lemmego.org/res"
	"github.com/lemmego/lemmego/bootstrap"
	_ "github.com/lemmego/lemmego/internal/migrations"
)

// templatesDir holds the page templates: the error pages every project ships
// — importing res makes them the answer to a 401, 403, 404, 419 or 500 —
// and the views for the Go templates frontend.
const templatesDir = "templates"

func main() {
	// The template cache is populated explicitly rather than on import, so
	// that importing the package never depends on the working directory.
	// Nothing did populate it, which left every .gohtml render failing with
	// "not found in cache" — the error pages included.
	if _, err := os.Stat(templatesDir); err == nil {
		if err := res.LoadTemplates(templatesDir); err != nil {
			log.Fatalf("loading templates from %s: %v", templatesDir, err)
		}
	}

	// bootstrap.App() is the whole application — its settings, providers,
	// routes, middleware and commands — and the tests boot the
	// same value, so what they test is what this runs.
	app.Run(bootstrap.App())
}
