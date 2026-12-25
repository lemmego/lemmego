package app

import (
	"context"
	"log/slog"
	"sync"
)

// ServerStartedEvent is dispatched to typed listeners once the HTTP server
// is listening:
//
//	event.Listen(a, func(ctx context.Context, _ app.ServerStartedEvent) error { … })
type ServerStartedEvent struct{}

// ServerStoppingEvent is dispatched to typed listeners when a shutdown
// signal arrives, before http.Server.Shutdown is called — the moment for a
// provider holding long-lived connections, such as server-sent event
// streams, to let them go, since Shutdown waits for every active request
// and a provider's own Shutdown runs after it. Listeners run on the
// signal-handling goroutine, so one that blocks delays the shutdown: release
// connections here, do not drain queues.
type ServerStoppingEvent struct{}

// The string names of the framework's lifecycle events.
//
// Deprecated: listen for the typed ServerStartedEvent and
// ServerStoppingEvent with event.Listen. The names, and the string events
// they name, keep working through v0.8.x and are removed in v0.9.0.
const (
	MiddlewareRegistering = "middleware.registering"
	MiddlewareRegistered  = "middleware.registered"
	RoutesRegistering     = "routes.registering"
	RoutesRegistered      = "routes.registered"
	CommandsRegistering   = "commands.registering"
	CommandsRegistered    = "commands.registered"
	ServicesRegistering   = "services.registering"
	ServicesRegistered    = "services.registered"
	ServerStarted         = "server.started"

	// ServerStopping is dispatched when a shutdown signal arrives, before
	// http.Server.Shutdown is called.
	//
	// The ordering is the whole point of it existing. Shutdown waits for
	// active requests, and a provider's own Shutdown runs *after* it — so a
	// provider holding long-lived connections had no moment at which it could
	// let them go, and its connections would hold Shutdown for its full
	// timeout before the provider was asked to do anything. A server-sent
	// events stream is an active request for as long as somebody has the page
	// open.
	//
	// Listeners run synchronously on the signal-handling goroutine, so a
	// listener that blocks delays the shutdown it was meant to make possible.
	// Release connections here; do not drain queues.
	ServerStopping = "server.stopping"
)

// EventListener receives one string-named event.
//
// Deprecated: a typed listener is a func(context.Context, E) error given to
// event.Listen. EventListener keeps working through v0.8.x and is removed in
// v0.9.0.
//
// It is handed the context of whatever dispatched it, which is what makes an
// event attributable: a listener — or something watching the emitter —
// correlates an event to the request that caused it by reading a request id
// out of that context. An event dispatched from boot or shutdown, where there
// is no request, carries context.Background rather than nil.
//
// The error is logged and does not reach the dispatcher, and the remaining
// listeners still run. That is deliberate and it is the limit of what this
// emitter is for: it announces, it does not coordinate. Work that must
// succeed does not belong in a listener.
type EventListener func(ctx context.Context, payload any) error

// EventEmitter is the string-named events of v0.7.
//
// Deprecated: use event.Listen and event.Dispatch. EventEmitter keeps
// working through v0.8.x and is removed in v0.9.0.
type EventEmitter interface {
	On(event string, listener EventListener)

	// Dispatch delivers an event with no context, for a caller that has
	// none — boot, shutdown, a command.
	Dispatch(event string, payload ...any)

	// DispatchContext delivers an event with the caller's context, so a
	// listener and an observer can attribute it. Prefer it anywhere a
	// context is in hand.
	DispatchContext(ctx context.Context, event string, payload ...any)
}

type eventRegistry struct {
	mu         sync.RWMutex
	events     map[string][]EventListener
	shutdown   bool
	shutdownMu sync.Mutex
}

func newEventRegistry() *eventRegistry {
	return &eventRegistry{
		mu:     sync.RWMutex{},
		events: make(map[string][]EventListener),
	}
}

func (r *eventRegistry) Dispatch(ctx context.Context, event string, payload any) {
	r.shutdownMu.Lock()
	shutdown := r.shutdown
	r.shutdownMu.Unlock()

	if shutdown {
		slog.Warn("attempted to dispatch event after shutdown", "event", event)
		return
	}

	if ctx == nil {
		ctx = context.Background()
	}

	// No copy: On appends, so a slice read here is never written past its
	// length, and Remove and Clear replace the map's entries rather than
	// change them.
	r.mu.RLock()
	listeners := r.events[event]
	r.mu.RUnlock()
	for _, listener := range listeners {
		deliver(ctx, event, listener, payload)
	}
}

// deliver runs one listener, containing its panic.
//
// Without this, a listener registered by a plugin can take down whatever
// dispatched the event — which for ServerStopping is the shutdown itself, and
// for anything dispatched during a request is the request. Every other
// listener seam in this framework recovers; this one did not, and it is the
// one a third party is most likely to register against.
//
// The panic is logged at error level and the remaining listeners still run,
// which is the same contract the returned error already has: this emitter
// announces, it does not coordinate.
func deliver(ctx context.Context, event string, listener EventListener, payload any) {
	defer func() {
		if recovered := recover(); recovered != nil {
			slog.ErrorContext(ctx, "an event listener panicked",
				"event", event, "panic", recovered)
		}
	}()
	if err := listener(ctx, payload); err != nil {
		slog.ErrorContext(ctx, err.Error(), "event", event)
	}
}

func (r *eventRegistry) On(event string, listener EventListener) {
	r.shutdownMu.Lock()
	shutdown := r.shutdown
	r.shutdownMu.Unlock()

	if shutdown {
		panic("cannot register event listener after shutdown")
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	r.events[event] = append(r.events[event], listener)
}

func (r *eventRegistry) All() []any {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]any, 0, len(r.events))
	for _, p := range r.events {
		out = append(out, append([]EventListener(nil), p...))
	}
	return out
}

func (r *eventRegistry) Get(event string) ([]EventListener, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	service, ok := r.events[event]
	service = append([]EventListener(nil), service...)
	return service, ok
}

// Remove unregisters the listeners of an event
func (r *eventRegistry) Remove(event string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.events[event]; exists {
		delete(r.events, event)
		return true
	}
	return false
}

// Clear removes all events
func (r *eventRegistry) Clear() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = make(map[string][]EventListener)
}

// Count returns the number of registered events
func (r *eventRegistry) Count() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.events)
}

// Has checks if a service type is registered
func (r *eventRegistry) Has(event string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	_, exists := r.events[event]
	return exists
}

// Shutdown gracefully shuts down the event emitter
// It prevents new events from being dispatched and listeners from being registered
func (r *eventRegistry) Shutdown(ctx context.Context) error {
	r.shutdownMu.Lock()
	if r.shutdown {
		r.shutdownMu.Unlock()
		return nil
	}
	r.shutdown = true
	r.shutdownMu.Unlock()

	// Wait for context cancellation or timeout
	select {
	case <-ctx.Done():
		slog.Warn("event emitter shutdown context cancelled")
		return ctx.Err()
	default:
		// Shutdown complete
		slog.Info("event emitter shut down successfully")
		return nil
	}
}

// IsShutdown returns true if the event emitter has been shut down
func (r *eventRegistry) IsShutdown() bool {
	r.shutdownMu.Lock()
	defer r.shutdownMu.Unlock()
	return r.shutdown
}
