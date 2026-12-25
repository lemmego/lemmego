package clock

import (
	"sync"
	"testing"
	"time"
)

var christmas = time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)

func TestAnUnadjustedClockReadsTheSystemClock(t *testing.T) {
	for name, c := range map[string]*Clock{"zero": {}, "new": New(), "nil": nil} {
		before := time.Now()
		got := c.Now()
		if got.Before(before) || got.After(time.Now()) {
			t.Fatalf("%s clock read %v, outside the system clock's %v..now", name, got, before)
		}
		if c.Adjusted() || c.Frozen() {
			t.Fatalf("%s clock reports itself adjusted", name)
		}
	}
}

func TestFreezeStopsTheClock(t *testing.T) {
	c := New()
	c.Freeze(christmas)
	time.Sleep(2 * time.Millisecond)
	if got := c.Now(); !got.Equal(christmas) {
		t.Fatalf("frozen clock read %v, want %v", got, christmas)
	}
	if !c.Frozen() || c.Since(christmas) != 0 || c.Until(christmas.Add(time.Hour)) != time.Hour {
		t.Fatal("Since and Until do not read the frozen instant")
	}
}

func TestTravelMovesAFrozenClockAndKeepsItFrozen(t *testing.T) {
	c := New()
	c.Freeze(christmas)
	c.Travel(25 * time.Hour)
	if got, want := c.Now(), christmas.Add(25*time.Hour); !got.Equal(want) {
		t.Fatalf("after Travel the clock read %v, want %v", got, want)
	}
	c.TravelTo(christmas.AddDate(1, 0, 0))
	if got := c.Now(); !got.Equal(christmas.AddDate(1, 0, 0)) || !c.Frozen() {
		t.Fatalf("after TravelTo the clock read %v (frozen %v)", got, c.Frozen())
	}
}

func TestTravelMovesARunningClockAndKeepsItRunning(t *testing.T) {
	c := New()
	c.Travel(48 * time.Hour)
	got := c.Now()
	if d := got.Sub(time.Now()); d < 47*time.Hour || d > 49*time.Hour {
		t.Fatalf("a clock moved two days ahead reads %v from the system clock", d)
	}
	c.TravelTo(christmas)
	first := c.Now()
	time.Sleep(5 * time.Millisecond)
	if second := c.Now(); !second.After(first) || first.Before(christmas) || second.Sub(christmas) > time.Minute {
		t.Fatalf("a clock moved to %v and left running read %v then %v", christmas, first, second)
	}
}

func TestResumeRunsOnFromTheFrozenInstant(t *testing.T) {
	c := New()
	c.Freeze(christmas)
	c.Resume()
	time.Sleep(5 * time.Millisecond)
	got := c.Now()
	if c.Frozen() || !got.After(christmas) || got.Sub(christmas) > time.Minute {
		t.Fatalf("a resumed clock read %v (frozen %v), want just after %v", got, c.Frozen(), christmas)
	}
}

func TestSaveAndRestore(t *testing.T) {
	c := New()
	unadjusted := c.Save()
	c.Freeze(christmas)
	frozen := c.Save()
	c.Travel(time.Hour)
	c.Restore(frozen)
	if got := c.Now(); !got.Equal(christmas) {
		t.Fatalf("restored clock read %v, want %v", got, christmas)
	}
	c.Restore(unadjusted)
	if c.Adjusted() {
		t.Fatal("restoring the unadjusted state left the clock adjusted")
	}
	c.Freeze(christmas)
	c.Reset()
	if c.Adjusted() || c.Now().Sub(time.Now()) > time.Second {
		t.Fatal("Reset did not put the clock back on the system clock")
	}
}

func TestReadingWhileAdjustingIsSafe(t *testing.T) {
	c := New()
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 1000; j++ {
				_ = c.Now()
			}
		}()
	}
	for j := 0; j < 200; j++ {
		c.Freeze(christmas)
		c.Travel(time.Second)
		c.Reset()
	}
	wg.Wait()
}

var sink time.Time

func BenchmarkTimeNow(b *testing.B) {
	for b.Loop() {
		sink = time.Now()
	}
}

func BenchmarkClockNow(b *testing.B) {
	c := New()
	for b.Loop() {
		sink = c.Now()
	}
}

func BenchmarkClockNowFrozen(b *testing.B) {
	c := New()
	c.Freeze(christmas)
	for b.Loop() {
		sink = c.Now()
	}
}
