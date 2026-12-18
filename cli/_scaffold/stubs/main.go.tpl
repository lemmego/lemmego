package main

import (
	"log"
	"os"

	"lemmego.org/app"
	"lemmego.org/res"
	"github.com/lemmego/lemmego/bootstrap"
	"github.com/lemmego/lemmego/internal/configs"
	_ "github.com/lemmego/lemmego/internal/migrations"
)

// templatesDir holds the page templates: the error pages every project ships,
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

	// The configuration belongs to this application: configs.All reads the
	// environment and returns a map the application keeps a copy of. Nothing
	// is set globally, so a test builds its own with the same call.
	webApp := app.Configure(app.WithConfig(configs.All()))

	webApp.WithRoutes(bootstrap.LoadRoutes()).
		WithHTTPMiddlewares(bootstrap.LoadHTTPMiddlewares()).
		WithMiddlewares(bootstrap.LoadMiddlewares()).
		WithCommands(bootstrap.LoadCommands()).
		WithProviders(bootstrap.LoadProviders()).
		WithErrMap(bootstrap.LoadErrMap())

	webApp.Run()
}
