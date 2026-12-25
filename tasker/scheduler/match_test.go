package scheduler

import (
	"context"
	"strings"
	"testing"
	"time"
)

type ctxT = context.Context

func newTask() *Task { return NewSchedule(nil).Call("t", func(ctxT) error { return nil }) }

func TestTheFrequenciesWriteTheseExpressions(t *testing.T) {
	cases := []struct {
		name string
		task *Task
		expr string
		desc string
	}{
		{"EveryMinute", newTask().EveryMinute(), "* * * * *", "every minute"},
		{"EveryTwoMinutes", newTask().EveryTwoMinutes(), "*/2 * * * *", "every 2 minutes"},
		{"EveryFiveMinutes", newTask().EveryFiveMinutes(), "*/5 * * * *", "every 5 minutes"},
		{"EveryTenMinutes", newTask().EveryTenMinutes(), "*/10 * * * *", "every 10 minutes"},
		{"EveryFifteenMinutes", newTask().EveryFifteenMinutes(), "*/15 * * * *", "every 15 minutes"},
		{"EveryThirtyMinutes", newTask().EveryThirtyMinutes(), "*/30 * * * *", "every 30 minutes"},
		{"EveryNMinutes(20)", newTask().EveryNMinutes(20), "*/20 * * * *", "every 20 minutes"},
		{"Hourly", newTask().Hourly(), "0 * * * *", "hourly"},
		{"HourlyAt(17)", newTask().HourlyAt(17), "17 * * * *", "hourly at :17"},
		{"EveryNHours(6)", newTask().EveryNHours(6), "0 */6 * * *", "every 6 hours at :00"},
		{"Daily", newTask().Daily(), "0 0 * * *", "daily at 00:00"},
		{"DailyAt(13:05)", newTask().DailyAt("13:05"), "5 13 * * *", "daily at 13:05"},
		{"DailyAt(3:00)", newTask().DailyAt("3:00"), "0 3 * * *", "daily at 03:00"},
		{"TwiceDaily(13, 1)", newTask().TwiceDaily(13, 1), "0 1,13 * * *", "daily at 01:00 and 13:00"},
		{"TwiceDailyAt(1, 13, 15)", newTask().TwiceDailyAt(1, 13, 15), "15 1,13 * * *", "daily at 01:15 and 13:15"},
		{"Weekly", newTask().Weekly(), "0 0 * * 0", "weekly on Sunday at 00:00"},
		{"WeeklyOn(Monday, 08:00)", newTask().WeeklyOn(time.Monday, "08:00"), "0 8 * * 1", "weekly on Monday at 08:00"},
		{"Monthly", newTask().Monthly(), "0 0 1 * *", "monthly on day 1 at 00:00"},
		{"MonthlyOn(15, 09:30)", newTask().MonthlyOn(15, "09:30"), "30 9 15 * *", "monthly on day 15 at 09:30"},
		{"Quarterly", newTask().Quarterly(), "0 0 1 1,4,7,10 *", "quarterly at 00:00"},
		{"Yearly", newTask().Yearly(), "0 0 1 1 *", "yearly on Jan 1 at 00:00"},
		{"DailyAt(08:00).Weekdays()", newTask().DailyAt("08:00").Weekdays(), "0 8 * * 1-5", "on weekdays at 08:00"},
		{"Weekdays().DailyAt(08:00)", newTask().Weekdays().DailyAt("08:00"), "0 8 * * 1-5", "on weekdays at 08:00"},
		{"Weekends().At(10:00)", newTask().Weekends().At("10:00"), "0 10 * * 0,6", "on weekends at 10:00"},
		{"Days(Wed, Mon).At(07:45)", newTask().Days(time.Wednesday, time.Monday).At("07:45"), "45 7 * * 1,3", "weekly on Monday, Wednesday at 07:45"},
		{"Hourly().Weekdays()", newTask().Hourly().Weekdays(), "0 * * * 1-5", "on weekdays hourly"},
		{"Cron", newTask().Cron("*/7 2 * * *"), "*/7 2 * * *", "*/7 2 * * *"},
		{"Cron replaces", newTask().DailyAt("09:00").Cron("0 4 * * *"), "0 4 * * *", "daily at 04:00"},
		{"a frequency after Cron replaces it", newTask().Cron("0 4 * * *").Hourly(), "0 * * * *", "hourly"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if err := c.task.schedule.Err(); err != nil {
				t.Fatal(err)
			}
			if got := c.task.expression(); got != c.expr {
				t.Errorf("expression = %q, want %q", got, c.expr)
			}
			if got := describe(c.task.expression()); got != c.desc {
				t.Errorf("description = %q, want %q", got, c.desc)
			}
			if _, err := newTiming(c.task.expression(), time.UTC); err != nil {
				t.Errorf("robfig/cron does not parse it: %v", err)
			}
		})
	}
}

func TestAMistakeInAFrequencyIsReportedWithTheTask(t *testing.T) {
	cases := []struct {
		name string
		task func(*Task) *Task
		want string
	}{
		{"DailyAt(25:00)", func(t *Task) *Task { return t.DailyAt("25:00") }, `"25:00" is not a time of day`},
		{"DailyAt(9)", func(t *Task) *Task { return t.DailyAt("9") }, `"9" is not a time of day`},
		{"DailyAt(09:5)", func(t *Task) *Task { return t.DailyAt("09:5") }, `"09:5" is not a time of day`},
		{"EveryNMinutes(7)", func(t *Task) *Task { return t.EveryNMinutes(7) }, "must divide 60"},
		{"EveryNHours(5)", func(t *Task) *Task { return t.EveryNHours(5) }, "must divide 24"},
		{"HourlyAt(60)", func(t *Task) *Task { return t.HourlyAt(60) }, "0 to 59"},
		{"MonthlyOn(32)", func(t *Task) *Task { return t.MonthlyOn(32, "00:00") }, "1 to 31"},
		{"TwiceDaily(3, 3)", func(t *Task) *Task { return t.TwiceDaily(3, 3) }, "two different hours"},
		{"Timezone", func(t *Task) *Task { return t.Timezone("Mars/Olympus_Mons") }, `Timezone("Mars/Olympus_Mons")`},
		{"Between", func(t *Task) *Task { return t.Between("9am", "17:00") }, `"9am" is not a time of day`},
		{"Weekdays after Cron", func(t *Task) *Task { return t.Cron("0 3 * * *").Weekdays() }, "a day filter after Cron"},
		{"Name", func(t *Task) *Task { return t.Name(" ") }, "Name is empty"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := NewSchedule(nil)
			c.task(s.Call("prune", func(ctxT) error { return nil }))
			err := s.Err()
			if err == nil || !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), `"prune"`) {
				t.Fatalf("Err() = %v, want one naming the task and saying %q", err, c.want)
			}
		})
	}
}

func TestTwoTasksWithOneNameAreAMistake(t *testing.T) {
	s := NewSchedule(nil)
	s.Call("sync", func(ctxT) error { return nil }).Hourly()
	s.Call("sync", func(ctxT) error { return nil }).Daily()
	if err := s.Err(); err == nil || !strings.Contains(err.Error(), `two tasks are named "sync"`) {
		t.Fatalf("Err() = %v", err)
	}
}

func mustLoad(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

func utc(s string) time.Time {
	at, err := time.Parse("2006-01-02T15:04Z", s)
	if err != nil {
		panic(err)
	}
	return at
}

func timingOf(t *testing.T, task *Task) timing {
	t.Helper()
	if err := task.schedule.Err(); err != nil {
		t.Fatal(err)
	}
	tm, err := newTiming(task.expression(), task.loc)
	if err != nil {
		t.Fatal(err)
	}
	return tm
}

// The next run, and the run after it, across time zones and the 2026
// daylight-saving changes: New York goes forward at 02:00 on 8 March and
// back at 02:00 on 1 November; London forward at 01:00 on 29 March and back
// at 02:00 on 25 October; Dhaka has none.
func TestTheNextRunAcrossTimeZonesAndDaylightSaving(t *testing.T) {
	cases := []struct {
		name  string
		task  *Task
		from  string
		want  []string // successive next runs, UTC
		local []string // the same, on the task's wall clock
	}{
		{
			name: "Dhaka, no daylight saving", task: newTask().DailyAt("09:00").Timezone("Asia/Dhaka"),
			from: "2026-12-25T00:00Z", want: []string{"2026-12-25T03:00Z", "2026-12-26T03:00Z"},
			local: []string{"2026-12-25 09:00 +06", "2026-12-26 09:00 +06"},
		},
		{
			name: "New York, 02:30 on the night the clock goes forward runs at 03:00", task: newTask().DailyAt("02:30").Timezone("America/New_York"),
			from: "2026-03-07T06:00Z", want: []string{"2026-03-07T07:30Z", "2026-03-08T07:00Z", "2026-03-09T06:30Z"},
			local: []string{"2026-03-07 02:30 EST", "2026-03-08 03:00 EDT", "2026-03-09 02:30 EDT"},
		},
		{
			name: "New York, 01:30 on the night the clock goes back runs once", task: newTask().DailyAt("01:30").Timezone("America/New_York"),
			from: "2026-11-01T00:00Z", want: []string{"2026-11-01T05:30Z", "2026-11-02T06:30Z"},
			local: []string{"2026-11-01 01:30 EDT", "2026-11-02 01:30 EST"},
		},
		{
			name: "New York, hourly runs in both 01:00s", task: newTask().Hourly().Timezone("America/New_York"),
			from: "2026-11-01T04:30Z", want: []string{"2026-11-01T05:00Z", "2026-11-01T06:00Z", "2026-11-01T07:00Z"},
			local: []string{"2026-11-01 01:00 EDT", "2026-11-01 01:00 EST", "2026-11-01 02:00 EST"},
		},
		{
			name: "New York, hourly owes nothing for the missing hour", task: newTask().Hourly().Timezone("America/New_York"),
			from: "2026-03-08T06:30Z", want: []string{"2026-03-08T07:00Z", "2026-03-08T08:00Z"},
			local: []string{"2026-03-08 03:00 EDT", "2026-03-08 04:00 EDT"},
		},
		{
			name: "London, 01:30 in the gap runs at 02:00 BST", task: newTask().DailyAt("01:30").Timezone("Europe/London"),
			from: "2026-03-28T12:00Z", want: []string{"2026-03-29T01:00Z", "2026-03-30T00:30Z"},
			local: []string{"2026-03-29 02:00 BST", "2026-03-30 01:30 BST"},
		},
		{
			name: "London, 01:30 on the night the clock goes back runs once", task: newTask().DailyAt("01:30").Timezone("Europe/London"),
			from: "2026-10-24T12:00Z", want: []string{"2026-10-25T00:30Z", "2026-10-26T01:30Z"},
			local: []string{"2026-10-25 01:30 BST", "2026-10-26 01:30 GMT"},
		},
		{
			name: "weekly on Monday, New York, across the change", task: newTask().WeeklyOn(time.Monday, "08:00").Timezone("America/New_York"),
			from: "2026-03-01T00:00Z", want: []string{"2026-03-02T13:00Z", "2026-03-09T12:00Z"},
			local: []string{"2026-03-02 08:00 EST", "2026-03-09 08:00 EDT"},
		},
		{
			name: "weekdays skip the weekend", task: newTask().DailyAt("08:00").Weekdays(),
			from: "2026-12-25T09:00Z", want: []string{"2026-12-28T08:00Z", "2026-12-29T08:00Z"},
			local: []string{"2026-12-28 08:00 UTC", "2026-12-29 08:00 UTC"},
		},
		{
			name: "the 31st skips the months without one", task: newTask().MonthlyOn(31, "00:00"),
			from: "2026-01-31T01:00Z", want: []string{"2026-03-31T00:00Z", "2026-05-31T00:00Z"},
			local: []string{"2026-03-31 00:00 UTC", "2026-05-31 00:00 UTC"},
		},
		{
			name: "CRON_TZ in a raw expression", task: newTask().Cron("CRON_TZ=Asia/Dhaka 0 9 * * *"),
			from: "2026-12-25T00:00Z", want: []string{"2026-12-25T03:00Z"},
			local: []string{"2026-12-25 09:00 +06"},
		},
		{
			name: "CRON_TZ beats Timezone", task: newTask().Cron("CRON_TZ=Asia/Dhaka 0 9 * * *").Timezone("Europe/London"),
			from: "2026-12-25T00:00Z", want: []string{"2026-12-25T03:00Z"},
			local: []string{"2026-12-25 09:00 +06"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tm := timingOf(t, c.task)
			at := utc(c.from)
			for i, want := range c.want {
				next := tm.next(at)
				if !next.Equal(utc(want)) {
					t.Fatalf("next run %d after %s = %s (%s), want %s", i+1, at.Format(time.RFC3339), next.UTC().Format(time.RFC3339),
						next.In(tm.loc).Format("2006-01-02 15:04 MST"), want)
				}
				if got := next.In(tm.loc).Format("2006-01-02 15:04 MST"); got != c.local[i] {
					t.Errorf("next run %d on the wall clock = %s, want %s", i+1, got, c.local[i])
				}
				if !tm.due(next) {
					t.Errorf("next run %d (%s) is not due", i+1, want)
				}
				at = next
			}
		})
	}
}

// Counted minute by minute over the local day of each change, as the
// scheduler ticks: a daily task runs once, an hourly one once per real hour
// and a fifteen-minute one in every real quarter hour.
func TestRunsCountedOverTheDaysTheClockChanges(t *testing.T) {
	ny := mustLoad(t, "America/New_York")
	london := mustLoad(t, "Europe/London")
	cases := []struct {
		name string
		task *Task
		day  time.Time // local midnight
		want int
	}{
		{"New York forward, daily 02:30", newTask().DailyAt("02:30").In(ny), time.Date(2026, 3, 8, 0, 0, 0, 0, ny), 1},
		{"New York forward, daily 02:00", newTask().DailyAt("02:00").In(ny), time.Date(2026, 3, 8, 0, 0, 0, 0, ny), 1},
		{"New York forward, daily 03:00", newTask().DailyAt("03:00").In(ny), time.Date(2026, 3, 8, 0, 0, 0, 0, ny), 1},
		{"New York forward, hourly", newTask().Hourly().In(ny), time.Date(2026, 3, 8, 0, 0, 0, 0, ny), 23},
		{"New York forward, every 15 minutes", newTask().EveryFifteenMinutes().In(ny), time.Date(2026, 3, 8, 0, 0, 0, 0, ny), 92},
		{"New York forward, twice daily 02:00 and 14:00", newTask().TwiceDaily(2, 14).In(ny), time.Date(2026, 3, 8, 0, 0, 0, 0, ny), 2},
		{"New York back, daily 01:30", newTask().DailyAt("01:30").In(ny), time.Date(2026, 11, 1, 0, 0, 0, 0, ny), 1},
		{"New York back, daily 01:00", newTask().DailyAt("01:00").In(ny), time.Date(2026, 11, 1, 0, 0, 0, 0, ny), 1},
		{"New York back, hourly", newTask().Hourly().In(ny), time.Date(2026, 11, 1, 0, 0, 0, 0, ny), 25},
		{"New York back, every minute", newTask().EveryMinute().In(ny), time.Date(2026, 11, 1, 0, 0, 0, 0, ny), 25 * 60},
		{"London forward, daily 01:30", newTask().DailyAt("01:30").In(london), time.Date(2026, 3, 29, 0, 0, 0, 0, london), 1},
		{"London back, daily 01:30", newTask().DailyAt("01:30").In(london), time.Date(2026, 10, 25, 0, 0, 0, 0, london), 1},
		{"London back, hourly at :45", newTask().HourlyAt(45).In(london), time.Date(2026, 10, 25, 0, 0, 0, 0, london), 25},
		{"legacy expression in UTC", NewSchedule(nil).Add(ScheduledJob{ID: "x", Schedule: "17 * * * *", Location: time.UTC}), time.Date(2026, 3, 8, 0, 0, 0, 0, time.UTC), 24},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tm := timingOf(t, c.task)
			end := time.Date(c.day.Year(), c.day.Month(), c.day.Day()+1, 0, 0, 0, 0, c.day.Location())
			runs := 0
			for slot := c.day; slot.Before(end); slot = slot.Add(time.Minute) {
				if tm.due(slot) {
					runs++
				}
			}
			if runs != c.want {
				t.Fatalf("%d runs over %s, want %d", runs, c.day.Format("2006-01-02 MST"), c.want)
			}
		})
	}
}

// A ScheduledJob keeps reading time.Local, as robfig/cron's runner did; a
// fluent task reads UTC unless told otherwise.
func TestTheDefaultZones(t *testing.T) {
	legacy := NewSchedule(nil).Add(ScheduledJob{ID: "x", Schedule: "0 3 * * *"})
	if tm := timingOf(t, legacy); tm.loc != time.Local {
		t.Errorf("a ScheduledJob reads %v, want time.Local", tm.loc)
	}
	if tm := timingOf(t, newTask().DailyAt("03:00")); tm.loc != time.UTC {
		t.Errorf("a fluent task reads %v, want UTC", tm.loc)
	}
}

func TestAnExpressionThatNeverFiresHasNoNextRun(t *testing.T) {
	tm := timingOf(t, newTask().Cron("0 0 30 2 *"))
	if next := tm.next(utc("2026-01-01T00:00Z")); !next.IsZero() {
		t.Fatalf("next = %s, want never", next)
	}
	leap := timingOf(t, newTask().Cron("0 0 29 2 *"))
	if next := leap.next(utc("2026-03-01T00:00Z")); !next.Equal(utc("2028-02-29T00:00Z")) {
		t.Fatalf("next 29 February = %s", next)
	}
}

func BenchmarkDue(b *testing.B) {
	ny, _ := time.LoadLocation("America/New_York")
	tasks := []*Task{
		newTask().EveryMinute(), newTask().EveryFiveMinutes(), newTask().HourlyAt(17),
		newTask().DailyAt("03:00").In(ny), newTask().WeeklyOn(time.Monday, "08:00"), newTask().MonthlyOn(15, "09:30"),
	}
	var timings []timing
	for _, task := range tasks {
		tm, err := newTiming(task.expression(), task.loc)
		if err != nil {
			b.Fatal(err)
		}
		timings = append(timings, tm)
	}
	slot := utc("2026-12-25T10:00Z")
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		for j := range timings {
			_ = timings[j].due(slot)
		}
		slot = slot.Add(time.Minute)
	}
}
