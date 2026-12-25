package app

import (
	"context"
	"net/http"
	"time"

	"lemmego.org/ctxkey"
	"lemmego.org/event"
)

// A *Ctx is a context.Context, so a handler passes c wherever a context is
// wanted — orm queries, cache, queue, notify, mail — instead of
// c.RequestContext():
//
//	posts, err := cache.Remember(c, "posts:front", time.Hour, load)
//
// Deadline, Done, Err and Value read the request's context at the moment they
// are called rather than one captured when the Ctx was built, so a middleware
// that replaces the request with SetRequest is seen by everything after it.
//
// Like the request's own context, c is cancelled when the request ends: a
// goroutine that outlives the request must not keep c (or anything derived
// from it) as its context. Give it context.WithoutCancel(c) or a context of
// its own.
var _ context.Context = (*Ctx)(nil)

// Deadline reports the request context's deadline.
func (c *Ctx) Deadline() (deadline time.Time, ok bool) {
	return c.requestContext().Deadline()
}

// Done is the request context's Done channel: closed when the client goes
// away or the server cancels the request.
func (c *Ctx) Done() <-chan struct{} {
	return c.requestContext().Done()
}

// Err is the request context's error once Done is closed.
func (c *Ctx) Err() error {
	return c.requestContext().Err()
}

// Value answers a context lookup.
//
// A *CtxKey set with SetValue, the application serving the request and its
// event listeners (event.ContextKey) are answered from fields of the Ctx
// without walking the request context's chain; every other key is looked up
// on the request's context.
func (c *Ctx) Value(key any) any {
	switch k := key.(type) {
	case *CtxKey:
		if k == event.ContextKey && c.app != nil {
			return c.app.Events()
		}
		c.mu.Lock()
		for i := range c.slots {
			if c.slots[i].key == k {
				v := c.slots[i].value
				c.mu.Unlock()
				return v
			}
		}
		c.mu.Unlock()
	case appContextKey:
		if c.app != nil {
			return c.app
		}
	case ctxCycleProbe:
		if k.target == c {
			return c
		}
	}
	return c.requestContext().Value(key)
}

// requestContext is the current request's context, read under the lock
// SetRequest and Set write under.
func (c *Ctx) requestContext() context.Context {
	c.mu.Lock()
	r := c.request
	c.mu.Unlock()
	if r == nil {
		return context.Background()
	}
	return r.Context()
}

// A CtxKey is a context key whose value a *Ctx keeps in a field of its own,
// so c.Value(key) finds it without walking the request context's chain. It is
// for values read on every query or call a request makes — the database
// connection or transaction a module resolves from its context — where the
// chain walk would be paid each time.
//
// Declare one per value, once, at package level:
//
//	var connKey = app.NewCtxKey("orm.connection")
//
// and set it from a middleware with c.SetValue(connKey, conn). Keys compare
// by pointer, so two packages cannot collide however they name theirs.
//
// A value every context of the application should carry from boot — the
// default database connection — is set once by a provider with
// ProviderContext.SetContextValue instead.
//
// The type is declared in the leaf package lemmego.org/ctxkey, so a
// package that cannot import app can declare a key too.
type CtxKey = ctxkey.Key

// NewCtxKey returns a new key; the name is for printing only.
func NewCtxKey(name string) *CtxKey { return ctxkey.New(name) }

// ctxSlots is how many CtxKey values a Ctx keeps in fields. A key set beyond
// them still works, answered from the request context instead.
const ctxSlots = 3

type ctxSlot struct {
	key   *CtxKey
	value any
}

// SetValue stores value under key for the rest of the request.
//
// c.Value(key) answers it from a field of the Ctx, so it costs the same
// however many values the request context carries. It is also put on the
// request's context, so c.RequestContext(), c.Request().Context() and every
// context derived from either see it too. Setting a key again replaces its
// value.
//
// Call it from a middleware, before the handler starts anything concurrent
// with c.
func (c *Ctx) SetValue(key *CtxKey, value any) {
	if key == nil {
		panic("app: SetValue with a nil *CtxKey")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	stored := false
	for i := range c.slots {
		if c.slots[i].key == key || c.slots[i].key == nil {
			c.slots[i] = ctxSlot{key: key, value: value}
			stored = true
			break
		}
	}
	if c.request != nil {
		c.request = c.request.WithContext(context.WithValue(c.request.Context(), key, value))
	} else if !stored {
		panic("app: SetValue on a Ctx with no request, and every field taken")
	}
}

// ctxCycleProbe asks a context chain whether it passes through target.
type ctxCycleProbe struct{ target *Ctx }

// derivedFrom reports whether r's context passes through c, as
// r.WithContext(context.WithValue(c, k, v)) does.
func (c *Ctx) derivedFrom(r *http.Request) bool {
	return r != nil && r.Context().Value(ctxCycleProbe{target: c}) != nil
}
