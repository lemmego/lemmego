package events

import "lemmego.org/broadcast"

// DemoMessage broadcasts itself: dispatching it runs its listeners, then
// publishes it to every channel BroadcastOn names — after the commit when it
// is dispatched inside orm.Transaction, and never if that rolls back.
//
//	err := event.Dispatch(c, events.DemoMessage{Text: "hello"})
//
// It goes out as "demo.message" (BroadcastAs; the type's name otherwise)
// with its JSON as the payload.
type DemoMessage struct {
	Text string `json:"text"`
}

// BroadcastOn names the channels. A private channel is broadcast.Private(
// "post", id); a presence one broadcast.Presence("room", id).
func (DemoMessage) BroadcastOn() []broadcast.Channel {
	return []broadcast.Channel{"demo"}
}

// BroadcastAs is the event name the client dispatches on: spelled out, so
// renaming the Go type does not break the frontend.
func (DemoMessage) BroadcastAs() string { return "demo.message" }
