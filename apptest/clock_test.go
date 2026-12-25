package apptest

import (
	"testing"
	"time"

	"lemmego.org/app"
)

func nowRoutes(a app.App) {
	a.Router().Get("/now", func(c app.Context) error {
		return c.JSON(app.M{"now": c.Now().Format(time.RFC3339Nano)})
	})
}

func TestFreezeTimeStopsTheApplicationsClock(t *testing.T) {
	a := New(t, WithRoutes(nowRoutes))
	at := time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)
	if got := a.FreezeTime(at); !got.Equal(at) {
		t.Fatalf("FreezeTime returned %v, want %v", got, at)
	}
	a.Get("/now").Send().AssertJSONPath("now", at.Format(time.RFC3339Nano))

	a.Travel(25 * time.Hour)
	a.Get("/now").Send().AssertJSONPath("now", at.Add(25*time.Hour).Format(time.RFC3339Nano))

	a.TravelTo(at.AddDate(1, 0, 0))
	if got := app.Now(a.Ctx()); !got.Equal(at.AddDate(1, 0, 0)) {
		t.Fatalf("app.Now(a.Ctx()) read %v, want %v", got, at.AddDate(1, 0, 0))
	}
}

func TestFreezeTimeWithNoInstantStopsAtNow(t *testing.T) {
	a := New(t)
	before := time.Now()
	got := a.FreezeTime()
	if got.Before(before.Truncate(time.Microsecond)) || time.Since(got) > time.Second || got.Nanosecond()%1000 != 0 {
		t.Fatalf("FreezeTime() stopped at %v, want now to the microsecond", got)
	}
	time.Sleep(2 * time.Millisecond)
	if now := a.Clock().Now(); !now.Equal(got) {
		t.Fatalf("the frozen clock moved: %v, then %v", got, now)
	}
}

// Every App has its own clock: one test freezing time never reaches another.
func TestEachAppHasItsOwnClock(t *testing.T) {
	frozen, running := New(t), New(t)
	frozen.FreezeTime(time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC))
	if time.Since(running.Clock().Now()) > time.Second {
		t.Fatal("freezing one App's clock moved another's")
	}
}

// The clock is put back when the test that adjusted it ends.
func TestTheClockIsRestoredWhenTheTestEnds(t *testing.T) {
	a := New(t)
	t.Run("freezes", func(t *testing.T) {
		sub := &App{t: t, engine: a.engine}
		sub.FreezeTime(time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC))
	})
	if a.Clock().Adjusted() {
		t.Fatal("the clock was still frozen after the test that froze it ended")
	}
}

// Past and Future count from the App's clock, so with it frozen they repeat.
func TestTheFakerCountsFromTheAppsClock(t *testing.T) {
	at := time.Date(2000, 1, 1, 9, 0, 0, 0, time.UTC) // far from the system clock
	draw := func() (time.Time, time.Time) {
		a := New(t, WithSeed(7))
		a.FreezeTime(at)
		return a.Faker().Past(), a.Faker().Future()
	}
	past, future := draw()
	if !past.Before(at) || past.Before(at.AddDate(-1, 0, 0)) || !future.After(at) || future.After(at.AddDate(1, 0, 1)) {
		t.Fatalf("Past %v and Future %v are not within a year of the frozen %v", past, future, at)
	}
	if p2, f2 := draw(); !p2.Equal(past) || !f2.Equal(future) {
		t.Fatalf("with the clock frozen, Past and Future drew %v, %v then %v, %v", past, future, p2, f2)
	}
}
