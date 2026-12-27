package inertia

import (
	"context"
	"net/http"
	"sync"

	"github.com/romsar/gonertia/v3"
	"lemmego.org/orm"
)

// A page's props are resolved each in a goroutine of its own, which is
// what makes several slow props cost the slowest rather than their sum. A
// request inside a transaction — a tenant middleware's orm.UseTx — cannot
// have that: every prop's query runs on the transaction's one connection,
// which runs one statement at a time (the ORM refuses a second with
// orm.ErrConcurrentTx), and a prop opening orm.Transaction(c, …) takes a
// savepoint of the same transaction under its siblings' statements. So
// there the props a response resolves take turns: each lazy prop — a
// closure, or a value whose Prop methods compute it — runs alone, while
// which props are resolved at all (a partial reload's only and except, a
// deferred prop's first load) is decided exactly as before. A request with
// no transaction keeps resolving them at once.

// propsOneAtATime returns the request and the page's props with every lazy
// prop among them — the page's own, the middleware's (SetProp) and the
// shared ones — made to take a turn under one lock, when the request runs
// in a transaction; otherwise it returns them as they were.
func propsOneAtATime(r *http.Request, props, shared gonertia.Props) (*http.Request, gonertia.Props) {
	if _, inTx := orm.TxFrom(r.Context()); !inTx {
		return r, props
	}
	turn := &sync.Mutex{}
	page := make(gonertia.Props, len(props))
	for key, value := range props {
		page[key] = takingTurns(value, turn)
	}
	// The shared props and the middleware's are merged by the renderer,
	// shared first; giving it both as the middleware's, in that order,
	// keeps which one wins.
	ctx := r.Context()
	set := gonertia.PropsFromContext(ctx)
	merged := make(gonertia.Props, len(shared)+len(set))
	for key, value := range shared {
		merged[key] = takingTurns(value, turn)
	}
	for key, value := range set {
		merged[key] = takingTurns(value, turn)
	}
	if len(merged) > 0 {
		ctx = gonertia.SetProps(ctx, merged)
	}
	return r.WithContext(ctx), page
}

// takingTurns makes value resolve under turn: a wrapper keeps its kind —
// optional, deferred, merged, scrolled — with its value made to take turns,
// a closure is wrapped in one of the same shape, and a value whose Prop
// methods compute it becomes a closure that calls them. Anything else is
// already resolved and is returned as it is.
func takingTurns(value any, turn *sync.Mutex) any {
	switch typed := value.(type) {
	case gonertia.OptionalProp:
		typed.Value = takingTurns(typed.Value, turn)
		return typed
	case gonertia.DeferProp:
		typed.Value = takingTurns(typed.Value, turn)
		return typed
	case gonertia.AlwaysProp:
		typed.Value = takingTurns(typed.Value, turn)
		return typed
	case gonertia.OnceProp:
		typed.Value = takingTurns(typed.Value, turn)
		return typed
	case gonertia.MergeProps:
		typed.Value = takingTurns(typed.Value, turn)
		return typed
	case gonertia.ScrollProp:
		typed.Value = takingTurns(typed.Value, turn)
		return typed
	case func() any:
		return func() any { turn.Lock(); defer turn.Unlock(); return typed() }
	case func(context.Context) any:
		return func(ctx context.Context) any { turn.Lock(); defer turn.Unlock(); return typed(ctx) }
	case func() (any, error):
		return func() (any, error) { turn.Lock(); defer turn.Unlock(); return typed() }
	case func(context.Context) (any, error):
		return func(ctx context.Context) (any, error) { turn.Lock(); defer turn.Unlock(); return typed(ctx) }
	case gonertia.Proper, gonertia.TryProper, gonertia.ProperWithContext, gonertia.TryProperWithContext:
		return func(ctx context.Context) (any, error) {
			turn.Lock()
			defer turn.Unlock()
			return resolveProper(ctx, typed)
		}
	}
	return value
}

// resolveProper computes a value from its Prop methods as the renderer
// would, the closure it may return included.
func resolveProper(ctx context.Context, value any) (_ any, err error) {
	switch proper := value.(type) {
	case gonertia.Proper:
		value = proper.Prop()
	case gonertia.TryProper:
		if value, err = proper.TryProp(); err != nil {
			return nil, err
		}
	case gonertia.ProperWithContext:
		value = proper.PropWithContext(ctx)
	case gonertia.TryProperWithContext:
		if value, err = proper.TryPropWithContext(ctx); err != nil {
			return nil, err
		}
	}
	switch typed := value.(type) {
	case func() any:
		return typed(), nil
	case func(context.Context) any:
		return typed(ctx), nil
	case func() (any, error):
		return typed()
	case func(context.Context) (any, error):
		return typed(ctx)
	}
	return value, nil
}
