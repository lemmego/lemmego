package redisdriver

import (
	"context"
	"os"
	"testing"
	"time"

	"lemmego.org/tasker"
	"lemmego.org/tasker/drivertest"
)

// The scheduler's OnOneRunner and WithoutOverlapping take their locks in
// Redis keys: two schedulers sharing them, on miniredis and on a real Redis
// when TASKER_REDIS_ADDR is set.
func TestSchedulerLocks(t *testing.T) {
	t.Run("miniredis", func(t *testing.T) {
		drivertest.SchedulerLocks(t, func(t *testing.T) tasker.Driver {
			d, _ := testDriver(t)
			return d
		})
	})
	addr := os.Getenv("TASKER_REDIS_ADDR")
	if addr == "" {
		t.Log("set TASKER_REDIS_ADDR to run the scheduler's locks against a real Redis too")
		return
	}
	t.Run("redis", func(t *testing.T) {
		drivertest.SchedulerLocks(t, func(t *testing.T) tasker.Driver { return realDriver(t, addr) })
	})
}

// A lock is a key with the lock's TTL, so one whose holder died — an
// OnOneRunner firing's, whose key nobody asks for again — is removed by Redis
// itself when it expires, where the SQL drivers have to prune.
func TestAnExpiredLockLeavesNoKey(t *testing.T) {
	d, server := testDriver(t)
	if held, err := d.AcquireLock(context.Background(), "schedule:runner:rollup:1", "dying", time.Hour); err != nil || !held {
		t.Fatalf("held=%v err=%v", held, err)
	}
	if ttl := server.TTL("test:lock:schedule:runner:rollup:1"); ttl <= 0 || ttl > time.Hour {
		t.Fatalf("the lock's key has TTL %s, want at most the lock's hour", ttl)
	}
	server.FastForward(time.Hour + time.Second)
	if server.Exists("test:lock:schedule:runner:rollup:1") {
		t.Fatal("the expired lock's key is still there")
	}
}
