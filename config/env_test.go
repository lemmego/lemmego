package config

import (
	"bytes"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

func problemsOf(t *testing.T, e *Env) Problems {
	t.Helper()
	err := e.Err()
	if err == nil {
		return nil
	}
	var ps Problems
	if !errors.As(err, &ps) {
		t.Fatalf("Err() = %T, want Problems", err)
	}
	return ps
}

func TestEnvEmptyIsUnsetAndValuesAreTrimmed(t *testing.T) {
	e := MapEnv(map[string]string{"BLANK": "   ", "EMPTY": "", "NAME": "  shark  "})
	if e.Has("BLANK") || e.Has("EMPTY") || e.Has("MISSING") {
		t.Fatal("a blank, empty or missing variable reported as set")
	}
	if got := e.String("EMPTY", "fallback"); got != "fallback" {
		t.Fatalf("String(EMPTY) = %q, want the fallback", got)
	}
	if got := e.Int("BLANK", 7); got != 7 {
		t.Fatalf("Int(BLANK) = %d, want the fallback", got)
	}
	if got := e.String("NAME", ""); got != "shark" {
		t.Fatalf("String(NAME) = %q, want it trimmed", got)
	}
	if err := e.Err(); err != nil {
		t.Fatalf("unset variables recorded problems: %v", err)
	}
}

func TestEnvReadersParseAndRecordEveryFailure(t *testing.T) {
	e := MapEnv(map[string]string{
		"PORT": "54x2", "GOOD_PORT": " 5432 ", "BIG": "9000000000", "RATIO": "0.5", "BAD_RATIO": "half",
		"ON": "yes", "OFF": "Off", "BAD_BOOL": "maybe",
		"TTL": "90s", "BAD_TTL": "2 hrs",
		"HOSTS": " a, ,b ,", "COMMAS": " , ",
		"MAILER": "SMTP", "BAD_MAILER": "carrier-pigeon",
	})
	if got := e.Int("PORT", 1); got != 1 {
		t.Fatalf("Int(PORT) = %d, want the fallback", got)
	}
	if got := e.Int("GOOD_PORT", 1); got != 5432 {
		t.Fatalf("Int(GOOD_PORT) = %d", got)
	}
	if got := e.Int64("BIG", 0); got != 9000000000 {
		t.Fatalf("Int64(BIG) = %d", got)
	}
	if got := e.Float("RATIO", 0); got != 0.5 {
		t.Fatalf("Float(RATIO) = %v", got)
	}
	if got := e.Float("BAD_RATIO", 2); got != 2 {
		t.Fatalf("Float(BAD_RATIO) = %v", got)
	}
	if !e.Bool("ON", false) || e.Bool("OFF", true) || !e.Bool("BAD_BOOL", true) {
		t.Fatal("Bool readers")
	}
	if got := e.Duration("TTL", 0); got != 90*time.Second {
		t.Fatalf("Duration(TTL) = %v", got)
	}
	if got := e.Duration("BAD_TTL", time.Minute); got != time.Minute {
		t.Fatalf("Duration(BAD_TTL) = %v", got)
	}
	if got := e.List("HOSTS", nil); !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Fatalf("List(HOSTS) = %q", got)
	}
	if got := e.List("COMMAS", []string{"x"}); !reflect.DeepEqual(got, []string{"x"}) {
		t.Fatalf("List(COMMAS) = %q, want the fallback", got)
	}
	if got := e.OneOf("MAILER", "log", "log", "smtp"); got != "smtp" {
		t.Fatalf("OneOf(MAILER) = %q, want the allowed spelling", got)
	}
	if got := e.OneOf("BAD_MAILER", "log", "log", "smtp"); got != "log" {
		t.Fatalf("OneOf(BAD_MAILER) = %q", got)
	}
	if got := e.OneOf("UNSET", "log", "log", "smtp"); got != "log" {
		t.Fatalf("OneOf(UNSET) = %q", got)
	}

	got := problemsOf(t, e)
	want := []struct{ key, value, reason string }{
		{"PORT", "54x2", "not a whole number"},
		{"BAD_RATIO", "half", "not a number"},
		{"BAD_BOOL", "maybe", "not true or false"},
		{"BAD_TTL", "2 hrs", `not a duration; use a unit, for example "120m"`},
		{"BAD_MAILER", "carrier-pigeon", "not one of log, smtp"},
	}
	if len(got) != len(want) {
		t.Fatalf("problems = %v, want %d of them", got, len(want))
	}
	for i, w := range want {
		if got[i].Key != w.key || got[i].Value != w.value || got[i].Reason != w.reason {
			t.Errorf("problem %d = %+v, want %+v", i, got[i], w)
		}
	}
}

func TestEnvRequireAndValue(t *testing.T) {
	e := MapEnv(map[string]string{"SECRET_NAME": "x", "LIFETIME": "120", "BAD_LIFETIME": "2 hrs", "SITE": "Strict"})
	if got := e.Require("SECRET_NAME"); got != "x" {
		t.Fatalf("Require = %q", got)
	}
	if got := e.Require("STRIPE_SECRET_KEY"); got != "" {
		t.Fatalf("Require(missing) = %q", got)
	}
	if got := e.Value("LIFETIME", time.Hour, DurationOrMinutes); got != 120*time.Minute {
		t.Fatalf("Value(LIFETIME) = %v", got)
	}
	if got := e.Value("BAD_LIFETIME", time.Hour, DurationOrMinutes); got != time.Hour {
		t.Fatalf("Value(BAD_LIFETIME) = %v", got)
	}
	if got := e.Value("SITE", http.SameSiteLaxMode, ParseSameSite); got != http.SameSiteStrictMode {
		t.Fatalf("Value(SITE) = %v", got)
	}
	ps := problemsOf(t, e)
	if len(ps) != 2 || ps[0].Key != "STRIPE_SECRET_KEY" || ps[0].Reason != "required and not set" || ps[1].Key != "BAD_LIFETIME" {
		t.Fatalf("problems = %#v", ps)
	}
}

func TestEnvScopesLabelAndDedupeMerges(t *testing.T) {
	e := MapEnv(map[string]string{"REDIS_PORT": "abc", "DB_PORT": "x"})
	e.Scope("db").Int("DB_PORT", 5432)
	for _, scope := range []string{"cache", "queue", "session", "cache"} {
		e.Scope(scope).Int("REDIS_PORT", 6379)
	}
	e.Scope("db").Int("DB_PORT", 5432)
	ps := problemsOf(t, e)
	if len(ps) != 2 {
		t.Fatalf("problems = %v, want two after deduplication", ps)
	}
	if ps[0].Key != "DB_PORT" || ps[0].Scope != "db" {
		t.Fatalf("first problem = %+v", ps[0])
	}
	if ps[1].Key != "REDIS_PORT" || ps[1].Scope != "cache, queue, session" {
		t.Fatalf("second problem = %+v, want the scopes merged in read order", ps[1])
	}
}

func TestProblemsRedactSecretLookingValues(t *testing.T) {
	e := MapEnv(map[string]string{
		"DB_PASSWORD": "hunter2", "APP_KEY": "base64:abc", "TASKER_DSN": "postgres://u:p@h/db",
		"REDIS_URL": "redis://:topsecret@cache:x", "MONKEY_COUNT": "many",
	})
	e.Problem("DB_PASSWORD", "too short")
	e.Problem("APP_KEY", "not a valid key")
	e.Problem("TASKER_DSN", "unreachable")
	e.Problem("REDIS_URL", "bad")
	e.Int("MONKEY_COUNT", 0)
	e.Record(Problem{Key: "API_TOKEN", Value: "tok_live_123", Reason: "revoked"})

	report := problemsOf(t, e).Report()
	for _, secret := range []string{"hunter2", "base64:abc", "u:p@", "topsecret", "tok_live_123"} {
		if strings.Contains(report, secret) {
			t.Fatalf("report leaks %q:\n%s", secret, report)
		}
	}
	for _, want := range []string{"DB_PASSWORD=(redacted)", "APP_KEY=(redacted)", `REDIS_URL="redis://:xxxxx@cache:x"`, `MONKEY_COUNT="many"`} {
		if !strings.Contains(report, want) {
			t.Fatalf("report lacks %s:\n%s", want, report)
		}
	}
}

func TestProblemsReportFormat(t *testing.T) {
	e := MapEnv(map[string]string{"DB_PORT": "54x2", "REDIS_PORT": "abc"})
	e.Scope("db").Int("DB_PORT", 0)
	e.Scope("cache").Int("REDIS_PORT", 0)
	e.Scope("queue").Int("REDIS_PORT", 0)
	e.Scope("settings").Require("STRIPE_SECRET_KEY")
	got := problemsOf(t, e).Error()
	want := "3 settings need fixing:\n\n" +
		`  DB_PORT="54x2"     not a whole number    [db]` + "\n" +
		`  REDIS_PORT="abc"   not a whole number    [cache, queue]` + "\n" +
		`  STRIPE_SECRET_KEY  required and not set  [settings]`
	if got != want {
		t.Fatalf("Error() =\n%s\nwant\n%s", got, want)
	}
	if report := problemsOf(t, e).Report(); !strings.HasPrefix(report, "lemmego: the application cannot start — 3 settings need fixing:") {
		t.Fatalf("Report() =\n%s", report)
	}
}

func TestEnvSealLogsLateProblemsInsteadOfCollecting(t *testing.T) {
	var logged bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	e := MapEnv(map[string]string{"EARLY": "x", "LATE": "y"})
	e.Int("EARLY", 1)
	e.Seal()
	if got := e.Scope("late").Int("LATE", 2); got != 2 {
		t.Fatalf("a read after Seal = %d, want the fallback", got)
	}
	ps := problemsOf(t, e)
	if len(ps) != 1 || ps[0].Key != "EARLY" {
		t.Fatalf("problems = %v, want only the one read before Seal", ps)
	}
	if !strings.Contains(logged.String(), "LATE") || !strings.Contains(logged.String(), "level=ERROR") {
		t.Fatalf("the late problem was not logged: %q", logged.String())
	}
}

func TestEnvWithOverlaysWithoutTouchingTheProcess(t *testing.T) {
	t.Setenv("LEMMEGO_ENV_TEST_BASE", "process")
	t.Setenv("LEMMEGO_ENV_TEST_HIDDEN", "process")
	base := ProcessEnv()
	e := base.With(map[string]string{
		"LEMMEGO_ENV_TEST_NAME":   "overlay",
		"LEMMEGO_ENV_TEST_HIDDEN": "",
		"LEMMEGO_ENV_TEST_REF":    "${LEMMEGO_ENV_TEST_NAME}-${LEMMEGO_ENV_TEST_BASE}",
	})
	if got := e.String("LEMMEGO_ENV_TEST_NAME", ""); got != "overlay" {
		t.Fatalf("overlay value = %q", got)
	}
	if got := e.String("LEMMEGO_ENV_TEST_BASE", ""); got != "process" {
		t.Fatalf("process value through the overlay = %q", got)
	}
	if e.Has("LEMMEGO_ENV_TEST_HIDDEN") {
		t.Fatal(`an overlay "" did not unset the process value`)
	}
	if got := e.String("LEMMEGO_ENV_TEST_REF", ""); got != "overlay-process" {
		t.Fatalf("expanded reference = %q", got)
	}
	if _, ok := os.LookupEnv("LEMMEGO_ENV_TEST_NAME"); ok {
		t.Fatal("With wrote to the process environment")
	}
	e.Int("LEMMEGO_ENV_TEST_NAME", 0)
	if base.Err() == nil {
		t.Fatal("a view made by With does not share its parent's problems")
	}
}

func TestProcessEnvReportsAnUnparsableDotEnvFirst(t *testing.T) {
	saved := dotEnv
	t.Cleanup(func() { dotEnv = saved })
	dotEnv.path, dotEnv.err = "/srv/app/.env", errors.New(`unexpected character "\"" in variable name`)

	e := ProcessEnv()
	e.Require("LEMMEGO_ENV_TEST_REQUIRED_AND_ABSENT")
	ps := problemsOf(t, e)
	if len(ps) != 2 || ps[0].Key != "/srv/app/.env" || !strings.Contains(ps[0].Reason, "could not be parsed") {
		t.Fatalf("problems = %#v, want the .env failure first", ps)
	}
	if fresh := ProcessEnv(); len(problemsOf(t, fresh)) != 1 {
		t.Fatal("ProcessEnv shares a problem list between calls")
	}
}

func TestParsers(t *testing.T) {
	cases := []struct {
		parse func(string) (time.Duration, error)
		in    string
		want  time.Duration
		ok    bool
	}{
		{Seconds, "300", 300 * time.Second, true},
		{Seconds, "5m", 5 * time.Minute, true},
		{Seconds, "five", 0, false},
		{Seconds, "-1", 0, false},
		{Hours, "24", 24 * time.Hour, true},
		{Hours, "x", 0, false},
		{DurationOrMinutes, "120", 120 * time.Minute, true},
		{DurationOrMinutes, "2h", 2 * time.Hour, true},
		{DurationOrMinutes, "2 hrs", 0, false},
	}
	for _, c := range cases {
		got, err := c.parse(c.in)
		if (err == nil) != c.ok || (c.ok && got != c.want) {
			t.Errorf("parse(%q) = %v, %v; want %v ok=%v", c.in, got, err, c.want, c.ok)
		}
	}
	for in, want := range map[string]http.SameSite{"lax": http.SameSiteLaxMode, "STRICT": http.SameSiteStrictMode, "none": http.SameSiteNoneMode} {
		if got, err := ParseSameSite(in); err != nil || got != want {
			t.Errorf("ParseSameSite(%q) = %v, %v", in, got, err)
		}
	}
	if _, err := ParseSameSite("sometimes"); err == nil || !strings.Contains(err.Error(), "lax, strict or none") {
		t.Errorf("ParseSameSite(sometimes) error = %v", err)
	}
	params, err := ParseQuery("sslmode=disable&connect_timeout=5&sslmode=require")
	if err != nil || !reflect.DeepEqual(params, map[string]string{"sslmode": "disable", "connect_timeout": "5"}) {
		t.Errorf("ParseQuery = %v, %v", params, err)
	}
	if _, err := ParseQuery("a=%zz"); err == nil {
		t.Error("ParseQuery accepted a malformed escape")
	}
}

func TestSharedRedis(t *testing.T) {
	got := SharedRedis(MapEnv(nil))
	if got.Addr() != "localhost:6379" || got.DB != 0 || got.Password != "" {
		t.Fatalf("defaults = %+v", got)
	}
	got = SharedRedis(MapEnv(map[string]string{"REDIS_URL": "redis://:pw@cache.internal:6380/2", "REDIS_DB": "3"}))
	if got.Addr() != "cache.internal:6380" || got.Password != "pw" || got.DB != 3 {
		t.Fatalf("from URL with REDIS_DB = %+v", got)
	}
	e := MapEnv(map[string]string{"REDIS_URL": "http://nope", "REDIS_PORT": "abc"})
	SharedRedis(e.Scope("cache"))
	SharedRedis(e.Scope("session"))
	ps := problemsOf(t, e)
	if len(ps) != 2 || ps[0].Key != "REDIS_URL" || ps[1].Key != "REDIS_PORT" || ps[1].Scope != "cache, session" {
		t.Fatalf("problems = %v", ps)
	}
}

func TestAsProblems(t *testing.T) {
	joined := errors.Join(Problem{Key: "A", Reason: "bad"}, errors.New("plain"), Problems{{Key: "B", Reason: "worse", Scope: "x"}})
	ps := AsProblems(joined, "mod")
	if len(ps) != 3 || ps[0].Scope != "mod" || ps[1].Reason != "plain" || ps[2].Scope != "x" {
		t.Fatalf("AsProblems = %#v", ps)
	}
}
