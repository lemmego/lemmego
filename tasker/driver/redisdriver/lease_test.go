package redisdriver

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/go-redis/redis/v8"

	"lemmego.org/tasker"
	"lemmego.org/tasker/drivertest"
)

// The conformance suite on miniredis, and on a real Redis when
// TASKER_REDIS_ADDR names one: the scripts run against real cjson only
// there, and miniredis has hidden a cjson difference before.
func TestLeases(t *testing.T) {
	t.Run("miniredis", func(t *testing.T) {
		drivertest.Leases(t, 0, func(t *testing.T) tasker.LeaseDriver {
			d, _ := testDriver(t)
			return d
		})
	})
	addr := os.Getenv("TASKER_REDIS_ADDR")
	if addr == "" {
		t.Log("set TASKER_REDIS_ADDR to run the lease suite against a real Redis too")
		return
	}
	t.Run("redis", func(t *testing.T) {
		drivertest.Leases(t, 0, func(t *testing.T) tasker.LeaseDriver { return realDriver(t, addr) })
	})
}

func realDriver(t *testing.T, addr string) *Driver {
	t.Helper()
	prefix := fmt.Sprintf("tasker-lease-test-%d:", time.Now().UnixNano())
	d, err := NewDriver(Config{Addr: addr, DB: 15, KeyPrefix: prefix})
	if err != nil {
		t.Fatal(err)
	}
	client := redis.NewClient(&redis.Options{Addr: addr, DB: 15})
	t.Cleanup(func() {
		ctx := context.Background()
		if keys, err := client.Keys(ctx, prefix+"*").Result(); err == nil && len(keys) > 0 {
			_ = client.Del(ctx, keys...).Err()
		}
		_ = client.Close()
		_ = d.Close()
	})
	return d
}

// A renewal moves the job's score in the running set, because that score is
// what a reaper reads — this version's, and the one before it, which only
// knew the claim time. So during a rolling deploy a reaper still on the old
// version leaves a job alone for as long as its new worker renews it.
func TestARenewalMovesTheScoreEveryReaperReads(t *testing.T) {
	d, server := testDriver(t)
	ctx := context.Background()
	job := testJob("scored", time.Now().Add(-time.Second))
	if err := d.Enqueue(ctx, job); err != nil {
		t.Fatal(err)
	}
	claimed, err := d.Claim(ctx, "default", "node", 1)
	if err != nil || len(claimed) != 1 {
		t.Fatalf("claim: %v %v", claimed, err)
	}
	member := fmt.Sprint(uint64(job.ID))
	before, err := server.ZScore("test:job:running", member)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(5 * time.Millisecond)
	if err := d.RenewLease(ctx, tasker.LeaseOf(claimed[0])); err != nil {
		t.Fatal(err)
	}
	after, err := server.ZScore("test:job:running", member)
	if err != nil {
		t.Fatal(err)
	}
	if after <= before {
		t.Fatalf("running-set score %v did not move past the claim's %v", after, before)
	}
	renewed, err := d.GetByID(ctx, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if renewed.AttemptedAt == nil || !renewed.AttemptedAt.After(*claimed[0].AttemptedAt) {
		t.Fatalf("attempted_at %v did not move past the claim's %v", renewed.AttemptedAt, claimed[0].AttemptedAt)
	}
}
