package provider

import (
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"lemmego.org/config"
	"lemmego.org/observe"
)

// What OBSERVE_RECORD_BODIES may say: every request's bodies, none, or a
// failed request's only.
const (
	RecordBodiesAll    = "all"
	RecordBodiesNone   = "none"
	RecordBodiesFailed = "failed"
)

// Config is what observe records and where it shows it. The provider
// resolves it in the configure phase from OBSERVE_* and publishes it as
// *provider.Config.
type Config struct {
	// Enabled turns recording on: OBSERVE_ENABLED, default off. Entries hold
	// request headers, bound query parameters and SQL, so an application
	// that has not asked for this should not be keeping any of it.
	Enabled bool

	// RoutePrefix is where the dashboard mounts: OBSERVE_ROUTE_PREFIX,
	// default /observe.
	RoutePrefix string

	// Profile is a preset: OBSERVE_PROFILE, development (the default) or
	// production. Production stops recording bound parameters, records
	// statements as shapes, floors the log level at info, samples a tenth of
	// requests and records a failed request's bodies only — one variable
	// rather than five that have to be remembered together.
	Profile observe.Profile

	// Sample is the fraction of requests kept whole, between 0 and 1:
	// OBSERVE_SAMPLE, default the profile's rate (everything in development,
	// a tenth in production). A Sampler set on the provider decides instead.
	// Failures are kept whatever this says.
	Sample float64

	// Retention is how long the prune command keeps entries:
	// OBSERVE_RETENTION, in hours ("168") or as a duration; default seven
	// days.
	Retention time.Duration

	// Export ships every flushed batch to a collector over HTTP. Sinks set
	// on the provider replace it.
	Export ExportConfig

	// Release identifies the build in recorded entries — a commit, a tag, a
	// deploy id: OBSERVE_RELEASE. The one worth setting in a deployment,
	// because it is what makes "did the new build do this" answerable.
	Release string

	// IgnorePaths are paths not recorded at all, nor anything under them. A
	// path ending in "*" matches every path that starts with the rest, such
	// as "/build/*". OBSERVE_IGNORE_PATHS, comma separated.
	IgnorePaths []string

	// RecordBodies is whose JSON and form request bodies are recorded, with
	// secret keys withheld, together with what a failed request answered:
	// OBSERVE_RECORD_BODIES, all, none or failed (true and false read as all
	// and none). Default all in development and failed in production: a body
	// carries the personal data a header rarely does, and the failed ones
	// are the ones somebody reads.
	RecordBodies string

	// RecordDashboard records the dashboard's own requests:
	// OBSERVE_RECORD_DASHBOARD, default off — reading the dashboard would
	// otherwise fill it with the requests that reading it makes.
	RecordDashboard bool

	// MaxBodyBytes caps a recorded body: OBSERVE_MAX_BODY_BYTES, default
	// 64 KiB. A longer body is noted and not recorded.
	MaxBodyBytes int64
}

// ExportConfig is the collector entries are shipped to.
type ExportConfig struct {
	// URL is OBSERVE_EXPORT_URL; empty ships nothing.
	URL string
	// Token is OBSERVE_EXPORT_TOKEN, the collector's credential.
	Token string `secret:"true"`
}

// DefaultConfig is recording off, and the development profile's settings
// for when it is turned on.
func DefaultConfig() Config {
	return Config{
		RoutePrefix:  DefaultRoutePrefix,
		Profile:      observe.ProfileDevelopment,
		Sample:       observe.ProfileDevelopment.SampleRate(),
		Retention:    DefaultRetention,
		RecordBodies: RecordBodiesAll,
		MaxBodyBytes: DefaultMaxBodyBytes,
	}
}

// ConfigFromEnv reads OBSERVE_ENABLED, OBSERVE_ROUTE_PREFIX,
// OBSERVE_PROFILE, OBSERVE_SAMPLE, OBSERVE_RETENTION, OBSERVE_EXPORT_URL,
// OBSERVE_EXPORT_TOKEN, OBSERVE_RELEASE, OBSERVE_IGNORE_PATHS,
// OBSERVE_RECORD_BODIES, OBSERVE_RECORD_DASHBOARD and
// OBSERVE_MAX_BODY_BYTES, starting from DefaultConfig. The sample rate and
// the bodies recorded default to OBSERVE_PROFILE's; a Configure hook that
// changes Profile sets those too if it wants the other profile's.
func ConfigFromEnv(env *config.Env) Config {
	cfg := DefaultConfig()
	cfg.Enabled = env.Bool("OBSERVE_ENABLED", cfg.Enabled)
	cfg.RoutePrefix = env.String("OBSERVE_ROUTE_PREFIX", cfg.RoutePrefix)

	profile := env.OneOf(observe.EnvProfile, string(cfg.Profile), string(observe.ProfileDevelopment), string(observe.ProfileProduction), "prod")
	if profile == "prod" {
		profile = string(observe.ProfileProduction)
	}
	cfg.Profile = observe.Profile(profile)
	cfg.Sample = env.Float("OBSERVE_SAMPLE", cfg.Profile.SampleRate())
	cfg.Retention = env.Value("OBSERVE_RETENTION", cfg.Retention, config.Hours)

	cfg.Export.URL = env.String("OBSERVE_EXPORT_URL", cfg.Export.URL)
	cfg.Export.Token = env.String("OBSERVE_EXPORT_TOKEN", cfg.Export.Token)
	cfg.Release = env.String("OBSERVE_RELEASE", cfg.Release)
	cfg.IgnorePaths = env.List("OBSERVE_IGNORE_PATHS", cfg.IgnorePaths)

	bodies := RecordBodiesAll
	if cfg.Profile == observe.ProfileProduction {
		bodies = RecordBodiesFailed
	}
	switch bodies = env.OneOf("OBSERVE_RECORD_BODIES", bodies, RecordBodiesAll, RecordBodiesNone, RecordBodiesFailed, "true", "false"); bodies {
	case "true":
		bodies = RecordBodiesAll
	case "false":
		bodies = RecordBodiesNone
	}
	cfg.RecordBodies = bodies
	cfg.RecordDashboard = env.Bool("OBSERVE_RECORD_DASHBOARD", cfg.RecordDashboard)
	cfg.MaxBodyBytes = env.Int64("OBSERVE_MAX_BODY_BYTES", cfg.MaxBodyBytes)
	return cfg
}

// Validate reports a configuration observe would have to guess at.
func (c *Config) Validate() error {
	var problems config.Problems
	add := func(key, value, reason string) {
		problems = append(problems, config.Problem{Key: key, Value: value, Reason: reason})
	}
	if c.Profile != observe.ProfileDevelopment && c.Profile != observe.ProfileProduction {
		add(observe.EnvProfile, string(c.Profile), "not one of development, production")
	}
	if c.Sample < 0 || c.Sample > 1 {
		add("OBSERVE_SAMPLE", strconv.FormatFloat(c.Sample, 'g', -1, 64), "not a rate; use a number between 0 and 1, such as 0.1")
	}
	if prefix := c.prefix(); prefix == "/" || strings.ContainsAny(prefix, "?#") {
		add("OBSERVE_ROUTE_PREFIX", c.RoutePrefix, `must be a path below the root, such as "/observe"`)
	}
	if c.Retention <= 0 {
		add("OBSERVE_RETENTION", c.Retention.String(), "must be longer than zero")
	}
	if !slices.Contains([]string{RecordBodiesAll, RecordBodiesNone, RecordBodiesFailed}, c.RecordBodies) {
		add("OBSERVE_RECORD_BODIES", c.RecordBodies, "not one of all, none, failed")
	}
	if c.MaxBodyBytes <= 0 {
		add("OBSERVE_MAX_BODY_BYTES", strconv.FormatInt(c.MaxBodyBytes, 10), "must be more than zero")
	}
	if c.Export.URL != "" {
		if u, err := url.Parse(c.Export.URL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			add("OBSERVE_EXPORT_URL", c.Export.URL, `not an absolute http(s) URL; use, for example, "https://collector.example.com/v1/entries"`)
		}
	}
	if len(problems) == 0 {
		return nil
	}
	return problems
}

// prefix is RoutePrefix as a path with one leading slash and none trailing.
func (c *Config) prefix() string {
	if c.RoutePrefix == "" {
		return DefaultRoutePrefix
	}
	return "/" + strings.Trim(c.RoutePrefix, "/")
}

// middlewareOptions is what the request middleware leaves out and records.
func (c *Config) middlewareOptions() MiddlewareOptions {
	ignore := slices.Clone(c.IgnorePaths)
	if !c.RecordDashboard {
		ignore = append(ignore, c.prefix(), c.prefix()+"/*")
	}
	opts := MiddlewareOptions{Ignore: ignore, MaxBodyBytes: c.MaxBodyBytes}
	switch c.RecordBodies {
	case RecordBodiesAll:
		opts.Bodies = true
	case RecordBodiesFailed:
		opts.FailedBodies = true
	}
	return opts
}
