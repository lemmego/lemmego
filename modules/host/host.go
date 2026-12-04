// Package host is the seam between a host application and the modules it
// compiles in.
//
// # The contribution problem, and why it is solved with optional interfaces
//
// A module has things to tell the application before any request is served:
// its permissions, its migrations, its navigation, its default vocabulary.
// The obvious design is one Manifest struct holding all of them, and it was
// the first design here. It has two faults that only show up later.
//
// The first is that the struct must name every contribution's type, so this
// package would import an RBAC implementation, a migration package and
// whatever comes next — and an application using Casbin, or its own roles
// table, could not use the registry at all. The second is that adding a kind
// of contribution is a change to a shared struct, which every module then
// compiles against whether it contributes one or not.
//
// So a Plugin declares only its Module, and each further contribution is an
// OPTIONAL interface that the owning concern declares in its own package and
// type-asserts for. That is the idiom api/app already uses for its seven
// provider interfaces, and it has the properties the struct did not: this
// package imports nothing it does not own, a new kind of contribution is
// purely additive, and a module that contributes nothing but routes
// implements nothing but Provider.
//
// Contributors is the whole mechanism:
//
//	// rbac's concern, in the application or in rbac itself
//	type grants interface{ Permissions() []rbac.Permission }
//	for _, plugin := range host.Contributors[grants](plugins) {
//		catalog.Add(plugin.Permissions()...)
//	}
//
// # Migrations travel as Go values, not as published stubs
//
// lemmego/oauth2 publishes its schema as a stub for the application to edit,
// and that is right for a library whose tables the application owns. It is
// wrong here, and the reason is worth writing down before somebody makes
// them consistent: a compiled-in feature module's tables are not the
// application's to edit — they are the module's, versioned with its code —
// and publishing a stub per module would put twenty files in a project that
// already compiles the real thing. So a module hands over
// []*migration.Migration and the application's migrator runs them.
package host

import (
	"context"
	"fmt"

	"github.com/lemmego/api/app"

	"github.com/lemmego/modules"
)

// Plugin is the compile-time contract for a feature module.
//
// A plugin is linked into a deployment by the composition root. Its Provide
// owns framework wiring — routes, services, configuration — and its Module
// describes the entry the registry needs before requests are served.
type Plugin interface {
	app.Provider

	// Module is the registry entry. Called at boot and never per request, so
	// it may be built rather than returned from a field.
	Module() modules.Module
}

// Contributors returns the plugins that implement C, in the order given.
//
// C is an optional interface declared by whatever consumes the
// contribution — see the package comment. A plugin that does not implement
// it is skipped rather than reported, because not contributing is the normal
// case: most modules declare no vocabulary and many declare no permissions.
func Contributors[C any](plugins []Plugin) []C {
	var found []C
	for _, plugin := range plugins {
		if contributor, ok := any(plugin).(C); ok {
			found = append(found, contributor)
		}
	}
	return found
}

// RegistryOf builds and validates the registry from the plugins this build
// links.
//
// Validated here rather than on first use: a dependency that no plugin
// registers, or a cycle in the graph, is a declaration error — and the only
// honest moment to report one is before the application serves anything. A
// tenant discovering it when somebody ticks a box would be a 500 in a
// settings screen.
func RegistryOf(plugins ...Plugin) (*modules.Registry, error) {
	registry := modules.NewRegistry()
	for _, plugin := range plugins {
		if err := registry.Add(plugin.Module()); err != nil {
			return nil, fmt.Errorf("host: %T: %w", plugin, err)
		}
	}
	if err := registry.Validate(); err != nil {
		return nil, fmt.Errorf("host: %w", err)
	}
	return registry, nil
}

// Providers adapts plugins to the slice LoadProviders returns, so a
// composition root can declare its plugins once and pass them both here and
// to RegistryOf rather than listing them twice.
func Providers(plugins ...Plugin) []app.Provider {
	providers := make([]app.Provider, 0, len(plugins))
	for _, plugin := range plugins {
		providers = append(providers, plugin)
	}
	return providers
}

type contextKey struct{}

// WithSet puts a tenant's enabled modules on a context.
//
// The application's own middleware calls this, having read the set from
// wherever it keeps it — a cache, a table, a configuration file — because
// this package has no opinion about any of those and importing one would
// make it have one.
func WithSet(ctx context.Context, set modules.Set) context.Context {
	return context.WithValue(ctx, contextKey{}, set)
}

// SetFrom reads the set back.
//
// The bool means the middleware ran. False is a wiring mistake, not a tenant
// with no features — and the difference matters, because the second is a
// legitimate answer and the first is not. Everything below treats them
// differently for exactly that reason.
func SetFrom(c app.Context) (modules.Set, bool) {
	set, ok := c.RequestContext().Value(contextKey{}).(modules.Set)
	return set, ok
}

// Options configures the guards.
type Options struct {
	// SetOf reads the enabled set for a request. Defaults to SetFrom, which
	// reads what WithSet put on the context.
	SetOf func(app.Context) (modules.Set, bool)

	// Registry is consulted so that a core module is enabled even if the set
	// does not name it. Optional: without it, the set is taken literally,
	// which is correct for a set the application already unioned.
	Registry *modules.Registry
}

func (o Options) setOf() func(app.Context) (modules.Set, bool) {
	if o.SetOf != nil {
		return o.SetOf
	}
	return SetFrom
}

func (o Options) enabled(set modules.Set, name string) bool {
	if o.Registry != nil {
		if module, registered := o.Registry.Get(name); registered && module.Core {
			return true
		}
	}
	return set.Enabled(name)
}

// RequireModule refuses a request for a feature this tenant does not have.
//
// # 404 and not 403
//
// A tenant should not learn what it has not bought. 403 says "this exists
// and you may not have it", which is a sales catalogue readable off a status
// code — and for a competitor holding a trial account it is a list of what
// everybody else is paying for. 404 says the same thing as a misspelled URL.
//
// It is also the honest answer: with the module off, the feature genuinely
// is not part of this tenant's application. The route exists in the binary,
// which is an implementation detail of how the software was built, and a
// status code is not the place to disclose it.
//
// A set that was never loaded is a 500 and says so, rather than 404ing —
// which would be indistinguishable from the feature being switched off, and
// would send somebody to a settings screen to turn on something that is
// already on.
func RequireModule(name string, opts ...Options) app.Handler {
	options := first(opts)
	setOf := options.setOf()
	return func(c app.Context) error {
		set, loaded := setOf(c)
		if !loaded {
			return c.InternalServerError(fmt.Errorf(
				"modules: the enabled set was not loaded for %s; is the route group "+
					"behind the middleware that calls host.WithSet?", c.Request().URL.Path))
		}
		if !options.enabled(set, name) {
			return c.NotFound(fmt.Errorf("modules: %q is not enabled for this tenant", name))
		}
		return c.Next()
	}
}

// Enabled reports whether a module is on for this request, for a handler or
// a template that wants to vary rather than refuse.
func Enabled(c app.Context, name string, opts ...Options) bool {
	options := first(opts)
	set, loaded := options.setOf()(c)
	if !loaded {
		return false
	}
	return options.enabled(set, name)
}

func first(opts []Options) Options {
	if len(opts) > 0 {
		return opts[0]
	}
	return Options{}
}

// Guards is what a host supplies to a module that contributes routes.
//
// The route group itself stays host-owned, and that is the decision this
// type exists to express: a module receives the security boundary and not
// the router. It cannot mount a route outside the group, cannot reorder the
// middleware, and cannot choose not to be behind the tenant transaction —
// because it never holds the thing that would let it.
//
// Every field is a function rather than a value so that a module compiles
// against the shape and not against the host's identity types: UserID
// answers a string, not the application's user struct, and TermsOf answers
// this package's Term.
type Guards struct {
	// Middleware runs before every route in the group: surface assertion,
	// authentication, the tenant transaction, whatever loads the set.
	Middleware []app.Handler

	// APIMiddleware is the host's API-specific security stack. A host can use
	// it to require bearer credentials and API scopes without changing the
	// browser/session middleware used by web routes. Modules that contribute
	// API routes should fail closed when this stack is absent.
	APIMiddleware []app.Handler

	// RequireModule and RequirePermission are the two per-route guards. A
	// module names its own module and its own permission codes, so the host
	// supplies the mechanism and the module supplies the policy.
	RequireModule     func(name string) app.Handler
	RequirePermission func(code string) app.Handler

	// Subject identifies the signed-in reader as the host spells it —
	// qualified, so a module can use it as a key without knowing which
	// population it came from. False means nobody is signed in.
	Subject func(app.Context) (string, bool)

	// TermsOf is this tenant's resolved vocabulary, for a module rendering a
	// label. False means the middleware that resolves it did not run, which
	// a module should treat as "use my defaults" rather than as an error.
	TermsOf func(app.Context) (map[string]modules.Term, bool)

	// Navigation is the links this reader should see, so a module rendering
	// a shell does not have to rebuild the filter.
	Navigation func(app.Context) []modules.NavigationItem
}
