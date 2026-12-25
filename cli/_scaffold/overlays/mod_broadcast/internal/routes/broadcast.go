package routes

import (
	"github.com/lemmego/lemmego/internal/events"
	"lemmego.org/app"
	"lemmego.org/event"
)

// BroadcastRoutes is the worked example: one endpoint that publishes.
//
// The subscriber endpoints are not here — the provider mounts those itself at
// /broadcast/sse and /broadcast/ws. Open one of these in a browser console
// and then POST to /broadcast/publish:
//
//	const es = new EventSource("/broadcast/sse?channel=demo")
//	es.addEventListener("event", (e) => console.log(JSON.parse(e.data)))
//
// The parameter is `channel`, singular and repeatable — one connection can
// carry several, which is the point of a multiplexed stream: a browser is
// capped at about six connections per origin over HTTP/1.1, and an event
// stream holds one open for as long as the tab is.
func BroadcastRoutes(a app.App) {
	a.Router().Post("/broadcast/publish", publishDemo)
}

func publishDemo(c app.Context) error {
	// The event broadcasts itself (see internal/events/demo_message.go).
	// For a one-off without a type of its own:
	//
	//	broadcast.PublishAs(c, "demo", "demo.message", app.M{"text": "…"})
	//
	// **Publish after the transaction commits, never inside it.** An event
	// dispatched inside orm.Transaction waits for the commit by itself;
	// broadcast.Publish sends when it is called.
	//
	// A nil error means "accepted for delivery" and never "delivered". A
	// client too slow to keep up is disconnected rather than waited for,
	// which is the right trade for a bounded buffer: an unbounded one is a
	// memory leak one slow client wide, and a client that silently misses an
	// event is worse than one that reconnects.
	if err := event.Dispatch(c, events.DemoMessage{Text: "hello from the server"}); err != nil {
		return c.SetStatus(502).JSON(app.M{"error": err.Error()})
	}

	return c.JSON(app.M{"published": "demo"})
}
