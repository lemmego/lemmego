package app

import "lemmego.org/event"

// Bundle is the one description of an application — its options, providers,
// routes, middleware, commands and error map — which main runs and a test
// boots, so the application under test is the application that ships:
//
//	// bootstrap/app.go
//	func App() app.Bundle {
//	    return app.Bundle{
//	        Options:         []app.OptFunc{app.WithSettings(configs.New)},
//	        Providers:       LoadProviders(),
//	        Routes:          LoadRoutes(),
//	        Middlewares:     LoadMiddlewares(),
//	        HTTPMiddlewares: LoadHTTPMiddlewares(),
//	        Commands:        LoadCommands(),
//	        Listeners:       listeners.Register,
//	    }
//	}
//
//	// cmd/app/main.go
//	func main() { app.Run(bootstrap.App()) }
//
// and apptest.WithBundle(bootstrap.App()) in a test. It is plain data: each
// field is what the matching With… method or option takes, and a nil field
// registers nothing.
type Bundle struct {
	// Options configure the application, in order: app.WithSettings(…),
	// app.WithOverride(…), app.WithEnv(…).
	Options         []OptFunc
	Providers       []Provider
	Routes          []RouteCallback
	Middlewares     []Handler
	HTTPMiddlewares []HTTPMiddleware
	Commands        []Command
	// ErrMap answers particular errors its own way. Without an entry, an
	// error with a status gets the built-in answer: a redirect back for an
	// Inertia request, templates/<status>.page.gohtml for a browser when
	// lemmego.org/res is imported, and JSON otherwise.
	ErrMap ErrMap
	// Listeners registers the application's event listeners, before any
	// provider runs: internal/listeners.Register in a scaffolded project.
	Listeners func(*event.Listeners)
}

// Configure builds the application the bundle describes, with extra
// options applied after the bundle's own, ready to Boot or Run.
func (b Bundle) Configure(extra ...OptFunc) AppEngine {
	options := make([]OptFunc, 0, len(b.Options)+len(extra))
	options = append(append(options, b.Options...), extra...)
	if b.Listeners != nil {
		options = append(options, WithListeners(b.Listeners))
	}
	engine := Configure(options...)
	if len(b.Providers) > 0 {
		engine.WithProviders(b.Providers)
	}
	if len(b.Routes) > 0 {
		engine.WithRoutes(b.Routes)
	}
	if len(b.Middlewares) > 0 {
		engine.WithMiddlewares(b.Middlewares)
	}
	if len(b.HTTPMiddlewares) > 0 {
		engine.WithHTTPMiddlewares(b.HTTPMiddlewares)
	}
	if len(b.Commands) > 0 {
		engine.WithCommands(b.Commands)
	}
	if b.ErrMap != nil {
		engine.WithErrMap(b.ErrMap)
	}
	return engine
}

// Run builds the application the bundle describes and runs it: the web
// server, or the command the process was started with.
func Run(b Bundle) { b.Configure().Run() }
