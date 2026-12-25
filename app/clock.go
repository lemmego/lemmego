package app

import (
	"context"
	"time"
)

// Now is the current time by the clock of the application ctx belongs to, or
// the system clock for a context that belongs to none. A test that freezes
// or moves the application's clock (apptest's a.FreezeTime, a.Travel) moves
// this too:
//
//	order.ExpiresAt = app.Now(ctx).Add(30 * time.Minute)
//
// Code that holds the application reads a.Clock().Now() directly, and a
// handler reads c.Now().
func Now(ctx context.Context) time.Time {
	if a, ok := FromContext(ctx); ok {
		return a.Clock().Now()
	}
	return time.Now()
}

// Now is the current time by the clock of the application serving the
// request, or the system clock for a Ctx built without one.
func (c *Ctx) Now() time.Time {
	if c.app != nil {
		return c.app.Clock().Now()
	}
	return time.Now()
}
