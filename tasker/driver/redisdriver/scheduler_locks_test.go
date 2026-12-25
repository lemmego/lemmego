package redisdriver

import (
	"os"
	"testing"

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
