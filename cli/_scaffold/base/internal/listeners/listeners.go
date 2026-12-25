// Package listeners registers this application's event listeners. The
// bundle (bootstrap/app.go) calls Register before any provider runs.
package listeners

import (
	"context"
	"log/slog"

	"github.com/lemmego/lemmego/internal/events"
	"lemmego.org/event"
)

// Register adds the application's listeners. Listeners of an event run in
// the order they are added and every one runs; their errors come back to
// event.Dispatch joined. Work that should not hold up the request belongs on
// the queue:
//
//	event.ListenQueued(l, func(e events.UserRegistered) *jobs.SendWelcome {
//		return &jobs.SendWelcome{Email: e.Email}
//	})
func Register(l *event.Listeners) {
	event.Listen(l, func(ctx context.Context, e events.UserRegistered) error {
		slog.InfoContext(ctx, "a user registered", "name", e.Name)
		return nil
	})
}
