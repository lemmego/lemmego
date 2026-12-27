package sqldriver

import (
	"context"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"lemmego.org/tasker"
)

// zoneChild marks the test binary run again by TestTimesHoldInEveryZone in
// one zone.
const zoneChild = "TASKER_ZONE_CHILD"

// TestTimesHoldInEveryZone runs timesHold in a process of each zone — UTC,
// Asia/Dhaka (+06:00) and America/New_York (-05:00, or -04:00) — against
// SQLite and each server whose DSN is set, and against PostgreSQL, MySQL
// and MariaDB again with the session in a zone of its own (+05:30). The
// zone is the process's, set with TZ, because that is what time.Now reads.
func TestTimesHoldInEveryZone(t *testing.T) {
	if os.Getenv(zoneChild) != "" {
		timesHold(t)
		return
	}
	for _, zone := range []string{"UTC", "Asia/Dhaka", "America/New_York"} {
		t.Run(zone, func(t *testing.T) {
			cmd := exec.Command(os.Args[0], "-test.run=^TestTimesHoldInEveryZone$", "-test.count=1", "-test.v")
			cmd.Env = append(os.Environ(), "TZ="+zone, zoneChild+"=1")
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("in %s: %v\n%s", zone, err, out)
			}
			if !strings.Contains(string(out), "--- PASS: TestTimesHoldInEveryZone") {
				t.Fatalf("in %s the run did not pass:\n%s", zone, out)
			}
			t.Logf("in %s:\n%s", zone, out)
		})
	}
}

// timesHold checks, in this process's zone, what depends on the driver's
// times agreeing with each other: a job due now is claimed and one due in an
// hour is not (due now: two seconds ago); a job claimed a moment ago is not reaped as stale; the times
// read back are the instants written; a lock held for an hour is refused to
// another node and one whose time is up is taken.
func timesHold(t *testing.T) {
	t.Logf("process zone %s", time.Now().Format("MST -07:00"))
	t.Run("sqlite", func(t *testing.T) { checkTimesHold(t, setupMigratedSQLite(t)) })
	for _, server := range []struct{ name, env, driver, sessionZone string }{
		{"postgres", "TASKER_POSTGRES_DSN", "postgres", ""},
		{"postgres/session+05:30", "TASKER_POSTGRES_DSN", "postgres", "timezone=Asia/Kolkata"},
		{"mysql", "TASKER_MYSQL_DSN", "mysql", ""},
		{"mysql/session+05:30", "TASKER_MYSQL_DSN", "mysql", "time_zone=" + url.QueryEscape("'+05:30'")},
		{"mariadb", "TASKER_MARIADB_DSN", "mysql", ""},
		{"mariadb/session+05:30", "TASKER_MARIADB_DSN", "mysql", "time_zone=" + url.QueryEscape("'+05:30'")},
	} {
		dsn := os.Getenv(server.env)
		if dsn == "" {
			t.Logf("set %s to check the times against %s too", server.env, server.name)
			continue
		}
		if server.sessionZone != "" {
			separator := "?"
			if strings.Contains(dsn, "?") {
				separator = "&"
			}
			dsn += separator + server.sessionZone
		}
		t.Run(server.name, func(t *testing.T) { checkTimesHold(t, serverDriver(t, server.driver, dsn)) })
	}
}

func checkTimesHold(t *testing.T, d *Driver) {
	t.Helper()
	ctx := context.Background()
	// Two seconds ago: MySQL's TIMESTAMP keeps whole seconds, rounding, so
	// a job due this instant may be stored as due in the next second.
	due := contractJob("zone-due", tasker.StateAvailable, time.Now().Add(-2*time.Second))
	if err := d.Enqueue(ctx, due); err != nil {
		t.Fatal(err)
	}
	later := contractJob("zone-later", tasker.StateAvailable, time.Now().Add(time.Hour))
	if err := d.Enqueue(ctx, later); err != nil {
		t.Fatal(err)
	}
	claimed, err := d.Claim(ctx, "default", "zone-node", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(claimed) != 1 || claimed[0].UUID != "zone-due" {
		uuids := make([]string, len(claimed))
		for i, job := range claimed {
			uuids[i] = job.UUID
		}
		t.Fatalf("claimed %v, want only the job due now (zone-later is due in an hour)", uuids)
	}
	job := claimed[0]
	for name, at := range map[string]time.Time{"scheduled_at": job.ScheduledAt, "created_at": job.CreatedAt} {
		if gap := time.Since(at); gap < -2*time.Second || gap > time.Minute {
			t.Errorf("%s read back %v, %v from now; want the instant written", name, at, gap)
		}
	}
	if job.AttemptedAt == nil {
		t.Error("attempted_at read back NULL after a claim")
	} else if gap := time.Since(*job.AttemptedAt); gap < -2*time.Second || gap > time.Minute {
		t.Errorf("attempted_at read back %v, %v from now; want the claim's instant", *job.AttemptedAt, gap)
	}
	reaped, err := d.RequeueStale(ctx, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if reaped != 0 {
		t.Errorf("RequeueStale(1m) reaped %d jobs claimed a moment ago", reaped)
	}

	if ok, err := d.AcquireLock(ctx, "zone-lock", "node-a", time.Hour); err != nil || !ok {
		t.Fatalf("node-a's lock: %v %v", ok, err)
	}
	if ok, err := d.AcquireLock(ctx, "zone-lock", "node-b", time.Hour); err != nil || ok {
		t.Errorf("node-b took a lock node-a holds for an hour: %v %v", ok, err)
	}
	if ok, err := d.AcquireLock(ctx, "zone-spent", "node-a", -time.Minute); err != nil || !ok {
		t.Fatalf("node-a's spent lock: %v %v", ok, err)
	}
	if ok, err := d.AcquireLock(ctx, "zone-spent", "node-b", time.Hour); err != nil || !ok {
		t.Errorf("node-b was refused a lock whose time was up a minute ago: %v %v", ok, err)
	}
}

// A lock another node released between refusing this node's insert and the
// read of who holds it is not acquired, and is no error: the scheduler's
// WithoutOverlapping, racing two schedulers, failed a run with the duplicate
// key ("Error 1062 … Duplicate entry 'schedule:overlap:…'") when the holder
// released it in that window.
func TestALockReleasedDuringARefusedInsertIsNotAnError(t *testing.T) {
	d := setupMigratedSQLite(t)
	ctx := context.Background()
	if ok, err := d.AcquireLock(ctx, "raced", "node-a", time.Hour); err != nil || !ok {
		t.Fatalf("node-a: %v %v", ok, err)
	}
	lockInsertRefused = func() {
		if err := d.ReleaseLock(ctx, "raced", "node-a"); err != nil {
			t.Error(err)
		}
	}
	defer func() { lockInsertRefused = nil }()
	ok, err := d.AcquireLock(ctx, "raced", "node-b", time.Hour)
	if err != nil || ok {
		t.Fatalf("node-b, with node-a releasing in the window: %v %v; want not acquired and no error", ok, err)
	}
}
