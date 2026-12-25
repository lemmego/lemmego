// Package logger wires lemmego.org/log into an application's
// lifecycle.
//
// It is one provider and two helpers. Everything about formatting, rotation,
// channels and terminal detection lives in lemmego/log, which depends on
// nothing but the standard library; this package is the part that has to know
// what an application is — where configuration comes from, when providers
// run, and whether the process is a web server or a CLI command.
//
//	func LoadProviders() []app.Provider {
//	    return []app.Provider{
//	        &logger.Provider{},
//	        // everything else
//	    }
//	}
//
// LOG_* resolve as *logger.Config in the configure phase. After that, slog
// is the API. There is no logger.Info, so a package that
// logs can import log/slog and nothing else — which keeps it usable outside
// an application too.
package logger

import (
	"errors"
	"flag"
	"io"
	"log/slog"
	"strconv"

	"lemmego.org/app"
	"lemmego.org/config"
	"lemmego.org/log"
)

// Environment variables this provider reads.
const (
	EnvChannel  = "LOG_CHANNEL"
	EnvLevel    = "LOG_LEVEL"
	EnvPath     = "LOG_FILE"
	EnvMaxSize  = "LOG_MAX_SIZE"
	EnvMaxFiles = "LOG_MAX_FILES"
	EnvDaily    = "LOG_DAILY"
	EnvSource   = "LOG_SOURCE"
	EnvQuiet    = "LOG_QUIET"
	EnvSplit    = "LOG_SPLIT_STREAMS"
)

// Config is the part of log.Options the environment decides. The provider
// resolves it in the configure phase from LOG_* and publishes it as
// *logger.Config.
type Config struct {
	// Channel is LOG_CHANNEL: console, file, json, stack or null. Default
	// console, and stack in production. A test binary discards (null)
	// whatever LOG_CHANNEL says; a Configure hook can still choose.
	Channel string
	// Level is LOG_LEVEL: debug, info, warn or error. Default info, or
	// debug when APP_DEBUG is on.
	Level string
	// Path is the file for the file and stack channels: LOG_FILE, default
	// log.DefaultPath.
	Path string
	// MaxSize (bytes), MaxFiles and Daily configure rotation: LOG_MAX_SIZE
	// and LOG_MAX_FILES (0, lemmego/log's defaults) and LOG_DAILY (true).
	MaxSize  int64
	MaxFiles int
	Daily    bool
	// Source adds file:line to each record: LOG_SOURCE, default on outside
	// production.
	Source bool
	// Quiet raises the console to warn and leaves the file alone: LOG_QUIET,
	// default on for a CLI command. A worker or a scheduler is a
	// long-running server spelled as a subcommand, and LOG_QUIET=false is how
	// it asks for its voice back.
	Quiet bool
	// SplitStreams sends warn and above to stderr and the rest to stdout:
	// LOG_SPLIT_STREAMS, default on for a server and off for a command.
	SplitStreams bool
}

// Defaults is the configuration an application gets with no LOG_* set.
// Whether it runs in production decides the channel and source positions,
// APP_DEBUG the level, and whether it runs a command rather than serving
// HTTP decides quiet mode and the split of the console between stdout and
// stderr.
//
// Not file in production: a container platform collects stdio, and a
// deployment whose only log is a file inside an ephemeral filesystem has a
// log nobody will read. Stack, both, is the answer that works in both places.
func Defaults(production, debug, console bool) Config {
	cfg := Config{
		Channel:      log.ChannelConsole,
		Level:        "info",
		Path:         log.DefaultPath,
		Daily:        true,
		Source:       !production,
		Quiet:        console,
		SplitStreams: !console,
	}
	if production {
		cfg.Channel = log.ChannelStack
	}
	if debug {
		cfg.Level = "debug"
	}
	return cfg
}

// DefaultConfig is Defaults for a web process outside production.
func DefaultConfig() Config { return Defaults(false, false, false) }

// ConfigFromEnv reads LOG_CHANNEL, LOG_LEVEL, LOG_FILE, LOG_MAX_SIZE,
// LOG_MAX_FILES, LOG_DAILY, LOG_SOURCE, LOG_QUIET and LOG_SPLIT_STREAMS over
// the Defaults for APP_ENV and APP_DEBUG, as a web process. The provider
// reads the same variables over the defaults for the application's own
// configuration and the way it was started.
func ConfigFromEnv(env *config.Env) Config {
	return readEnv(env, Defaults(env.String("APP_ENV", "") == "production", env.Bool("APP_DEBUG", false), false))
}

// readEnv reads LOG_* over defaults. An empty variable is unset, so a stray
// `LOG_CHANNEL=` in a production .env keeps the stack channel and its file
// rather than choosing the console; a value that cannot be read is a boot
// problem rather than a warning nobody sees.
func readEnv(env *config.Env, cfg Config) Config {
	cfg.Channel = env.OneOf(EnvChannel, cfg.Channel, log.ChannelConsole, log.ChannelFile, log.ChannelJSON, log.ChannelStack, log.ChannelNull)
	cfg.Level = env.Value(EnvLevel, cfg.Level, func(s string) (string, error) {
		if _, ok := log.Level(s); !ok {
			return "", errors.New("not a level; use debug, info, warn or error")
		}
		return s, nil
	})
	cfg.Path = env.String(EnvPath, cfg.Path)
	cfg.MaxSize = env.Int64(EnvMaxSize, cfg.MaxSize)
	cfg.MaxFiles = env.Int(EnvMaxFiles, cfg.MaxFiles)
	cfg.Daily = env.Bool(EnvDaily, cfg.Daily)
	cfg.Source = env.Bool(EnvSource, cfg.Source)
	cfg.Quiet = env.Bool(EnvQuiet, cfg.Quiet)
	cfg.SplitStreams = env.Bool(EnvSplit, cfg.SplitStreams)
	return cfg
}

// Validate reports a configuration lemmego/log would have to guess at.
func (c *Config) Validate() error {
	var problems config.Problems
	add := func(key, value, reason string) {
		problems = append(problems, config.Problem{Key: key, Value: value, Reason: reason})
	}
	switch c.Channel {
	case log.ChannelConsole, log.ChannelFile, log.ChannelJSON, log.ChannelStack, log.ChannelNull:
	default:
		add(EnvChannel, c.Channel, "not one of console, file, json, stack, null")
	}
	if _, ok := log.Level(c.Level); !ok {
		add(EnvLevel, c.Level, "not a level; use debug, info, warn or error")
	}
	if c.Path == "" && (c.Channel == log.ChannelFile || c.Channel == log.ChannelStack) {
		add(EnvPath, "", "the "+c.Channel+" channel needs a file")
	}
	if c.MaxSize < 0 {
		add(EnvMaxSize, strconv.FormatInt(c.MaxSize, 10), "must not be negative")
	}
	if c.MaxFiles < 0 {
		add(EnvMaxFiles, strconv.Itoa(c.MaxFiles), "must not be negative")
	}
	if len(problems) == 0 {
		return nil
	}
	return problems
}

// Provider configures slog from the environment and installs it as the
// process default.
//
// **Register it first.** Every other provider logs while it boots, and a
// record emitted before this one runs goes to whatever slog's default was —
// the runtime's plain text handler, which is not the file, not the format and
// not the level the application asked for. Nothing breaks if it is further
// down the list; the boot records just go somewhere else, which is confusing
// in exactly the situation you are reading logs to understand.
//
// It is the single owner of slog.SetDefault, so there is one answer to which
// logger is installed.
type Provider struct {
	// Configure changes the logging configuration after it is read from
	// LOG_* and before it is validated — to fix something in code:
	//
	//	&logger.Provider{Configure: func(cfg *logger.Config, c *app.ConfigContext) {
	//	    cfg.Channel = log.ChannelJSON
	//	}}
	//
	// The result is published as *logger.Config.
	Configure func(cfg *Config, c *app.ConfigContext)

	// What the environment cannot say, passed to log.New as they are: where
	// the console writes (default os.Stderr), whether it is coloured (nil
	// detects a terminal), and handlers that receive every record beside the
	// channel's own — observeslog.Handler(), say.
	Console io.Writer
	Colour  *bool
	Extra   []slog.Handler
}

// LoadConfig resolves the application's *logger.Config in the configure
// phase, over the defaults for its APP_ENV, its APP_DEBUG and whether it is
// running a command.
//
// A test boot writes nowhere: apptest boots the real provider list from the
// project root, so without this every test appends to the application's own
// log file. The discard overrides LOG_CHANNEL rather than defaulting under it,
// and a Configure hook — a test that asserts on logging — still chooses.
// Detected from the test binary's own flags rather than from APP_ENV, which
// under a test is whatever .env says.
func (p *Provider) LoadConfig(c *app.ConfigContext) {
	appCfg := c.App()
	cfg := app.ResolveConfig(c, "logger", func(env *config.Env) Config {
		cfg := readEnv(env, Defaults(appCfg.InProduction(), appCfg.Debug, c.Console()))
		if runningUnderTest() {
			cfg.Channel = log.ChannelNull
		}
		return cfg
	}, p.Configure)
	cfg.Path = appCfg.Path(cfg.Path)
}

// Provide builds the logger and installs it.
func (p *Provider) Provide(a *app.ProviderContext) error {
	cfg, err := app.RequireConfig[Config](a, "logger")
	if err != nil {
		return err
	}
	opts := p.options(cfg)

	logger, err := log.New(opts)
	if err != nil {
		// A file that cannot be opened fails the boot. A log that silently
		// goes nowhere is the failure lemmego/log exists to prevent, and a
		// deployment is better off refusing to start than running
		// unobserved.
		return err
	}

	if err := a.Register(logger); err != nil {
		return errors.Join(err, logger.Close())
	}
	// Not for an application that shares its process (apptest): slog's
	// default is one per process, and every parallel test replacing it would
	// leave each test's records going to whichever booted last. Such an
	// application's logger is in its container. See app.WithSharedProcess.
	if !app.SharesProcess(a) {
		log.SetDefault(logger)
	}

	// Said once, because "where is the log file" is the first question
	// anybody has and the answer is otherwise in configuration they have to
	// go and find.
	if path := logger.Path(); path != "" {
		slog.Info("log: writing to file", "path", path, "channel", opts.Channel)
	}

	return nil
}

// options is cfg and the provider's own fields as log.Options.
func (p *Provider) options(cfg *Config) log.Options {
	return log.Options{
		Channel:      cfg.Channel,
		Level:        cfg.Level,
		Path:         cfg.Path,
		MaxSize:      cfg.MaxSize,
		MaxFiles:     cfg.MaxFiles,
		Daily:        cfg.Daily,
		Source:       cfg.Source,
		Quiet:        cfg.Quiet,
		SplitStreams: cfg.SplitStreams,
		Console:      p.Console,
		Colour:       p.Colour,
		Extra:        p.Extra,
	}
}

// Not a ShutdownProvider, for two reasons.
//
// Closing the file at shutdown looks tidy and is worse twice over. Nothing is
// buffered — the rotator and the console handler each write a whole record
// straight to the file descriptor, which is what makes a record atomic
// against another process appending to the same file — so there is nothing a
// Close would flush. And providers shut down in registration order, so the
// logger registered first would close first and every remaining shutdown
// record would fall back to stderr with a warning attached. The process is
// exiting; the kernel closes the descriptor.

// runningUnderTest reports whether this is a `go test` binary.
//
// The test.v flag is registered by the testing package's main, so its
// presence is the signal. testing.Testing() answers the same question more
// directly, but importing testing into production code registers its whole
// flag set on the application's command line.
func runningUnderTest() bool { return flag.Lookup("test.v") != nil }

// Logger returns the application's logger, for a caller that needs the file
// path or has to close it.
//
// Ordinary logging does not go through this. Use log/slog: the default logger
// is this one.
func Logger(a app.App) (*log.Logger, bool) { return app.Lookup[*log.Logger](a) }

// Provides declares the logger this provider registers.
func (p *Provider) Provides() []app.Key {
	return []app.Key{app.KeyOf[*log.Logger]()}
}
