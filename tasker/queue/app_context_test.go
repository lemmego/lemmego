package queue

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"lemmego.org/app"
	"lemmego.org/config"
	"lemmego.org/tasker"
)

// configProbeJob reports what a running job can see of the application it
// was dispatched by: the configuration through config.FromContext, and the
// application through app.FromContext.
type configProbeJob struct {
	Want string `json:"want"`
}

type probeReport struct {
	want, seen string
	hasConfig  bool
	app        app.App
}

var probeReports = make(chan probeReport, 16)

func (j *configProbeJob) Handle(ctx context.Context) error {
	cfg, ok := config.FromContext(ctx)
	owner, _ := app.FromContext(ctx)
	probeReports <- probeReport{want: j.Want, seen: cfg.String("app.name"), hasConfig: ok, app: owner}
	return nil
}

func init() {
	tasker.RegisterJob(fmt.Sprintf("%T", &configProbeJob{}), func() tasker.Job { return &configProbeJob{} })
}

// bootQueueApp boots an application named name with a queue of its own.
func bootQueueApp(t *testing.T, name string) app.AppEngine {
	t.Helper()
	dsn := filepath.Join(t.TempDir(), "queue.db")
	provider := &Provider{Configure: func(cfg *Config, _ *app.ConfigContext) {
		cfg.Driver, cfg.DriverName, cfg.DSN = "sqlite", "sqlite", dsn
		cfg.TablePrefix = "probe_"
		cfg.Workers, cfg.DefaultQueue = map[string]int{"default": 1}, "default"
	}}
	engine := app.Configure(
		app.WithConfig(config.M{"app": config.M{"name": name}}),
		app.WithProviders([]app.Provider{provider}),
	)
	if err := engine.Boot(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = engine.Shutdown(context.Background()) })
	return engine
}

// A job runs on a context carrying the application that runs it, so it reads
// that application's configuration — and with two applications in one
// process, each one's jobs see their own.
//
// It dispatches through the package-level facade with each application's
// context, which is also the proof that the facade queues onto the context's
// application rather than whichever provider booted last: dispatched onto the
// wrong queue, a job would be run by the other application's worker and
// report the other name.
func TestEachApplicationsJobsReadThatApplicationsConfiguration(t *testing.T) {
	apps := map[string]app.AppEngine{
		"first":  bootQueueApp(t, "first"),
		"second": bootQueueApp(t, "second"),
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	for name, a := range apps {
		if _, err := Dispatch(app.ContextWithApp(ctx, a), &configProbeJob{Want: name}); err != nil {
			t.Fatalf("dispatching for %s: %v", name, err)
		}
	}
	for _, a := range apps {
		if err := app.Get[*tasker.Manager](a).Work(ctx, "default", 1); err != nil {
			t.Fatal(err)
		}
	}

	for range apps {
		select {
		case report := <-probeReports:
			if !report.hasConfig {
				t.Errorf("the %s job ran on a context without a configuration", report.want)
			}
			if report.seen != report.want {
				t.Errorf("the %s job read app.name = %q", report.want, report.seen)
			}
			if report.app != apps[report.want] {
				t.Errorf("the %s job's context carried a different application", report.want)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("a dispatched job never ran")
		}
	}
}
