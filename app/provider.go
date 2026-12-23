package app

import (
	"context"
	"reflect"
)

type Provider interface {
	// Provide builds and registers services during application boot.
	Provide(*ProviderContext) error
}

type CommandProvider interface {
	// AddCommands appends the given commands to the existing ones
	AddCommands() []Command
}

type RouteProvider interface {
	// AddRoutes appends the given routes to the existing ones
	AddRoutes() RouteCallback
}

type ErrMapProvider interface {
	// AddErrMap appends the given errMap to the existing ones
	AddErrMap() ErrMap
}

type MiddlewareProvider interface {
	// AddMiddlewares appends the given middleware to the existing ones
	AddMiddlewares() []Handler
}

type PublishableProvider interface {
	// AddPublishables publishes the publishable assets
	AddPublishables() []*Publishable
}

// ShutdownProvider is an optional interface that providers can implement
// to perform cleanup when the application shuts down. Implementations should
// be safe after partial setup, including an error returned from Provide.
type ShutdownProvider interface {
	// Shutdown performs cleanup operations when the application is shutting down.
	// It receives a context for timeout control and should return any error that
	// occurs during shutdown. The context may already be cancelled when Shutdown
	// is called if the shutdown timeout has expired.
	Shutdown(ctx context.Context) error
}

// ProviderContext exposes the running application's capabilities and a
// registration handle valid for this provider's Provide call.
type ProviderContext struct {
	App
	registration *providerRegistration
}

type providerRegistration struct {
	registry *ServiceRegistry
	provider string
	open     bool // guarded by registry.mu
}

// Register publishes a finished service under exactly T.
func (p *ProviderContext) Register[T any](value T) error {
	_, err := p.register(reflect.TypeFor[T](), value, false)
	return err
}

// RegisterIfAbsent publishes a fallback service if T has no binding.
func (p *ProviderContext) RegisterIfAbsent[T any](value T) (bool, error) {
	return p.register(reflect.TypeFor[T](), value, true)
}

// ProviderFunc adapts a setup function to Provider.
type ProviderFunc func(*ProviderContext) error

func (f ProviderFunc) Provide(p *ProviderContext) error {
	return f(p)
}

// Get returns a required service or panics with its lookup error. a is an
// App, a *ProviderContext or a Context.
func Get[T any](a ServiceSource) T { return a.Services().MustGet[T]() }

// Lookup returns a typed optional service. a is an App, a *ProviderContext
// or a Context; a nil one has no services.
func Lookup[T any](a ServiceSource) (T, bool) {
	if a == nil {
		var zero T
		return zero, false
	}
	return a.Services().Lookup[T]()
}
