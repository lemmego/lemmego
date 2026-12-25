package apptest

import "lemmego.org/app"

// WithBundle boots the application the bundle describes — its options,
// providers, routes, middleware and error map — as main runs it, so one
// option replaces the list each test would otherwise repeat:
//
//	a := apptest.New(t, apptest.WithBundle(bootstrap.App()), apptest.WithScratchDB())
//
// Options after it add to the bundle and override it: WithEnv, Override and
// WithProviders apply after the bundle's own. The bundle's commands are not
// a test's concern and are left out.
//
// A project's internal/testapp wraps this once, so a test is one line:
//
//	a := testapp.New(t)
func WithBundle(b app.Bundle) Option {
	return func(o *options) {
		o.appOpts = append(o.appOpts, b.Options...)
		o.providers = append(o.providers, b.Providers...)
		o.routes = append(o.routes, b.Routes...)
		o.middlewares = append(o.middlewares, b.Middlewares...)
		o.httpMiddlewares = append(o.httpMiddlewares, b.HTTPMiddlewares...)
		if b.ErrMap != nil {
			o.errMap = b.ErrMap
		}
	}
}
