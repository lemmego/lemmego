package app

import (
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"lemmego.org/config"
)

// BootTraceEnv is the environment variable that prints how long each step of
// the boot took — the configure phase, the provider order, and each
// provider's configuration and Provide — to stderr once the providers have
// started: LEMMEGO_BOOT_TRACE=1. Unset, nothing is timed.
const BootTraceEnv = "LEMMEGO_BOOT_TRACE"

// bootTrace is what LEMMEGO_BOOT_TRACE collects. Every method is called
// only when the application holds one, so an untraced boot reads no clock.
type bootTrace struct {
	begun     time.Time
	appConfig time.Duration // environment, application configuration, settings
	order     time.Duration
	rows      []traceRow // in the order the providers start
	printed   bool
}

type traceRow struct {
	name     string
	listed   int
	config   time.Duration
	provide  time.Duration
	started  bool
	failed   bool
	hasLoad  bool
	position int
}

func newBootTrace(env *config.Env) *bootTrace {
	value, ok := env.Lookup(BootTraceEnv)
	if !ok {
		return nil
	}
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "", "0", "false", "no", "off":
		return nil
	}
	return &bootTrace{begun: time.Now()}
}

func (t *bootTrace) appConfigured() { t.appConfig = time.Since(t.begun) }

func (t *bootTrace) sorted(took time.Duration, slots []providerSlot) {
	t.order = took
	t.rows = make([]traceRow, len(slots))
	for i, s := range slots {
		t.rows[i] = traceRow{name: fmt.Sprintf("%T", s.provider), listed: s.listed, position: i + 1}
	}
}

func (t *bootTrace) configured(i int, took time.Duration) {
	if i < len(t.rows) {
		t.rows[i].config = took
		t.rows[i].hasLoad = true
	}
}

func (t *bootTrace) provided(s providerSlot, took time.Duration, err error) {
	for i := range t.rows {
		if t.rows[i].listed == s.listed {
			t.rows[i].provide = took
			t.rows[i].started = true
			t.rows[i].failed = err != nil
			return
		}
	}
}

// print writes the trace once: what ran, in the order it ran, with totals.
func (t *bootTrace) print(w io.Writer) {
	if t.printed {
		return
	}
	t.printed = true
	if w == nil {
		w = os.Stderr
	}

	moved := 0
	for _, r := range t.rows {
		if r.listed != r.position {
			moved++
		}
	}
	var configure, provide time.Duration
	configure = t.appConfig + t.order

	fmt.Fprintf(w, "lemmego boot trace (%s)\n", BootTraceEnv)
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "  #\tprovider\tconfig\tprovide")
	fmt.Fprintf(tw, "   \tenvironment, app config, settings\t%s\t\n", traceDuration(t.appConfig))
	orderNote := "provider order"
	if moved > 0 {
		orderNote = fmt.Sprintf("provider order (%d moved)", moved)
	}
	fmt.Fprintf(tw, "   \t%s\t%s\t\n", orderNote, traceDuration(t.order))
	for _, r := range t.rows {
		configure += r.config
		provide += r.provide
		name := r.name
		if r.listed != r.position {
			name += fmt.Sprintf(" (listed %d)", r.listed)
		}
		cfg, prov := "-", "-"
		if r.hasLoad {
			cfg = traceDuration(r.config)
		}
		switch {
		case r.failed:
			prov = traceDuration(r.provide) + " failed"
		case r.started:
			prov = traceDuration(r.provide)
		default:
			prov = "not started"
		}
		fmt.Fprintf(tw, "%3d\t%s\t%s\t%s\n", r.position, name, cfg, prov)
	}
	_ = tw.Flush()
	fmt.Fprintf(w, "total %s: configure %s, provide %s, %d providers\n",
		traceDuration(configure+provide), traceDuration(configure), traceDuration(provide), len(t.rows))
}

// traceDuration is d to the microsecond under a millisecond and to a tenth
// of a millisecond above it.
func traceDuration(d time.Duration) string {
	if d < time.Millisecond {
		return fmt.Sprintf("%dµs", d.Microseconds())
	}
	return fmt.Sprintf("%.1fms", float64(d)/float64(time.Millisecond))
}
