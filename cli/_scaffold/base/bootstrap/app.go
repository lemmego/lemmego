package bootstrap

import (
	"lemmego.org/app"

	"github.com/lemmego/lemmego/internal/configs"
	"github.com/lemmego/lemmego/internal/listeners"
)

// App is the one description of this application: cmd/app runs it with
// app.Run(bootstrap.App()), and every test boots it with
// apptest.WithBundle(bootstrap.App()) — internal/testapp does — so the
// application under test is the application that ships.
//
// Every module reads its own configuration from the environment, and this
// application's own settings are configs.Settings. All of it is read once,
// before any provider starts, and a setting that is missing or cannot be
// read stops the boot with the whole list — see
// `go run ./cmd/app config:check`. Nothing is set globally, so each test's
// App reads its own.
func App() app.Bundle {
	return app.Bundle{
		Options:         []app.OptFunc{app.WithSettings(configs.New)},
		Providers:       LoadProviders(),
		Routes:          LoadRoutes(),
		Middlewares:     LoadMiddlewares(),
		HTTPMiddlewares: LoadHTTPMiddlewares(),
		Commands:        LoadCommands(),
		ErrMap:          LoadErrMap(),
		Listeners:       listeners.Register,
	}
}
