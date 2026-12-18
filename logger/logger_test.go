package logger

import (
	"bytes"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"lemmego.org/app"
	"lemmego.org/config"
	"lemmego.org/log"
)

// unsetLog is every variable the provider reads, unset whatever the process
// or a .env in the repository says.
var unsetLog = map[string]string{
	EnvChannel: "", EnvLevel: "", EnvPath: "", EnvMaxSize: "", EnvMaxFiles: "", EnvDaily: "",
	EnvSource: "", EnvQuiet: "", EnvSplit: "", "APP_DEBUG": "", "APP_ENV": "",
}

// newApp builds an application over env, its RunningInConsole decided.
//
// The console flag goes through os.Args because that is where app.Configure
// reads it — len(os.Args) > 1 — and it is read once, at construction. Which
// also means a plain `go test` run is "in console": the testing package's own
// flags are arguments. Tests that care therefore say which they want rather
// than inheriting it.
func newApp(t *testing.T, env map[string]string, console bool, opts ...app.OptFunc) app.AppEngine {
	t.Helper()

	saved := os.Args
	if console {
		os.Args = []string{saved[0], "some:command"}
	} else {
		os.Args = []string{saved[0]}
	}
	t.Cleanup(func() { os.Args = saved })

	values := map[string]string{"APP_NAME": "logger-test"}
	for key, value := range unsetLog {
		values[key] = value
	}
	for key, value := range env {
		values[key] = value
	}
	return app.Configure(append([]app.OptFunc{app.WithEnv(values)}, opts...)...)
}

// resolved boots a with provider and returns the configuration it resolved.
func resolved(t *testing.T, a app.AppEngine, provider *Provider) *Config {
	t.Helper()
	keepDefaultLogger(t)
	a.WithProviders([]app.Provider{provider})
	if err := a.Boot(); err != nil {
		t.Fatalf("Boot: %v", err)
	}
	return app.Get[*Config](a)
}

// keepDefaultLogger restores the process logger, because installing one is
// the point of this package and a test that leaves it installed changes what
// every later test logs through.
func keepDefaultLogger(t *testing.T) {
	t.Helper()
	previous := slog.Default()
	t.Cleanup(func() { slog.SetDefault(previous) })
}

func channel(name string) func(*Config, *app.ConfigContext) {
	return func(cfg *Config, _ *app.ConfigContext) { cfg.Channel = name }
}

func TestProvideInstallsTheDefaultLogger(t *testing.T) {
	out := &bytes.Buffer{}
	a := newApp(t, nil, false)
	resolved(t, a, &Provider{Configure: channel(log.ChannelConsole), Console: out})

	slog.Info("hello", "shape", "round")

	if got := out.String(); !strings.Contains(got, "hello") || !strings.Contains(got, "shape=round") {
		t.Fatalf("the default logger did not reach the configured writer, got %q", got)
	}
	if _, ok := Logger(a); !ok {
		t.Fatal("the logger was not registered as a service")
	}
}

func TestProvideWritesTheConfiguredFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "logs", "app.log")
	a := newApp(t, map[string]string{EnvPath: path, EnvChannel: log.ChannelFile}, false)
	// Channel comes from the environment here, which only happens because it
	// is also named in code: a test boot discards by default, see below.
	resolved(t, a, &Provider{Configure: channel(log.ChannelFile)})

	slog.Error("the disk is on fire", "degrees", 451)

	logger, ok := Logger(a)
	if !ok {
		t.Fatal("the logger was not registered as a service")
	}
	if logger.Path() != path {
		t.Fatalf("Path() = %q, want %q", logger.Path(), path)
	}
	written, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading %s: %v", path, err)
	}
	if !strings.Contains(string(written), "the disk is on fire") {
		t.Fatalf("the record is not in the file, got %q", written)
	}
}

// TestATestBootDiscards is the one that stops a suite appending to the
// application's own log file: apptest boots the real provider list from the
// project root, so without the override every test writes there.
func TestATestBootDiscards(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.log")
	a := newApp(t, map[string]string{EnvChannel: log.ChannelStack, EnvPath: path}, false)

	if cfg := resolved(t, a, &Provider{}); cfg.Channel != log.ChannelNull {
		t.Fatalf("Channel = %q, want %q even though LOG_CHANNEL says stack", cfg.Channel, log.ChannelNull)
	}
	slog.Info("this record has nowhere to go")

	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("a test boot created %s; os.Stat says %v", path, err)
	}
}

// defaults < env < test discard < Configure < overrides.
func TestConfigureHookPrecedence(t *testing.T) {
	var seen string
	a := newApp(t, map[string]string{EnvLevel: "warn"}, false,
		app.WithOverride(func(cfg *Config) { cfg.MaxFiles = 9 }))
	provider := &Provider{Configure: func(cfg *Config, _ *app.ConfigContext) {
		seen = cfg.Level
		cfg.Channel = log.ChannelJSON
		cfg.Level = "error"
		cfg.Daily = false
	}}
	cfg := resolved(t, a, provider)

	if seen != "warn" {
		t.Errorf("the hook saw level %q, want LOG_LEVEL's", seen)
	}
	if cfg.Channel != log.ChannelJSON || cfg.Level != "error" || cfg.Daily || cfg.MaxFiles != 9 {
		t.Errorf("resolved = %+v; the hook's choices, a false among them, should win over the environment and the test discard, and the override last", cfg)
	}
}

func TestLevelFallsBackToAppDebug(t *testing.T) {
	if level := resolved(t, newApp(t, nil, false), &Provider{}).Level; level != "info" {
		t.Errorf("Level = %q, want info with APP_DEBUG unset", level)
	}
	if level := resolved(t, newApp(t, map[string]string{"APP_DEBUG": "true"}, false), &Provider{}).Level; level != "debug" {
		t.Errorf("Level = %q, want debug with APP_DEBUG=true", level)
	}
	if level := resolved(t, newApp(t, map[string]string{"APP_DEBUG": "true", EnvLevel: "warn"}, false), &Provider{}).Level; level != "warn" {
		t.Errorf("Level = %q, want LOG_LEVEL to beat APP_DEBUG", level)
	}
}

// TestConsoleModeIsQuiet covers what app.Run used to do by replacing the
// default logger, and what it no longer does: a command is quiet and keeps
// its logs on stderr, a server is neither.
func TestConsoleModeIsQuiet(t *testing.T) {
	command := resolved(t, newApp(t, nil, true), &Provider{})
	if !command.Quiet || command.SplitStreams {
		t.Errorf("a CLI command got quiet=%v split=%v, want a quiet console on stderr", command.Quiet, command.SplitStreams)
	}
	server := resolved(t, newApp(t, nil, false), &Provider{})
	if server.Quiet || !server.SplitStreams {
		t.Errorf("a web process got quiet=%v split=%v, want neither quiet nor on one stream", server.Quiet, server.SplitStreams)
	}
}

// Quiet mode raises a command's console to warn and keeps the file at full
// level, which is right for `migrate up`: an operator is reading the output
// and boot chatter buries the answer.
//
// It is wrong for a worker. `tasker:work` and `tasker:schedule` are
// long-running servers that happen to be spelled as subcommands — nobody is
// reading a console, their whole purpose is to report what they did, and on a
// container platform the file quiet mode preserves sits in an ephemeral
// filesystem nobody will ever open. LOG_QUIET is how such a process asks for
// its voice back.
func TestLogQuietOverridesTheConsoleDefault(t *testing.T) {
	for name, test := range map[string]struct {
		value   string
		console bool
		want    bool
	}{
		"a command is quiet by default":    {"", true, true},
		"a server is not":                  {"", false, false},
		"a command can ask to be heard":    {"false", true, false},
		"a server can ask to be quietened": {"true", false, true},
	} {
		t.Run(name, func(t *testing.T) {
			cfg := resolved(t, newApp(t, map[string]string{EnvQuiet: test.value}, test.console), &Provider{})
			if cfg.Quiet != test.want {
				t.Errorf("LOG_QUIET=%q with RunningInConsole=%v resolved to %v, want %v", test.value, test.console, cfg.Quiet, test.want)
			}
		})
	}
}

func TestProductionDefaultsToStackAndDevelopmentToConsole(t *testing.T) {
	// Through ConfigFromEnv rather than a boot, because a boot under a test
	// binary discards before the default is ever seen.
	if got := ConfigFromEnv(config.MapEnv(map[string]string{"APP_ENV": "production"})).Channel; got != log.ChannelStack {
		t.Errorf("production default = %q, want %q", got, log.ChannelStack)
	}
	if got := ConfigFromEnv(config.MapEnv(nil)).Channel; got != log.ChannelConsole {
		t.Errorf("development default = %q, want %q", got, log.ChannelConsole)
	}
}

func TestSourceFollowsTheEnvironment(t *testing.T) {
	if !resolved(t, newApp(t, map[string]string{"APP_ENV": "development"}, false), &Provider{}).Source {
		t.Error("development did not add source positions")
	}
	if resolved(t, newApp(t, map[string]string{"APP_ENV": "production"}, false), &Provider{}).Source {
		t.Error("production added source positions")
	}
	if !resolved(t, newApp(t, map[string]string{"APP_ENV": "production", EnvSource: "true"}, false), &Provider{}).Source {
		t.Error("LOG_SOURCE=true was ignored in production")
	}
}

// TestAnUnopenablePathFailsTheBoot is the deliberate choice: a log that
// silently goes nowhere is worse than a process that refuses to start.
func TestAnUnopenablePathFailsTheBoot(t *testing.T) {
	keepDefaultLogger(t)

	// A regular file where the log directory should be, so MkdirAll cannot
	// succeed.
	blocked := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(blocked, []byte("in the way"), 0o600); err != nil {
		t.Fatalf("writing %s: %v", blocked, err)
	}

	a := newApp(t, map[string]string{EnvPath: filepath.Join(blocked, "logs", "app.log")}, false)
	a.WithProviders([]app.Provider{&Provider{Configure: channel(log.ChannelFile)}})
	if err := a.Boot(); err == nil {
		t.Fatal("Provide accepted a path it cannot write to")
	}
}

// A blank `LOG_CHANNEL=` line in a production .env used to pick the console
// and write no file at all — the exact failure the file channel exists to
// prevent, reached through a value nobody would read as a choice. Empty is
// unset, everywhere.
func TestAnEmptyVariableMeansTheDefault(t *testing.T) {
	env := config.MapEnv(map[string]string{
		"APP_ENV": "production", EnvChannel: "", EnvLevel: "", EnvPath: "", EnvMaxSize: "", EnvMaxFiles: "", EnvDaily: "",
	})
	cfg := ConfigFromEnv(env)
	if err := env.Err(); err != nil {
		t.Fatalf("an empty variable is not a mistake: %v", err)
	}
	if cfg.Channel != log.ChannelStack || cfg.Level != "info" || cfg.Path != log.DefaultPath || cfg.MaxSize != 0 || !cfg.Daily {
		t.Errorf("config = %+v, want the production defaults", cfg)
	}
}

// A value that cannot be read used to be a warning in a log that may not
// exist yet. It is a boot problem now, against its own variable, reported
// with everything else that needs fixing.
func TestAnUnreadableVariableIsABootProblem(t *testing.T) {
	a := newApp(t, map[string]string{
		EnvLevel: "loud", EnvChannel: "syslog", EnvDaily: "yesterday", EnvMaxSize: "32MB",
	}, false)
	keepDefaultLogger(t)
	a.WithProviders([]app.Provider{&Provider{}})
	err := a.Boot()

	var problems config.Problems
	if !errors.As(err, &problems) {
		t.Fatalf("Boot() = %v, want the unreadable variables as problems", err)
	}
	named := map[string]bool{}
	for _, p := range problems {
		named[p.Key] = true
		if p.Scope != "logger" {
			t.Errorf("problem %v is labelled %q, want logger", p, p.Scope)
		}
	}
	for _, key := range []string{EnvLevel, EnvChannel, EnvDaily, EnvMaxSize} {
		if !named[key] {
			t.Errorf("no problem for %s; got %v", key, problems)
		}
	}
}
