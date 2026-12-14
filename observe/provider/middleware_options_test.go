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
	if (&Provider{}).middlewareOptions(observe.ProfileProduction).Bodies {
		t.Error("bodies are on in production without being asked for")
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
	if opts.Bodies || len(opts.Ignore) != 0 {
		t.Errorf("fields set in code lost to the environment: %+v", opts)
	}

	t.Setenv("OBSERVE_RECORD_DASHBOARD", "")
	opts = (&Provider{RoutePrefix: "debug"}).middlewareOptions(observe.ProfileDevelopment)
	if !slices.Contains(opts.Ignore, "/debug/*") {
		t.Errorf("Ignore = %q, want the dashboard's own prefix", opts.Ignore)
	}
}
