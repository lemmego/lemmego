package scheduler

import (
	"time"

	"github.com/robfig/cron/v3"
)

// parser reads the five-field expressions and the @descriptors tasks have
// always been written in. A leading CRON_TZ= (or TZ=) names the zone.
var parser = cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor)

// starBit is robfig/cron's mark for a field written as "*": it changes how
// the day-of-month and day-of-week fields combine.
const starBit = 1 << 63

// timing is when a task fires: a parsed cron expression read on the wall
// clock of one time zone.
//
// It answers "is this minute due?" by reading the minute's wall-clock fields
// against the expression's bitmasks — a handful of bit tests, no search —
// so a tick costs the same for a yearly task as for a minutely one.
type timing struct {
	spec *cron.SpecSchedule // nil for an @every schedule
	loc  *time.Location

	// every is an @every schedule, which fires at a fixed interval from when
	// the scheduler started rather than on the wall clock.
	every cron.Schedule

	// fixedHour is an expression whose hour field names hours rather than
	// "*". It decides the two daylight-saving rules: such a task runs once
	// when the clock goes back and repeats its hour, and runs at the end of
	// the gap when the clock goes forward over its time. A task with "*" in
	// its hour field runs on intervals and does neither: every real minute
	// or hour that happens is one it runs in, and the ones that do not
	// happen are not missed.
	fixedHour bool
}

// newTiming parses expr. loc is the zone a fluent task was given; it loses
// to a CRON_TZ= the expression names itself, and nil means time.Local, which
// is what an expression without one has always run in.
func newTiming(expr string, loc *time.Location) (timing, error) {
	parsed, err := parser.Parse(expr)
	if err != nil {
		return timing{}, err
	}
	spec, ok := parsed.(*cron.SpecSchedule)
	if !ok {
		return timing{every: parsed, loc: time.UTC}, nil
	}
	if loc != nil && !namesZone(expr) {
		// Copied: robfig/cron hands back a fresh value, but the zone is ours
		// to set, not the parser's.
		copied := *spec
		copied.Location = loc
		spec = &copied
	}
	if spec.Location == nil {
		spec.Location = time.Local
	}
	return timing{spec: spec, loc: spec.Location, fixedHour: spec.Hour&starBit == 0}, nil
}

func namesZone(expr string) bool {
	return len(expr) >= 3 && (expr[:3] == "TZ=" || len(expr) >= 8 && expr[:8] == "CRON_TZ=")
}

// wall is the wall-clock reading of t as a zone-less value, so two readings
// can be compared and stepped through minute by minute without a zone
// moving them.
func wall(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), 0, 0, time.UTC)
}

// matches reports whether the wall-clock minute w is one the expression
// selects, with robfig/cron's rule for the two day fields: when either is
// "*" both must match, otherwise either may.
func (s *timing) matches(w time.Time) bool {
	spec := s.spec
	if 1<<uint(w.Minute())&spec.Minute == 0 || 1<<uint(w.Hour())&spec.Hour == 0 || 1<<uint(w.Month())&spec.Month == 0 {
		return false
	}
	return s.dayMatches(w)
}

func (s *timing) dayMatches(w time.Time) bool {
	spec := s.spec
	dom := 1<<uint(w.Day())&spec.Dom > 0
	dow := 1<<uint(w.Weekday())&spec.Dow > 0
	if spec.Dom&starBit > 0 || spec.Dow&starBit > 0 {
		return dom && dow
	}
	return dom || dow
}

// due reports whether the task fires in the minute that starts at slot, an
// instant on a minute boundary. It is a pure function of slot, so any
// number of schedulers, and a test that travels the clock, agree on it.
//
// Across a daylight-saving change, a fixed-hour task:
//
//   - runs once when the clock goes back. The repeated wall-clock minute is
//     due only at its first occurrence.
//   - runs at the end of the gap when the clock goes forward over its time:
//     02:30 on the night 02:00 becomes 03:00 is due at 03:00, so a daily task
//     still runs that day.
func (s *timing) due(slot time.Time) bool {
	local := slot.In(s.loc)
	w := wall(local)
	if s.matches(w) {
		if s.fixedHour && secondPass(local) {
			return false // the second pass through a repeated hour
		}
		return true
	}
	if !s.fixedHour {
		return false
	}
	previous := wall(slot.Add(-time.Minute).In(s.loc))
	for m := previous.Add(time.Minute); m.Before(w); m = m.Add(time.Minute) {
		if s.matches(m) {
			return true // its time was skipped by the clock going forward
		}
	}
	return false
}

// secondPass reports whether local's wall-clock reading already happened
// once, earlier, before the clock went back: local falls within the first
// stretch of its zone period that repeats the readings of the one before.
// (time.Date cannot answer this: which of the two instants it returns for
// a repeated reading differs between zones.)
func secondPass(local time.Time) bool {
	start, _ := local.ZoneBounds()
	if start.IsZero() {
		return false
	}
	_, now := local.Zone()
	_, before := start.Add(-time.Second).In(local.Location()).Zone()
	back := time.Duration(before-now) * time.Second
	return back > 0 && local.Sub(start) < back
}

// horizon bounds the search for a next run: long enough for the 29th of
// February, after which an expression that never fires ("0 0 30 2 *") is
// reported as never.
const horizon = 8 * 366 * 24 * time.Hour

// next returns the first instant after t the task is due in, or the zero
// time if it never is. It walks the minutes with due itself, so what
// schedule:list promises is what the scheduler does, and skips a whole hour
// at a time where the hour or the day does not match.
func (s *timing) next(t time.Time) time.Time {
	if s.spec == nil {
		return s.every.Next(t)
	}
	slot := t.Truncate(time.Minute).Add(time.Minute)
	end := t.Add(horizon)
	for slot.Before(end) {
		if s.due(slot) {
			return slot
		}
		w := wall(slot.In(s.loc))
		if 1<<uint(w.Hour())&s.spec.Hour == 0 || !s.dayMatches(w) || 1<<uint(w.Month())&s.spec.Month == 0 {
			// To the next hour boundary: a gap's end, where a skipped time
			// is caught up, always falls on one.
			slot = slot.Add(time.Duration(60-w.Minute()) * time.Minute)
			continue
		}
		slot = slot.Add(time.Minute)
	}
	return time.Time{}
}
