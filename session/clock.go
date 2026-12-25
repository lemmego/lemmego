package session

import (
	"sync/atomic"
	"time"

	"lemmego.org/clock"
)

// storeClock is the clock a store judges expiry by: the application's, set
// by the session provider, or the system clock.
//
// The session manager computes a session's expiry from the system clock, and
// has no hook to do otherwise. So the store keeps what is left of the
// lifetime at the moment of the commit, counted from its own clock: a session
// committed with two hours to live expires two hours later by the
// application's clock — after a.Travel(3 * time.Hour), not before, and the
// same with a clock frozen at any date.
type storeClock struct{ c atomic.Pointer[clock.Clock] }

func (s *storeClock) set(c *clock.Clock) { s.c.Store(c) }

func (s *storeClock) now() time.Time { return s.c.Load().Now() }

// expiry turns the system-clock expiry the session manager hands a store into
// one on the store's clock. Unadjusted, it is the expiry unchanged.
func (s *storeClock) expiry(systemExpiry time.Time) time.Time {
	c := s.c.Load()
	if !c.Adjusted() {
		return systemExpiry
	}
	return c.Now().Add(time.Until(systemExpiry))
}
