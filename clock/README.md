# lemmego/clock

The time an application reads. A `*clock.Clock` returns `time.Now()` until a
test adjusts it, at the cost of one atomic load:

```go
c := clock.New()
c.Freeze(time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC))
c.Travel(25 * time.Hour)   // a frozen clock stays frozen, a running one runs on
c.TravelTo(at)
saved := c.Save()          // the state, to put back with Restore
c.Resume()                 // run on from the frozen instant
c.Reset()                  // back to the system clock
c.Restore(saved)
```

Every application has one: `a.Clock()`, never nil; `app.Now(ctx)` reads the
clock of the application `ctx` carries and `c.Now()` the serving one's, the
system clock when there is none. The framework reads it wherever time decides
what happens — the ORM's and GORM's timestamps, signed links, rate-limit
windows, memory and file session and cache expiry, the Faker, the queue fake —
so apptest's `a.FreezeTime`, `a.Travel` and `a.TravelTo` reach all of them for
one App. A nil `*Clock` reads the system clock, so a field holding an optional
clock needs no check.

The package imports nothing outside the standard library, so the ORM, the
session and cache stores and the Faker depend on it without reaching the
framework.
