package scheduler

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// The frequency methods each set some fields of the task's cron expression
// and leave the rest, so a day filter composes with a time of day. Times
// are "HH:MM", 24-hour, on the task's time zone (UTC unless Timezone).

// Cron sets the task's expression as written: five fields, an @descriptor,
// or either after CRON_TZ=Zone. It replaces anything the other frequency
// methods set.
func (t *Task) Cron(expr string) *Task {
	expr = strings.TrimSpace(expr)
	if expr == "" {
		t.fail(fmt.Errorf("Cron(%q): empty expression", expr))
		return t
	}
	t.raw = expr
	return t
}

func (t *Task) set(minute, hour, dom, month string) *Task {
	t.raw = ""
	t.fields[0], t.fields[1], t.fields[2], t.fields[3] = minute, hour, dom, month
	return t
}

// EveryMinute runs the task every minute.
func (t *Task) EveryMinute() *Task { return t.set("*", "*", "*", "*") }

// EveryNMinutes runs the task every n minutes from the top of the hour; n
// must divide 60 so the gap is the same across the hour.
func (t *Task) EveryNMinutes(n int) *Task {
	if n < 1 || n > 30 || 60%n != 0 {
		t.fail(fmt.Errorf("EveryNMinutes(%d): n must divide 60 (1, 2, 3, 4, 5, 6, 10, 12, 15, 20 or 30)", n))
		return t
	}
	if n == 1 {
		return t.EveryMinute()
	}
	return t.set("*/"+strconv.Itoa(n), "*", "*", "*")
}

// EveryTwoMinutes runs the task every two minutes.
func (t *Task) EveryTwoMinutes() *Task { return t.EveryNMinutes(2) }

// EveryFiveMinutes runs the task every five minutes.
func (t *Task) EveryFiveMinutes() *Task { return t.EveryNMinutes(5) }

// EveryTenMinutes runs the task every ten minutes.
func (t *Task) EveryTenMinutes() *Task { return t.EveryNMinutes(10) }

// EveryFifteenMinutes runs the task every fifteen minutes.
func (t *Task) EveryFifteenMinutes() *Task { return t.EveryNMinutes(15) }

// EveryThirtyMinutes runs the task on the hour and the half hour.
func (t *Task) EveryThirtyMinutes() *Task { return t.EveryNMinutes(30) }

// Hourly runs the task at the top of every hour.
func (t *Task) Hourly() *Task { return t.set("0", "*", "*", "*") }

// HourlyAt runs the task every hour at minute m.
func (t *Task) HourlyAt(m int) *Task {
	if m < 0 || m > 59 {
		t.fail(fmt.Errorf("HourlyAt(%d): the minute must be 0 to 59", m))
		return t
	}
	return t.set(strconv.Itoa(m), "*", "*", "*")
}

// EveryNHours runs the task every n hours from midnight, at minute 0; n
// must divide 24.
func (t *Task) EveryNHours(n int) *Task {
	if n < 1 || n > 12 || 24%n != 0 {
		t.fail(fmt.Errorf("EveryNHours(%d): n must divide 24 (1, 2, 3, 4, 6, 8 or 12)", n))
		return t
	}
	if n == 1 {
		return t.Hourly()
	}
	return t.set("0", "*/"+strconv.Itoa(n), "*", "*")
}

// Daily runs the task at midnight.
func (t *Task) Daily() *Task { return t.set("0", "0", "*", "*") }

// DailyAt runs the task every day at hhmm.
func (t *Task) DailyAt(hhmm string) *Task {
	h, m, ok := t.clock("DailyAt", hhmm)
	if !ok {
		return t
	}
	return t.set(m, h, "*", "*")
}

// TwiceDaily runs the task at minute 0 of hours first and second.
func (t *Task) TwiceDaily(first, second int) *Task {
	return t.TwiceDailyAt(first, second, 0)
}

// TwiceDailyAt runs the task at minute of hours first and second.
func (t *Task) TwiceDailyAt(first, second, minute int) *Task {
	if first < 0 || first > 23 || second < 0 || second > 23 || first == second || minute < 0 || minute > 59 {
		t.fail(fmt.Errorf("TwiceDailyAt(%d, %d, %d): two different hours 0 to 23 and a minute 0 to 59", first, second, minute))
		return t
	}
	if first > second {
		first, second = second, first
	}
	return t.set(strconv.Itoa(minute), strconv.Itoa(first)+","+strconv.Itoa(second), "*", "*")
}

// At sets the time of day, keeping the days: Weekdays().At("09:30").
func (t *Task) At(hhmm string) *Task {
	h, m, ok := t.clock("At", hhmm)
	if !ok {
		return t
	}
	t.raw = ""
	t.fields[0], t.fields[1] = m, h
	return t
}

// Weekly runs the task at midnight between Saturday and Sunday.
func (t *Task) Weekly() *Task {
	t.set("0", "0", "*", "*")
	t.fields[4] = "0"
	return t
}

// WeeklyOn runs the task every week on day at hhmm.
func (t *Task) WeeklyOn(day time.Weekday, hhmm string) *Task {
	h, m, ok := t.clock("WeeklyOn", hhmm)
	if !ok {
		return t
	}
	if day < time.Sunday || day > time.Saturday {
		t.fail(fmt.Errorf("WeeklyOn(%d): not a day of the week", day))
		return t
	}
	t.set(m, h, "*", "*")
	t.fields[4] = strconv.Itoa(int(day))
	return t
}

// Monthly runs the task at midnight on the first of the month.
func (t *Task) Monthly() *Task { return t.set("0", "0", "1", "*") }

// MonthlyOn runs the task on day of every month at hhmm. A month without
// that day (the 31st of April) is skipped.
func (t *Task) MonthlyOn(day int, hhmm string) *Task {
	h, m, ok := t.clock("MonthlyOn", hhmm)
	if !ok {
		return t
	}
	if day < 1 || day > 31 {
		t.fail(fmt.Errorf("MonthlyOn(%d): the day must be 1 to 31", day))
		return t
	}
	return t.set(m, h, strconv.Itoa(day), "*")
}

// Quarterly runs the task at midnight on the first of January, April, July
// and October.
func (t *Task) Quarterly() *Task { return t.set("0", "0", "1", "1,4,7,10") }

// Yearly runs the task at midnight on the first of January.
func (t *Task) Yearly() *Task { return t.set("0", "0", "1", "1") }

// Weekdays runs the task Monday to Friday only.
func (t *Task) Weekdays() *Task { return t.days("1-5") }

// Weekends runs the task on Saturday and Sunday only.
func (t *Task) Weekends() *Task { return t.days("0,6") }

// Days runs the task on the days given only.
func (t *Task) Days(days ...time.Weekday) *Task {
	if len(days) == 0 {
		t.fail(fmt.Errorf("Days(): name at least one day"))
		return t
	}
	seen := [7]bool{}
	for _, d := range days {
		if d < time.Sunday || d > time.Saturday {
			t.fail(fmt.Errorf("Days(%d): not a day of the week", d))
			return t
		}
		seen[d] = true
	}
	var list []string
	for d, on := range seen {
		if on {
			list = append(list, strconv.Itoa(d))
		}
	}
	return t.days(strings.Join(list, ","))
}

func (t *Task) days(dow string) *Task {
	if t.raw != "" {
		t.fail(fmt.Errorf("a day filter after Cron: write the days into the expression"))
		return t
	}
	t.fields[4] = dow
	return t
}

// clock parses "HH:MM" into the hour and minute fields.
func (t *Task) clock(method, hhmm string) (hour, minute string, ok bool) {
	m, err := clockMinutes(hhmm)
	if err != nil {
		t.fail(fmt.Errorf("%s: %w", method, err))
		return "", "", false
	}
	return strconv.Itoa(m / 60), strconv.Itoa(m % 60), true
}

// clockMinutes reads "HH:MM" (or "H:MM") as minutes past midnight.
func clockMinutes(hhmm string) (int, error) {
	h, m, found := strings.Cut(strings.TrimSpace(hhmm), ":")
	hour, errH := strconv.Atoi(h)
	minute, errM := strconv.Atoi(m)
	if !found || errH != nil || errM != nil || len(m) != 2 || hour < 0 || hour > 23 || minute < 0 || minute > 59 {
		return 0, fmt.Errorf("%q is not a time of day; write \"HH:MM\", 00:00 to 23:59", hhmm)
	}
	return hour*60 + minute, nil
}

var dayNames = [...]string{"Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"}

// describe says in words when a five-field expression fires, for
// schedule:list and logs; anything it has no words for is shown as the
// expression.
func describe(expr string) string {
	f := strings.Fields(expr)
	if len(f) != 5 {
		return expr
	}
	minute, hour, dom, month, dow := f[0], f[1], f[2], f[3], f[4]
	var when string
	_, minErr := strconv.Atoi(minute)
	_, hourErr := strconv.Atoi(hour)
	switch {
	case minute == "*" && hour == "*":
		when = "every minute"
	case strings.HasPrefix(minute, "*/") && hour == "*":
		when = "every " + minute[2:] + " minutes"
	case minErr == nil && hour == "*":
		if minute == "0" {
			when = "hourly"
		} else {
			when = fmt.Sprintf("hourly at :%02d", atoi(minute))
		}
	case minErr == nil && strings.HasPrefix(hour, "*/"):
		when = fmt.Sprintf("every %s hours at :%02d", hour[2:], atoi(minute))
	case minErr == nil && hourErr == nil:
		when = "at " + hhmm(hour, minute)
	case minErr == nil && isList(hour):
		var times []string
		for _, h := range strings.Split(hour, ",") {
			times = append(times, hhmm(h, minute))
		}
		when = "at " + strings.Join(times, " and ")
	default:
		return expr
	}
	var days string
	switch {
	case dom == "*" && month == "*" && dow == "*":
		if strings.HasPrefix(when, "at ") {
			days = "daily"
		}
	case dom == "*" && month == "*" && dow == "1-5":
		days = "on weekdays"
	case dom == "*" && month == "*" && dow == "0,6":
		days = "on weekends"
	case dom == "*" && month == "*" && isList(dow):
		var names []string
		for _, d := range strings.Split(dow, ",") {
			n, _ := strconv.Atoi(d)
			names = append(names, dayNames[n%7])
		}
		days = "weekly on " + strings.Join(names, ", ")
	case month == "*" && dow == "*" && isNumber(dom):
		days = "monthly on day " + dom
	case dom == "1" && month == "1,4,7,10" && dow == "*":
		days = "quarterly"
	case isNumber(dom) && isNumber(month) && dow == "*":
		m, _ := strconv.Atoi(month)
		days = "yearly on " + time.Month(m).String()[:3] + " " + dom
	default:
		return expr
	}
	if days == "" {
		return when
	}
	return days + " " + when
}

func hhmm(hour, minute string) string {
	h, _ := strconv.Atoi(hour)
	m, _ := strconv.Atoi(minute)
	return fmt.Sprintf("%02d:%02d", h, m)
}

func atoi(s string) int {
	n, _ := strconv.Atoi(s)
	return n
}

func isNumber(s string) bool {
	_, err := strconv.Atoi(s)
	return err == nil
}

func isList(s string) bool {
	for _, part := range strings.Split(s, ",") {
		if !isNumber(part) {
			return false
		}
	}
	return true
}
