package provider

import (
	"slices"
	"testing"

	"lemmego.org/observe"
)

// The dashboard's own requests are left out unless asked for, the ignore
// list comes from the field or the environment, and bodies follow the
// profile unless told otherwise.
func TestTheProviderResolvesWhatTheMiddlewareLeavesOut(t *testing.T) {
	t.Setenv("OBSERVE_RECORD_DASHBOARD", "")
	t.Setenv("OBSERVE_IGNORE_PATHS", " /readyz , /build/* ,")
	t.Setenv("OBSERVE_RECORD_BODIES", "")

	opts := (&Provider{}).middlewareOptions(observe.ProfileDevelopment)
	for _, want := range []string{"/readyz", "/build/*", "/observe", "/observe/*"} {
		if !slices.Contains(opts.Ignore, want) {
			t.Errorf("Ignore = %q, want it to hold %q", opts.Ignore, want)
		}
	}
	if !opts.Bodies {
		t.Error("bodies are off in development, want on")
	}
	if production := (&Provider{}).middlewareOptions(observe.ProfileProduction); production.Bodies || !production.FailedBodies {
		t.Errorf("production records Bodies=%v FailedBodies=%v, want a failed request's bodies only",
			production.Bodies, production.FailedBodies)
	}
	t.Setenv("OBSERVE_RECORD_BODIES", "failed")
	if dev := (&Provider{}).middlewareOptions(observe.ProfileDevelopment); dev.Bodies || !dev.FailedBodies {
		t.Errorf("OBSERVE_RECORD_BODIES=failed gave Bodies=%v FailedBodies=%v", dev.Bodies, dev.FailedBodies)
	}
	t.Setenv("OBSERVE_RECORD_BODIES", "false")
	if prod := (&Provider{}).middlewareOptions(observe.ProfileProduction); prod.Bodies || prod.FailedBodies {
		t.Errorf("OBSERVE_RECORD_BODIES=false still records bodies: %+v", prod)
	}

	t.Setenv("OBSERVE_RECORD_DASHBOARD", "true")
	t.Setenv("OBSERVE_RECORD_BODIES", "true")
	opts = (&Provider{RoutePrefix: "debug"}).middlewareOptions(observe.ProfileProduction)
	if slices.Contains(opts.Ignore, "/debug/*") || slices.Contains(opts.Ignore, "/observe/*") {
		t.Errorf("Ignore = %q with the dashboard asked for", opts.Ignore)
	}
	if !opts.Bodies {
		t.Error("OBSERVE_RECORD_BODIES=true did not turn bodies on in production")
	}

	off, none := false, []string{}
	opts = (&Provider{RecordBodies: &off, IgnorePaths: none, RoutePrefix: "debug"}).middlewareOptions(observe.ProfileDevelopment)
	if opts.Bodies || opts.FailedBodies || len(opts.Ignore) != 0 {
		t.Errorf("fields set in code lost to the environment: %+v", opts)
	}

	t.Setenv("OBSERVE_RECORD_DASHBOARD", "")
	opts = (&Provider{RoutePrefix: "debug"}).middlewareOptions(observe.ProfileDevelopment)
	if !slices.Contains(opts.Ignore, "/debug/*") {
		t.Errorf("Ignore = %q, want the dashboard's own prefix", opts.Ignore)
	}
}
