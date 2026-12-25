// Package clock is the time an application reads.
//
// A *Clock reads the system clock until a test adjusts it: Freeze stops it at
// an instant, TravelTo and Travel move it, and Restore puts back what Save
// recorded. The framework's own time-dependent behaviour — the timestamps the
// ORM writes, signed-link and session expiry, rate-limit windows, cache TTLs,
// when a queued job becomes due — reads the application's clock, so a test
// that freezes it can assert an exact instant, and one that travels can watch
// a link expire without sleeping.
//
// An unadjusted clock costs one atomic load on top of time.Now. The zero
// value is ready to use, and a nil *Clock reads the system clock, so code
// holding an optional clock never has to check it.
package clock

import (
	"sync"
	"sync/atomic"
	"time"
)

// Clock is an application's clock. It is safe for concurrent use.
type Clock struct {
	// adjusted is the one thing Now reads before time.Now when nothing has
	// adjusted the clock — which is always, outside a test.
	adjusted atomic.Bool
	state    atomic.Pointer[state]

	mu sync.Mutex // serialises adjustments; Now takes no lock
}

// state is an adjusted clock's reading: stopped at at when frozen, otherwise
// running at offset from the system clock.
type state struct {
	frozen bool
	at     time.Time
	offset time.Duration
}

// New returns a clock reading the system clock.
func New() *Clock { return &Clock{} }

// Now returns the clock's current reading.
func (c *Clock) Now() time.Time {
	if c == nil || !c.adjusted.Load() {
		return time.Now()
	}
	return c.adjustedNow()
}

func (c *Clock) adjustedNow() time.Time {
	s := c.state.Load()
	if s == nil {
		return time.Now()
	}
	if s.frozen {
		return s.at
	}
	return time.Now().Add(s.offset)
}

// Since returns the time elapsed since t by this clock.
func (c *Clock) Since(t time.Time) time.Duration { return c.Now().Sub(t) }

// Until returns the duration until t by this clock.
func (c *Clock) Until(t time.Time) time.Duration { return t.Sub(c.Now()) }

// Adjusted reports whether a test has frozen or moved the clock.
func (c *Clock) Adjusted() bool { return c != nil && c.adjusted.Load() }

// Frozen reports whether the clock is stopped.
func (c *Clock) Frozen() bool {
	if !c.Adjusted() {
		return false
	}
	s := c.state.Load()
	return s != nil && s.frozen
}

// Freeze stops the clock at at: every reading returns it until the clock is
// moved, resumed or reset.
func (c *Clock) Freeze(at time.Time) {
	c.set(&state{frozen: true, at: at})
}

// FreezeNow stops the clock at its current reading and returns it.
func (c *Clock) FreezeNow() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.Now()
	c.store(&state{frozen: true, at: now})
	return now
}

// TravelTo moves the clock to at. A frozen clock stays frozen there; a
// running one keeps running from there.
func (c *Clock) TravelTo(at time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if s := c.current(); s != nil && s.frozen {
		c.store(&state{frozen: true, at: at})
		return
	}
	c.store(&state{offset: time.Until(at)})
}

// Travel moves the clock by d, forwards or (negative) back. A frozen clock
// stays frozen.
func (c *Clock) Travel(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.current()
	switch {
	case s == nil:
		c.store(&state{offset: d})
	case s.frozen:
		c.store(&state{frozen: true, at: s.at.Add(d)})
	default:
		c.store(&state{offset: s.offset + d})
	}
}

// Resume restarts a frozen clock from the instant it was frozen at, running
// from there. A clock that is not frozen is left as it is.
func (c *Clock) Resume() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if s := c.current(); s != nil && s.frozen {
		c.store(&state{offset: time.Until(s.at)})
	}
}

// Reset puts the clock back on the system clock.
func (c *Clock) Reset() { c.set(nil) }

// Memento is a clock's state, recorded by Save and put back by Restore.
type Memento struct{ s *state }

// Save records the clock's state, for Restore to put back — the frozen
// instant, or how far it has been moved, or that it reads the system clock.
func (c *Clock) Save() Memento {
	c.mu.Lock()
	defer c.mu.Unlock()
	return Memento{s: c.current()}
}

// Restore puts back a state Save recorded.
func (c *Clock) Restore(m Memento) { c.set(m.s) }

func (c *Clock) set(s *state) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.store(s)
}

// current is the adjusted state, or nil on the system clock. Callers hold mu.
func (c *Clock) current() *state {
	if !c.adjusted.Load() {
		return nil
	}
	return c.state.Load()
}

// store publishes s, nil meaning the system clock. Callers hold mu. The state
// is stored before the flag is raised, so a reader that sees the flag finds
// the state it belongs to.
func (c *Clock) store(s *state) {
	if s == nil {
		c.adjusted.Store(false)
		c.state.Store(nil)
		return
	}
	c.state.Store(s)
	c.adjusted.Store(true)
}
