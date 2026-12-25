package app

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"

	"lemmego.org/event"
)

// ErrContextValueUnsupported reports SetContextValue called on a
// ProviderContext whose App is not one this package built, which has nowhere
// to keep the value.
var ErrContextValueUnsupported = errors.New("app: SetContextValue needs an application built by app.Configure")

// contextValues are the values every context the application hands out
// carries, set by providers at boot with SetContextValue.
//
// Published whole through an atomic pointer and never changed after: a
// request reads it with one load and no lock.
type contextValues struct {
	// slots seed each request's Ctx, so c.Value answers them from a field.
	slots [ctxSlots]ctxSlot
	// all is every value, slots' included, for the contexts that are not a
	// Ctx: a request's own context, a job's, a command's, an event's.
	all []ctxSlot
}

// lookup returns key's value and whether it was set.
func (v *contextValues) lookup(key *CtxKey) (any, bool) {
	if v == nil {
		return nil, false
	}
	for i := range v.all {
		if v.all[i].key == key {
			return v.all[i].value, true
		}
	}
	return nil, false
}

// SetContextValue makes value the answer to key on every context this
// application hands out — each request's Ctx (from a field, as SetValue's
// values are), the request's own context and every context derived from it,
// every job a worker runs, every command and scheduled job, every event
// dispatched, and apptest's App.Ctx — unless something nearer the caller set
// key itself: a context derived with context.WithValue(ctx, key, v), or
// c.SetValue on the request.
//
// It is for a value that belongs to the whole application from boot, such
// as the default database connection the ORM resolves from a context, and it
// costs a request nothing: no middleware runs and nothing is allocated. Call
// it from Provide; setting key again replaces its value.
func (p *ProviderContext) SetContextValue(key *CtxKey, value any) error {
	if key == nil {
		return errors.New("app: SetContextValue with a nil *CtxKey")
	}
	if p == nil || p.registration == nil {
		return fmt.Errorf("%w: SetContextValue(%v)", ErrRegistrationClosed, key)
	}
	a, ok := p.App.(*application)
	if !ok {
		return ErrContextValueUnsupported
	}
	registration := p.registration
	registration.registry.mu.Lock()
	open := registration.open
	registration.registry.mu.Unlock()
	if !open {
		return fmt.Errorf("%s: %w for SetContextValue(%v)", registration.provider, ErrRegistrationClosed, key)
	}
	a.setContextValue(key, value)
	return nil
}

// setContextValue publishes a copy of the application's context values with
// key set to value.
func (a *application) setContextValue(key *CtxKey, value any) {
	a.mu.Lock()
	defer a.mu.Unlock()
	next := &contextValues{}
	if current := a.contextValues.Load(); current != nil {
		next.all = append(next.all, current.all...)
	}
	replaced := false
	for i := range next.all {
		if next.all[i].key == key {
			next.all[i].value = value
			replaced = true
		}
	}
	if !replaced {
		next.all = append(next.all, ctxSlot{key: key, value: value})
	}
	copy(next.slots[:], next.all)
	a.contextValues.Store(next)
}

// ctxSeed is what a new request's Ctx starts with in its slots.
func (a *application) ctxSeed() [ctxSlots]ctxSlot {
	if values := a.contextValues.Load(); values != nil {
		return values.slots
	}
	return [ctxSlots]ctxSlot{}
}

// contextValuesOf returns where a keeps its context values, or nil for an
// App this package did not build.
func contextValuesOf(a App) *atomic.Pointer[contextValues] {
	if built, ok := a.(*application); ok {
		return &built.contextValues
	}
	return nil
}

// appCtx is the layer ContextWithApp adds: it answers the application, and
// the values its providers set with SetContextValue, read when they are
// asked for — so a context made before a provider ran (a command's, built as
// the process starts) still sees what the provider set.
type appCtx struct {
	context.Context
	app    App
	values *atomic.Pointer[contextValues]
}

func (c *appCtx) Value(key any) any {
	switch k := key.(type) {
	case appContextKey:
		return c.app
	case *CtxKey:
		if k == event.ContextKey {
			return c.app.Events()
		}
		if c.values != nil {
			if v, ok := c.values.Load().lookup(k); ok {
				return v
			}
		}
	}
	return c.Context.Value(key)
}

func (c *appCtx) String() string { return fmt.Sprintf("%v.WithApp", c.Context) }
