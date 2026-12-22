package queue

import (
	"context"
	"testing"
	"time"

	"lemmego.org/app"
	"lemmego.org/tasker"
	"lemmego.org/tasker/supervisor"
)

// TASKER_REQUEUE_SEC is how long a running job's lease lasts, and both halves
// of the queue have to agree on it: the workers renew a lease every third of
// it, and tasker:work's supervisor reaps a job that has gone that long without
// a renewal. The worker command ran on the supervisor's defaults instead, so
// the setting reached neither.
func TestTheWorkerRunsOnTheApplicationsLease(t *testing.T) {
	provider := &Provider{
		Configure: func(cfg *Config, _ *app.ConfigContext) {
			cfg.Driver, cfg.DriverName, cfg.DSN, cfg.TablePrefix = "sqlite", "sqlite", ":memory:", "test_lease_"
			cfg.RequeueTimeout = time.Hour
			cfg.RequeueInterval = 45 * time.Second
		},
	}
	engine := app.Configure(app.WithProviders([]app.Provider{provider}))
	if err := engine.Boot(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = engine.Shutdown(context.Background()) })

	cfg := supervisor.DefaultConfig()
	for _, opt := range provider.workOptions() {
		opt(&cfg)
	}
	if cfg.RequeueTimeout != time.Hour || cfg.RequeueInterval != 45*time.Second {
		t.Fatalf("tasker:work reaps after %s every %s; want the application's 1h every 45s", cfg.RequeueTimeout, cfg.RequeueInterval)
	}

	mgr, ok := engine.Services().Lookup[*tasker.Manager]()
	if !ok {
		t.Fatal("no manager registered")
	}
	if got := mgr.LeaseTimeout(); got != time.Hour {
		t.Fatalf("the workers renew a %s lease; want the application's 1h", got)
	}
}
