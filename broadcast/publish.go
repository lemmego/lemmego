package broadcast

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sync"
	"sync/atomic"
)

// Broadcastable is the capability an event type implements to be broadcast
// whenever it is dispatched:
//
//	type PostUpdated struct{ ID uint64; Title string }
//
//	func (e PostUpdated) BroadcastOn() []broadcast.Channel {
//		return []broadcast.Channel{broadcast.Private("post", strconv.FormatUint(e.ID, 10))}
//	}
//
//	err := event.Dispatch(c, events.PostUpdated{ID: post.ID, Title: post.Title}) // listeners, then every channel
//
// With the broadcast provider registered, dispatching the event runs its
// listeners and then publishes it to each channel BroadcastOn names — after
// the commit when it is dispatched inside an ambient transaction
// (orm.Transaction), and never if that transaction rolls back. It goes out
// under its type's name ("PostUpdated") with its JSON as the payload;
// BroadcastNamer and BroadcastPayloader change either.
type Broadcastable interface {
	BroadcastOn() []Channel
}

// BroadcastNamer is the optional capability that names an event on the wire
// instead of its Go type: the client dispatches on it, so spell it out where
// a rename of the Go type must not break the frontend.
type BroadcastNamer interface {
	BroadcastAs() string
}

// BroadcastPayloader is the optional capability that sends something other
// than the event itself — an identifier the client fetches, a subset of the
// fields — as the payload.
type BroadcastPayloader interface {
	BroadcastWith() any
}

// ErrNoBroadcaster reports a publish with no hub to publish through: the
// context belongs to no application with the broadcast provider, and none
// is installed for the process.
var ErrNoBroadcaster = errors.New("broadcast: no broadcaster is installed; " +
	"register the broadcast provider (plugins.Broadcast()) and publish with a request's, job's or command's context")

var (
	global   atomic.Pointer[Broadcaster]
	resolver atomic.Pointer[func(context.Context) (Broadcaster, bool)]
)

// SetGlobal installs the process-wide broadcaster Publish falls back to when
// its context belongs to no application. The provider calls it.
func SetGlobal(b Broadcaster) {
	if b == nil {
		global.Store(nil)
		return
	}
	global.Store(&b)
}

// SwapGlobal installs next only if the process-wide broadcaster is old,
// reporting whether it did, so an application sharing its process (a test)
// neither replaces another's nor removes one that is not its own.
func SwapGlobal(old, next Broadcaster) bool {
	current := global.Load()
	if (current == nil && old != nil) || (current != nil && *current != old) {
		return false
	}
	var ptr *Broadcaster
	if next != nil {
		ptr = &next
	}
	return global.CompareAndSwap(current, ptr)
}

// SetContextResolver installs how Publish finds the broadcaster of the
// application a context belongs to: fn returns it (nil when that application
// has none) and whether ctx belongs to an application at all. This package
// imports nothing outside the standard library, so the provider installs it.
func SetContextResolver(fn func(context.Context) (Broadcaster, bool)) {
	if fn == nil {
		resolver.Store(nil)
		return
	}
	resolver.Store(&fn)
}

// From returns the broadcaster Publish would use for ctx: its application's,
// or the process-wide one for a context that belongs to no application.
func From(ctx context.Context) (Broadcaster, bool) {
	if ctx != nil {
		if fn := resolver.Load(); fn != nil {
			if b, ok := (*fn)(ctx); ok {
				return b, b != nil
			}
		}
	}
	if b := global.Load(); b != nil {
		return *b, true
	}
	return nil, false
}

// Publish sends e to everybody subscribed to channel, through the
// broadcaster of the application ctx belongs to:
//
//	err := broadcast.Publish(c, broadcast.Private("post", id), events.PostUpdated{ID: post.ID})
//
// The event goes out under its type's name, or BroadcastAs; its payload is
// e as JSON, or BroadcastWith. A broadcast.Event is sent as it is. Publish
// sends now — call it after the transaction that caused it commits, or
// dispatch an event implementing Broadcastable inside the transaction and
// let the commit send it.
func Publish[E any](ctx context.Context, channel Channel, e E) error {
	b, ok := From(ctx)
	if !ok {
		return ErrNoBroadcaster
	}
	if hub, ok := b.(*Hub); ok {
		return hub.PublishValue(ctx, []Channel{channel}, e)
	}
	event, err := EventFor(e)
	if err != nil {
		return err
	}
	return b.Publish(ctx, channel, event)
}

// PublishAs sends payload to channel under the event name given, for an
// event that has no type of its own:
//
//	err := broadcast.PublishAs(c, "demo", "demo.message", map[string]string{"text": "hello"})
func PublishAs(ctx context.Context, channel Channel, name string, payload any) error {
	event, err := NewEvent(name, payload)
	if err != nil {
		return err
	}
	return Publish(ctx, channel, event)
}

// EventFor builds the event v is sent as: v itself when it is an Event,
// otherwise named by BroadcastAs or its type's name, carrying BroadcastWith
// or v as JSON.
func EventFor(v any) (Event, error) {
	if event, ok := v.(Event); ok {
		if event.ID == "" {
			event.ID = newEventID()
		}
		return event, event.Validate()
	}
	if v == nil {
		return Event{}, fmt.Errorf("%w: nothing to broadcast", ErrBadEvent)
	}
	name := ""
	if namer, ok := v.(BroadcastNamer); ok {
		name = namer.BroadcastAs()
	} else {
		name = TypeName(reflect.TypeOf(v))
	}
	var payload any = v
	if payloader, ok := v.(BroadcastPayloader); ok {
		payload = payloader.BroadcastWith()
	}
	return NewEvent(name, payload)
}

var typeNames sync.Map // reflect.Type → string

// TypeName is the name an event of type t goes out under when it does not
// implement BroadcastNamer: the type's own name, without its package, and
// without the pointer for a pointer type ("PostUpdated" for both
// events.PostUpdated and *events.PostUpdated). Computed once per type.
func TypeName(t reflect.Type) string {
	if t == nil {
		return ""
	}
	if name, ok := typeNames.Load(t); ok {
		return name.(string)
	}
	named := t
	for named.Kind() == reflect.Pointer {
		named = named.Elem()
	}
	name := named.Name()
	if name == "" {
		name = named.String()
	}
	typeNames.Store(t, name)
	return name
}

// Published is one event a hub was asked to publish, as a test double
// installed with Hub.Intercept sees it.
type Published struct {
	Channel Channel
	Event   Event
	// Value is what was published with Publish or by dispatching a
	// Broadcastable event, before it was encoded; nil for an Event handed
	// to Hub.Publish directly.
	Value any
}

type publishInterceptor struct {
	fn func(ctx context.Context, p Published) bool
}

// Intercept installs fn in front of every publish on h, for a test double:
// fn sees each event first and returns true to keep it off the bus. It
// returns a function that puts back what was installed before. One
// interceptor at a time; broadcasttest.Fake is the one to use.
func (h *Hub) Intercept(fn func(ctx context.Context, p Published) (handled bool)) (restore func()) {
	var next *publishInterceptor
	if fn != nil {
		next = &publishInterceptor{fn: fn}
	}
	previous := h.intercept.Swap(next)
	return func() { h.intercept.Store(previous) }
}

// PublishValue publishes v to each channel, encoded once as EventFor
// encodes it, each channel's copy with an id of its own — a client
// subscribed to two of the channels deduplicates on the id, and would
// otherwise drop the second. The errors are joined; every channel is tried.
func (h *Hub) PublishValue(ctx context.Context, channels []Channel, v any) error {
	event, err := EventFor(v)
	if err != nil {
		return err
	}
	var errs []error
	for i, channel := range channels {
		copy := event
		if i > 0 || copy.ID == "" {
			copy.ID = newEventID()
		}
		if err := h.publish(ctx, channel, copy, v); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
