package tasker

import (
	"context"
	"time"
)

type Config struct {
	Driver             Driver
	DefaultQueue       QueueName
	DefaultMaxAttempts int
	NodeID             NodeID
	// LeaseTimeout is how long a claimed job stays its worker's without a
	// heartbeat; see ManagerConfig.LeaseTimeout. Zero means
	// DefaultLeaseTimeout.
	LeaseTimeout time.Duration
	// BaseContext, when set, derives every job's context. See
	// WithBaseContext.
	BaseContext func(context.Context) context.Context
}

func DefaultAppConfig() Config {
	cfg := DefaultConfig()
	return Config{
		DefaultQueue:       cfg.DefaultQueue,
		DefaultMaxAttempts: cfg.DefaultMaxAttempts,
		NodeID:             cfg.NodeID,
		LeaseTimeout:       cfg.LeaseTimeout,
	}
}

func NewConfiguredManager(cfg Config) *Manager {
	return NewManager(
		WithDriver(cfg.Driver),
		WithDefaultQueue(cfg.DefaultQueue),
		WithMaxAttempts(cfg.DefaultMaxAttempts),
		WithNodeID(cfg.NodeID),
		WithBaseContext(cfg.BaseContext),
		WithLeaseTimeout(cfg.LeaseTimeout),
	)
}
