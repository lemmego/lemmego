package tasker

import (
	"context"
	"testing"
)

func TestWorkStartsAnOwnedPoolAndStopJoinsIt(t *testing.T) {
	cfg := DefaultAppConfig()
	if cfg.DefaultQueue != "default" || cfg.DefaultMaxAttempts < 1 || cfg.NodeID == "" {
		t.Fatalf("DefaultAppConfig() = %+v", cfg)
	}
	mgr := NewConfiguredManager(Config{Driver: poolTestDriver{}, DefaultQueue: "default", DefaultMaxAttempts: 2, NodeID: "coverage-worker"})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := mgr.Work(ctx, "mail", 1); err != nil {
		t.Fatalf("Work() = %v", err)
	}
	mgr.mu.RLock()
	pool := mgr.workers["mail"]
	mgr.mu.RUnlock()
	if pool == nil || pool.Queue() != "mail" {
		t.Fatalf("Work() did not retain the requested pool: %#v", pool)
	}
	cancel()
	if err := mgr.Stop(context.Background()); err != nil {
		t.Fatalf("Stop() = %v", err)
	}
}
