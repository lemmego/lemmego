package apptest

import (
	"testing"
	"time"

	"lemmego.org/clock"
)

// Clock is this App's clock: the one its timestamps, signed links, sessions,
// rate limits, cache entries and queued jobs read. Each App has its own, so
// freezing it never reaches a test running beside this one.
func (a *App) Clock() *clock.Clock { return a.engine.Clock() }

// Now is the time by this App's clock — frozen, travelled or running — the
// one the application's handlers read with c.Now():
//
//	a.Travel(31 * 24 * time.Hour)
//	n, err := auth.Get(a.App()).PruneRememberTokens(ctx, a.Now())
func (a *App) Now() time.Time { return a.Clock().Now() }

// FreezeTime stops this App's clock at at — or, given nothing, at its
// current reading, truncated to the microsecond so that it survives a round
// trip through any database's timestamp column — and returns the instant it
// stopped at. The clock is put back when the test ends.
//
//	now := a.FreezeTime()
//	a.Post("/posts").JSON(in).Send().AssertStatus(201)
//	a.AssertDatabaseHas("posts", map[string]any{"created_at": now})
func (a *App) FreezeTime(at ...time.Time) time.Time {
	a.saveClock()
	instant := time.Now().UTC().Truncate(time.Microsecond)
	if len(at) > 0 {
		instant = at[0]
	} else if a.Clock().Adjusted() {
		instant = a.Clock().Now()
	}
	a.Clock().Freeze(instant)
	return instant
}

// TravelTo moves this App's clock to at: a frozen clock stays frozen there,
// a running one runs on from there. Put back when the test ends.
func (a *App) TravelTo(at time.Time) {
	a.saveClock()
	a.Clock().TravelTo(at)
}

// Travel moves this App's clock by d — forwards, or back for a negative d —
// so a test watches a link expire or a trial end without sleeping:
//
//	link, _ := signedurl.Route(a.Ctx(), "invites.accept", 24*time.Hour, invite.ID)
//	a.Travel(25 * time.Hour)
//	a.Get(link).Send().AssertStatus(403)
//
// Put back when the test ends.
func (a *App) Travel(d time.Duration) {
	a.saveClock()
	a.Clock().Travel(d)
}

// saveClock records the clock's state the first time a test adjusts it, and
// puts it back when the test ends.
func (a *App) saveClock() {
	if a.clockSaved {
		return
	}
	a.clockSaved = true
	memento := a.Clock().Save()
	a.t.Cleanup(func() { a.Clock().Restore(memento) })
}

// T is the test this App was booted for. Test helpers that install a fake
// on the App — queuetest.Fake(a), mailtest.Fake(a), notifytest.Fake(a) —
// report through it and restore the real thing at its end.
func (a *App) T() *testing.T { return a.t }
