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

	// Every module reads its own configuration from the environment, and
	// this application's own settings are configs.Settings. All of it is read
	// once, before any provider starts, and a setting that is missing or
	// cannot be read stops the boot with the whole list — see
	// `go run ./cmd/app config:check`. Nothing is set globally, so a test
	// builds its own with apptest.WithSettings(configs.New).
	webApp := app.Configure(app.WithSettings(configs.New))

	webApp.WithRoutes(bootstrap.LoadRoutes()).
		WithHTTPMiddlewares(bootstrap.LoadHTTPMiddlewares()).
		WithMiddlewares(bootstrap.LoadMiddlewares()).
		WithCommands(bootstrap.LoadCommands()).
		WithProviders(bootstrap.LoadProviders()).
		WithErrMap(bootstrap.LoadErrMap())

	webApp.Run()
}
