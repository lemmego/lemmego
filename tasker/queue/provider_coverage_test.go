package queue

import (
	"context"
	"testing"

	"lemmego.org/app"
	"lemmego.org/tasker"
)

func TestProviderBootsOwnSQLiteDriverAndShutdownIsIdempotent(t *testing.T) {
	provider := &Provider{Configure: func(cfg *Config, _ *app.ConfigContext) {
		cfg.Driver, cfg.DriverName, cfg.DSN = "sqlite", "sqlite", ":memory:"
		cfg.TablePrefix, cfg.RoutePrefix = "test_tasker_", "/jobs"
		cfg.Workers, cfg.DefaultQueue = map[string]int{"default": 1}, "default"
	}}
	engine := app.Configure(app.WithProviders([]app.Provider{provider}))
	if err := engine.Boot(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = engine.Shutdown(context.Background()) })

	manager, ok := engine.Services().Lookup[*tasker.Manager]()
	if !ok || manager == nil {
		t.Fatal("provider did not register the task manager")
	}
	if provider.manager != manager || provider.driver == nil || provider.resolved == nil {
		t.Fatalf("provider runtime fields were not resolved: manager=%p driver=%T config=%#v", provider.manager, provider.driver, provider.resolved)
	}
	if provider.supervisor != nil {
		t.Fatal("console-mode provider unexpectedly registered a worker supervisor")
	}
	if err := provider.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := provider.Shutdown(context.Background()); err != nil {
		t.Fatalf("second shutdown returned %v", err)
	}
	if tasker.Global() == manager {
		t.Fatal("shutdown left the provider's manager installed as the global manager")
	}
}

type facadeQueueJob struct {
	Value string `json:"value"`
}

func (*facadeQueueJob) Handle(context.Context) error { return nil }

func init() { Register[*facadeQueueJob]() }

func TestFacadeDispatchesQueriesAndCancelsJobs(t *testing.T) {
	provider := &Provider{Configure: func(cfg *Config, _ *app.ConfigContext) {
		cfg.Driver, cfg.DriverName, cfg.DSN = "sqlite", "sqlite", ":memory:"
		cfg.TablePrefix, cfg.DefaultQueue = "facade_tasker_", "default"
	}}
	engine := app.Configure(app.WithProviders([]app.Provider{provider}))
	if err := engine.Boot(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = engine.Shutdown(context.Background()) })

	ctx := context.Background()
	one, err := Dispatch(ctx, &facadeQueueJob{Value: "one"})
	if err != nil || one == nil {
		t.Fatalf("Dispatch() = %#v, %v", one, err)
	}
	if found, err := GetJob(ctx, one.ID); err != nil || found == nil || found.ID != one.ID {
		t.Fatalf("GetJob() = %#v, %v", found, err)
	}
	cancelled, err := Cancel(ctx, one.ID)
	if err != nil || cancelled == nil || cancelled.State != tasker.StateCancelled {
		t.Fatalf("Cancel() = %#v, %v", cancelled, err)
	}
	batch, err := DispatchBatch(ctx, []tasker.Job{&facadeQueueJob{Value: "two"}, &facadeQueueJob{Value: "three"}})
	if err != nil || len(batch) != 2 {
		t.Fatalf("DispatchBatch() = %#v, %v", batch, err)
	}
	chain, err := Chain(ctx, []tasker.Job{&facadeQueueJob{Value: "four"}, &facadeQueueJob{Value: "five"}})
	if err != nil || len(chain) != 2 || chain[1].Metadata["parent_id"] != chain[0].UUID {
		t.Fatalf("Chain() = %#v, %v", chain, err)
	}
}
