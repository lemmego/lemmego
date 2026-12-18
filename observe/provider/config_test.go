package provider

import (
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"lemmego.org/app"
	"lemmego.org/config"
	"lemmego.org/observe"
)

func problemKeys(t *testing.T, err error) map[string]config.Problem {
	t.Helper()
	keys := map[string]config.Problem{}
	if err == nil {
		return keys
	}
	var problems config.Problems
	if !errors.As(err, &problems) {
		t.Fatalf("error = %T %v, want config.Problems", err, err)
	}
	for _, p := range problems {
		keys[p.Key] = p
	}
	return keys
}

func TestConfigFromEnvDefaults(t *testing.T) {
	env := config.MapEnv(nil)
	cfg := ConfigFromEnv(env)
	if err := env.Err(); err != nil {
		t.Fatalf("problems: %v", err)
	}
	if want := DefaultConfig(); !reflect.DeepEqual(cfg, want) {
		t.Errorf("config = %+v\nwant     %+v", cfg, want)
	}
	if cfg.Enabled || cfg.Profile != observe.ProfileDevelopment || cfg.Sample != 1 || cfg.RecordBodies != RecordBodiesAll {
		t.Errorf("defaults = %+v", cfg)
	}
	if err := cfg.Validate(); err != nil {
		t.Errorf("Validate: %v", err)
	}
}

func TestConfigFromEnvReadsEveryVariable(t *testing.T) {
	env := config.MapEnv(map[string]string{
		"OBSERVE_ENABLED":          "true",
		"OBSERVE_ROUTE_PREFIX":     "/debug",
		"OBSERVE_PROFILE":          "prod",
		"OBSERVE_SAMPLE":           "0.25",
		"OBSERVE_RETENTION":        "48",
		"OBSERVE_EXPORT_URL":       "https://collector.example.com/v1",
		"OBSERVE_EXPORT_TOKEN":     "a-token",
		"OBSERVE_RELEASE":          "abc123",
		"OBSERVE_IGNORE_PATHS":     " /readyz , /build/* ,",
		"OBSERVE_RECORD_BODIES":    "none",
		"OBSERVE_RECORD_DASHBOARD": "true",
		"OBSERVE_MAX_BODY_BYTES":   "1024",
	})
	cfg := ConfigFromEnv(env)
	if err := env.Err(); err != nil {
		t.Fatalf("problems: %v", err)
	}
	want := Config{
		Enabled: true, RoutePrefix: "/debug", Profile: observe.ProfileProduction, Sample: 0.25, Retention: 48 * time.Hour,
		Export: ExportConfig{URL: "https://collector.example.com/v1", Token: "a-token"}, Release: "abc123",
		IgnorePaths: []string{"/readyz", "/build/*"}, RecordBodies: RecordBodiesNone, RecordDashboard: true, MaxBodyBytes: 1024,
	}
	if !reflect.DeepEqual(cfg, want) {
		t.Errorf("config = %+v\nwant     %+v", cfg, want)
	}
}

// The profile is one variable rather than five: production samples a tenth
// and records a failed request's bodies only, unless somebody says
// otherwise. OBSERVE_RECORD_BODIES still reads true and false.
func TestTheProfileSetsTheDefaults(t *testing.T) {
	prod := ConfigFromEnv(config.MapEnv(map[string]string{"OBSERVE_PROFILE": "production"}))
	if prod.Sample != 0.1 || prod.RecordBodies != RecordBodiesFailed {
		t.Errorf("production = sample %v bodies %q, want 0.1 and failed", prod.Sample, prod.RecordBodies)
	}
	if got := ConfigFromEnv(config.MapEnv(map[string]string{"OBSERVE_RECORD_BODIES": "false"})).RecordBodies; got != RecordBodiesNone {
		t.Errorf("OBSERVE_RECORD_BODIES=false = %q, want none", got)
	}
	if got := ConfigFromEnv(config.MapEnv(map[string]string{"OBSERVE_PROFILE": "production", "OBSERVE_RECORD_BODIES": "true"})).RecordBodies; got != RecordBodiesAll {
		t.Errorf("OBSERVE_RECORD_BODIES=true in production = %q, want all", got)
	}
}

// A value that cannot be read used to be warned about and replaced with the
// default — an OBSERVE_ENABLED=ture that left recording off, an
// OBSERVE_PROFILE=prodution that recorded every bound parameter. Both are
// boot problems now.
func TestUnreadableValuesAreProblems(t *testing.T) {
	env := config.MapEnv(map[string]string{
		"OBSERVE_ENABLED":        "ture",
		"OBSERVE_PROFILE":        "prodution",
		"OBSERVE_SAMPLE":         "half",
		"OBSERVE_RECORD_BODIES":  "some",
		"OBSERVE_RETENTION":      "a week",
		"OBSERVE_MAX_BODY_BYTES": "64KB",
	})
	ConfigFromEnv(env)
	ps := problemKeys(t, env.Err())
	for _, key := range []string{"OBSERVE_ENABLED", "OBSERVE_PROFILE", "OBSERVE_SAMPLE", "OBSERVE_RECORD_BODIES", "OBSERVE_RETENTION", "OBSERVE_MAX_BODY_BYTES"} {
		if _, ok := ps[key]; !ok {
			t.Errorf("no problem for %s; got %v", key, ps)
		}
	}
}

func TestValidateReportsWhatObserveCannotUse(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Sample = -0.5
	cfg.RoutePrefix = "/"
	cfg.Retention = 0
	cfg.RecordBodies = "some"
	cfg.MaxBodyBytes = 0
	cfg.Export.URL = "collector.internal"
	cfg.Profile = "staging"
	ps := problemKeys(t, cfg.Validate())
	for _, key := range []string{"OBSERVE_SAMPLE", "OBSERVE_ROUTE_PREFIX", "OBSERVE_RETENTION", "OBSERVE_RECORD_BODIES", "OBSERVE_MAX_BODY_BYTES", "OBSERVE_EXPORT_URL", "OBSERVE_PROFILE"} {
		if _, ok := ps[key]; !ok {
			t.Errorf("no problem for %s; got %v", key, ps)
		}
	}
}

// The dashboard's own requests are left out unless asked for, the ignore
// list comes from the configuration, and bodies follow RecordBodies.
func TestTheConfigurationDecidesWhatTheMiddlewareLeavesOut(t *testing.T) {
	cfg := ConfigFromEnv(config.MapEnv(map[string]string{"OBSERVE_IGNORE_PATHS": "/readyz,/build/*"}))
	opts := cfg.middlewareOptions()
	for _, want := range []string{"/readyz", "/build/*", "/observe", "/observe/*"} {
		if !slices.Contains(opts.Ignore, want) {
			t.Errorf("Ignore = %q, want it to hold %q", opts.Ignore, want)
		}
	}
	if !opts.Bodies || opts.FailedBodies {
		t.Errorf("development records Bodies=%v FailedBodies=%v, want every request's", opts.Bodies, opts.FailedBodies)
	}

	cfg = Config{RoutePrefix: "debug/", RecordDashboard: true, RecordBodies: RecordBodiesFailed}
	opts = cfg.middlewareOptions()
	if len(opts.Ignore) != 0 || opts.Bodies || !opts.FailedBodies {
		t.Errorf("options = %+v, want nothing ignored with the dashboard asked for, and a failed request's bodies", opts)
	}
	cfg.RecordDashboard = false
	if opts = cfg.middlewareOptions(); !slices.Contains(opts.Ignore, "/debug/*") {
		t.Errorf("Ignore = %q, want the dashboard's own prefix", opts.Ignore)
	}
	cfg.RecordBodies = RecordBodiesNone
	if opts = cfg.middlewareOptions(); opts.Bodies || opts.FailedBodies {
		t.Errorf("RecordBodies=none still records bodies: %+v", opts)
	}
}

// defaults < env < Configure < overrides, and a hook can now turn recording
// off where OBSERVE_ENABLED turned it on — a false the old *bool needed a
// pointer to say.
func TestConfigureHookPrecedence(t *testing.T) {
	var seen bool
	p := &Provider{Configure: func(cfg *Config, _ *app.ConfigContext) {
		seen = cfg.Enabled
		cfg.Enabled = false
		cfg.IgnorePaths = []string{"/from-hook"}
	}}
	a := app.Configure(
		app.WithEnv(map[string]string{"OBSERVE_ENABLED": "true", "OBSERVE_IGNORE_PATHS": "/from-env"}),
		app.WithOverride(func(cfg *Config) { cfg.Release = "from-override" }),
	)
	a.WithProviders([]app.Provider{p})
	if err := a.Boot(); err != nil {
		t.Fatal(err)
	}
	if !seen {
		t.Error("the hook did not see OBSERVE_ENABLED=true")
	}
	cfg := app.Get[*Config](a)
	if cfg.Enabled || !reflect.DeepEqual(cfg.IgnorePaths, []string{"/from-hook"}) || cfg.Release != "from-override" {
		t.Errorf("resolved = %+v", cfg)
	}
	if p.Recorder() != nil {
		t.Error("a hook turned recording off and a recorder was installed anyway")
	}
}
