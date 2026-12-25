// Package event is typed events: the payload's type is the subscription.
//
// An event is a plain struct; there is no Event interface and no name.
// A listener is a function of that type, and dispatching a value reaches
// every listener of its type:
//
//	// internal/events
//	type UserRegistered struct{ UserID uint64 }
//
//	// internal/listeners
//	func Register(l *event.Listeners) {
//		event.Listen(l, func(ctx context.Context, e events.UserRegistered) error {
//			return audit.Record(ctx, "user.registered", e.UserID)
//		})
//		event.ListenQueued(l, func(e events.UserRegistered) *jobs.SendWelcome {
//			return &jobs.SendWelcome{UserID: e.UserID}
//		})
//	}
//
//	// a handler
//	if err := event.Dispatch(c, events.UserRegistered{UserID: user.ID}); err != nil {
//		return err
//	}
//
// Listeners run synchronously, on the dispatching goroutine, in the order
// they were registered, and every one of them runs: Dispatch returns their
// errors joined (errors.Join; a single error is returned as it is), so one
// failing listener neither hides another's error nor stops the rest. A
// listener that panics is recovered and its panic returned as a *PanicError
// among the others. Mark a listener StopOnError to have the ones after it
// skipped when it fails.
//
// A queued listener (ListenQueued) turns the event into a job and dispatches
// it onto the application's queue; its error is the enqueue's. The job's type
// is registered when the listener is. The job runs on a worker with the
// application's context — its configuration, its default database
// connection — and not the dispatching request's: put what the job needs in
// its fields.
//
// Each application has its own table of listeners, *Listeners, which every
// context it hands out carries — a request's, a job's, a command's — so
// Dispatch(ctx, e) reaches the listeners of the application ctx belongs to,
// and two applications in one process (two tests) never hear each other's
// events. The table is immutable once published: dispatch takes no lock and
// copies nothing, and with no listener for a type it costs one map lookup.
//
// The string events of v0.7 — app.On(name, fn) and DispatchContext(ctx,
// name, payload) — still work in v0.8 and are deprecated; v0.9 removes them.
// See eventtest for a test double.
package event

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"runtime/debug"
	"sync"
	"sync/atomic"

	"lemmego.org/ctxkey"
	"lemmego.org/tasker"
)

// ErrNoListeners is returned by Dispatch when ctx carries no application,
// and so no table of listeners: a context.Background a goroutine started
// with, say. Dispatch from a request's, a job's or a command's context, or
// derive one with app.ContextWithApp.
var ErrNoListeners = errors.New("event: the context carries no application, so there are no listeners to dispatch to; " +
	"dispatch from a request, job or command context, or one made with app.ContextWithApp")

// ErrNoQueue is a queued listener's error when the application has no queue
// to dispatch its job onto.
var ErrNoQueue = errors.New("event: a queued listener needs the application's queue; register the queue provider")

// ContextKey is the key a context answers with its application's
// *Listeners. Every context an application hands out answers it; use
// FromContext to read it and WithListeners to set it on a context made
// outside an application.
var ContextKey = ctxkey.New("event.listeners")

// Listeners is one application's table of event listeners: a.Events().
//
// Listen and ListenQueued add to it — at boot, from a provider or the
// bundle's Listeners function — and each addition publishes a new table,
// so a dispatch already running is not disturbed.
type Listeners struct {
	mu      sync.Mutex // serialises additions
	table   atomic.Pointer[table]
	hook    atomic.Pointer[interceptor]
	enqueue atomic.Pointer[func(context.Context, tasker.Job) error]
}

type table map[reflect.Type][]*Listener

type interceptor struct {
	fn func(ctx context.Context, e any) bool
}

// New returns an empty table. An application makes its own; a program that
// uses events without one makes one here and puts it on its contexts with
// WithListeners.
func New() *Listeners {
	l := &Listeners{}
	l.table.Store(&table{})
	return l
}

// Events returns l, so a *Listeners is a Registrar.
func (l *Listeners) Events() *Listeners { return l }

// Registrar is anything listeners can be added to: an app.App, a provider's
// *app.ProviderContext, or the *Listeners itself.
type Registrar interface {
	Events() *Listeners
}

// Listener is one registered listener.
type Listener struct {
	typed   any                              // func(context.Context, E) error
	untyped func(context.Context, any) error // the same, for DispatchValue
	stop    atomic.Bool
}

// StopOnError skips the listeners registered after this one, for the
// dispatch in which it returns an error or panics. The error is returned as
// usual.
func (ln *Listener) StopOnError() *Listener {
	ln.stop.Store(true)
	return ln
}

// add publishes a copy of the table with ln appended to t's listeners.
func (l *Listeners) add(t reflect.Type, ln *Listener) {
	l.mu.Lock()
	defer l.mu.Unlock()
	cur := *l.table.Load()
	next := make(table, len(cur)+1)
	for k, v := range cur {
		next[k] = v
	}
	list := make([]*Listener, 0, len(cur[t])+1)
	next[t] = append(append(list, cur[t]...), ln)
	l.table.Store(&next)
}

// Listen registers fn for every event of type E, after the listeners of E
// already registered. The static type is the subscription: Dispatch with a
// value of type E reaches it.
func Listen[E any](r Registrar, fn func(context.Context, E) error) *Listener {
	if fn == nil {
		panic("event: Listen with a nil function")
	}
	l := listenersOf(r)
	ln := &Listener{
		typed: fn,
		untyped: func(ctx context.Context, e any) error {
			return fn(ctx, e.(E))
		},
	}
	l.add(reflect.TypeFor[E](), ln)
	return ln
}

// ListenQueued registers a listener that turns each event of type E into a
// job and dispatches it onto the application's queue. It registers the job
// type J, unless it is registered already. The listener's error is the
// enqueue's; returning a nil job queues nothing.
func ListenQueued[E any, J tasker.Job](r Registrar, fn func(E) J) *Listener {
	if fn == nil {
		panic("event: ListenQueued with a nil function")
	}
	if !tasker.Registered[J]() {
		tasker.Register[J]()
	}
	l := listenersOf(r)
	return Listen(l, func(ctx context.Context, e E) error {
		job := fn(e)
		if isNil(job) {
			return nil
		}
		enqueue := l.enqueue.Load()
		if enqueue == nil {
			return fmt.Errorf("%w (dispatching %s for %s)", ErrNoQueue, reflect.TypeFor[J](), reflect.TypeFor[E]())
		}
		return (*enqueue)(ctx, job)
	})
}

func isNil(job tasker.Job) bool {
	if job == nil {
		return true
	}
	v := reflect.ValueOf(job)
	return v.Kind() == reflect.Pointer && v.IsNil()
}

// UseQueue gives queued listeners the function that dispatches their jobs.
// The queue provider calls it with its manager's Dispatch at boot.
func (l *Listeners) UseQueue(enqueue func(context.Context, tasker.Job) error) {
	if enqueue == nil {
		l.enqueue.Store(nil)
		return
	}
	l.enqueue.Store(&enqueue)
}

func listenersOf(r Registrar) *Listeners {
	if r == nil {
		panic("event: listeners registered on nil")
	}
	l := r.Events()
	if l == nil {
		panic(fmt.Sprintf("event: %T has no listener table", r))
	}
	return l
}

// FromContext returns the listeners of the application ctx belongs to.
func FromContext(ctx context.Context) (*Listeners, bool) {
	if ctx == nil {
		return nil, false
	}
	l, ok := ctx.Value(ContextKey).(*Listeners)
	return l, ok && l != nil
}

// WithListeners returns a copy of ctx whose events go to l, for code that
// builds a context outside an application.
func WithListeners(ctx context.Context, l *Listeners) context.Context {
	return context.WithValue(ctx, ContextKey, l)
}

// Dispatch delivers e to the listeners of its type, in the application ctx
// belongs to, and returns their errors joined. See the package
// documentation for the order, the errors and panics.
func Dispatch[E any](ctx context.Context, e E) error {
	l, ok := FromContext(ctx)
	if !ok {
		return ErrNoListeners
	}
	return dispatch(l, ctx, e)
}

// DispatchTo is Dispatch to the listeners of l, whatever ctx carries.
func DispatchTo[E any](l *Listeners, ctx context.Context, e E) error {
	if l == nil {
		return ErrNoListeners
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return dispatch(l, ctx, e)
}

func dispatch[E any](l *Listeners, ctx context.Context, e E) error {
	if h := l.hook.Load(); h != nil && h.fn(ctx, e) {
		return nil
	}
	list := (*l.table.Load())[reflect.TypeFor[E]()]
	if len(list) == 0 || isMuted(ctx) {
		return nil
	}
	var errs []error
	for _, ln := range list {
		fn, ok := ln.typed.(func(context.Context, E) error)
		var err error
		if ok {
			err = call(fn, ctx, e)
		} else {
			err = callUntyped(ln.untyped, ctx, e)
		}
		if err != nil {
			errs = append(errs, err)
			if ln.stop.Load() {
				break
			}
		}
	}
	return joined(errs)
}

// DispatchValue delivers e to the listeners of its dynamic type: for code
// holding an event as an interface value, such as a bridge from another
// module's events. Prefer Dispatch, which is checked at compile time.
func DispatchValue(ctx context.Context, e any) error {
	l, ok := FromContext(ctx)
	if !ok {
		return ErrNoListeners
	}
	return dispatchValue(l, ctx, e)
}

// DispatchValueTo is DispatchValue to the listeners of l, whatever ctx
// carries.
func DispatchValueTo(l *Listeners, ctx context.Context, e any) error {
	if l == nil {
		return ErrNoListeners
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return dispatchValue(l, ctx, e)
}

func dispatchValue(l *Listeners, ctx context.Context, e any) error {
	if e == nil {
		return nil
	}
	if h := l.hook.Load(); h != nil && h.fn(ctx, e) {
		return nil
	}
	list := (*l.table.Load())[reflect.TypeOf(e)]
	if len(list) == 0 || isMuted(ctx) {
		return nil
	}
	var errs []error
	for _, ln := range list {
		if err := callUntyped(ln.untyped, ctx, e); err != nil {
			errs = append(errs, err)
			if ln.stop.Load() {
				break
			}
		}
	}
	return joined(errs)
}

func joined(errs []error) error {
	switch len(errs) {
	case 0:
		return nil
	case 1:
		return errs[0]
	default:
		return errors.Join(errs...)
	}
}

// PanicError is a listener's panic, recovered and returned among the
// dispatch's errors.
type PanicError struct {
	Event reflect.Type // the event's type
	Value any          // what the listener panicked with
	Stack []byte       // the listener goroutine's stack where it panicked
}

func (e *PanicError) Error() string {
	return fmt.Sprintf("event: a listener for %s panicked: %v", e.Event, e.Value)
}

// Unwrap returns the panic value when it is an error.
func (e *PanicError) Unwrap() error {
	err, _ := e.Value.(error)
	return err
}

func call[E any](fn func(context.Context, E) error, ctx context.Context, e E) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = &PanicError{Event: reflect.TypeFor[E](), Value: r, Stack: debug.Stack()}
		}
	}()
	return fn(ctx, e)
}

func callUntyped(fn func(context.Context, any) error, ctx context.Context, e any) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = &PanicError{Event: reflect.TypeOf(e), Value: r, Stack: debug.Stack()}
		}
	}()
	return fn(ctx, e)
}

// AfterCommitter is a transaction that runs a callback once it has
// committed. *orm.Tx is one.
type AfterCommitter interface {
	AfterCommit(func(context.Context) error) error
}

// DispatchAfterCommit dispatches e once tx commits, and never if it rolls
// back, to the listeners of the application ctx belongs to. Its listeners'
// errors are the commit's after-commit errors: the transaction has
// committed by then.
func DispatchAfterCommit[E any](tx AfterCommitter, ctx context.Context, e E) error {
	l, ok := FromContext(ctx)
	if !ok {
		return ErrNoListeners
	}
	return tx.AfterCommit(func(commitCtx context.Context) error {
		if commitCtx == nil {
			commitCtx = ctx
		}
		return dispatch(l, commitCtx, e)
	})
}

type mutedKey struct{}

// mutedUsed is set by the first Muted, so a process that never mutes — a web
// server — never looks for the mark.
var mutedUsed atomic.Bool

// Muted returns a copy of ctx whose dispatches reach no listener: for a
// seeder or an import that writes records whose events should not fire.
// A test double installed with eventtest still records them.
func Muted(ctx context.Context) context.Context {
	mutedUsed.Store(true)
	return context.WithValue(ctx, mutedKey{}, true)
}

func isMuted(ctx context.Context) bool {
	return mutedUsed.Load() && ctx.Value(mutedKey{}) != nil
}

// Intercept installs fn in front of every dispatch on l, for a test double:
// fn sees each event first and returns true to keep it from the listeners.
// It returns a function that puts back what was installed before. One
// interceptor at a time; eventtest.Fake is the one to use.
func (l *Listeners) Intercept(fn func(ctx context.Context, e any) (handled bool)) (restore func()) {
	var next *interceptor
	if fn != nil {
		next = &interceptor{fn: fn}
	}
	previous := l.hook.Swap(next)
	return func() { l.hook.Store(previous) }
}

// Count returns how many listeners events of type E have in r.
func Count[E any](r Registrar) int {
	return len((*listenersOf(r).table.Load())[reflect.TypeFor[E]()])
}
