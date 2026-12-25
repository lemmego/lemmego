package provider

import (
	"strconv"
	"strings"
	"time"

	"lemmego.org/app"
	"lemmego.org/broadcast"
	"lemmego.org/config"
)

// Bus names, for Settings.Bus.
const (
	BusMemory = "memory"
	BusRedis  = "redis"
)

// Settings is what a deployment decides about broadcasting: which origins
// may open a connection, and which bus carries events between processes.
// The provider resolves it in the configure phase and publishes it as
// *provider.Settings; the tuning only code can express — the hub's
// broadcast.Config, the transports, the channel rules — stays on Provider.
type Settings struct {
	// AllowedOrigins is the cross-origin allowlist.
	// BROADCAST_ALLOWED_ORIGINS, comma separated; default the application's
	// APP_URL.
	//
	// Never empty: a WebSocket is not subject to CORS, and an unset
	// allowlist is the difference between a private channel and a public
	// one. "*" says deliberately that any origin may connect — one greppable
	// string, which is the point.
	AllowedOrigins []string

	// Bus is memory — the in-process bus, a supported mode for a single
	// binary rather than a degraded one — or redis, for more than one
	// replica. BROADCAST_BUS, default memory. Provider.Bus and
	// Provider.BusFor override it.
	Bus string

	// Heartbeat is how often an idle stream is written to — a comment line
	// on an event stream, a ping on a WebSocket — so that a proxy does not
	// close it for being idle and a dead connection is found by the write
	// that fails. BROADCAST_HEARTBEAT, a duration with its unit, default
	// 15s: under the 60 seconds nginx and the usual load balancers allow an
	// idle response. Provider.Config.Heartbeat, set in code, wins.
	//
	// A WebSocket's ping is answered, so a peer that has gone is noticed
	// within one heartbeat. An event stream's is not: the write lands in the
	// kernel's buffer, so a client that vanished without closing is noticed
	// only when that buffer fills or TCP gives up.
	Heartbeat time.Duration

	Redis RedisSettings
}

// RedisSettings configures the redis bus.
type RedisSettings struct {
	// Addr is host:port. BROADCAST_REDIS_ADDR, falling back to the shared
	// REDIS_* connection.
	Addr string
	// Password is BROADCAST_REDIS_PASSWORD, falling back to the shared
	// REDIS_PASSWORD when BROADCAST_REDIS_ADDR is unset too.
	Password string `secret:"true"`
	// DB is BROADCAST_REDIS_DB, default 2: a database of its own, so
	// flushing the cache does not disconnect every subscriber.
	DB int
	// Prefix namespaces this application's channels, and is required with
	// the redis bus: pub/sub ignores the selected database, so two
	// applications sharing a Redis with no prefix deliver each other's
	// events. BROADCAST_REDIS_PREFIX.
	Prefix string
	// PoolSize is BROADCAST_REDIS_POOL_SIZE; zero is the bus's default.
	PoolSize int
}

// DefaultSettings is the broadcast configuration with nothing set. Its
// allowlist is empty: the provider fills it with the application's URL.
func DefaultSettings() Settings {
	return Settings{Bus: BusMemory, Heartbeat: broadcast.DefaultHeartbeat,
		Redis: RedisSettings{Addr: "localhost:6379", DB: 2}}
}

// SettingsFromEnv reads the broadcast settings from
// BROADCAST_ALLOWED_ORIGINS, BROADCAST_BUS, BROADCAST_HEARTBEAT, BROADCAST_REDIS_ADDR,
// BROADCAST_REDIS_PASSWORD, BROADCAST_REDIS_DB, BROADCAST_REDIS_PREFIX and
// BROADCAST_REDIS_POOL_SIZE, with the shared REDIS_* connection as the
// fallback address, starting from DefaultSettings.
func SettingsFromEnv(env *config.Env) Settings {
	return readEnv(env, DefaultSettings())
}

func readEnv(env *config.Env, s Settings) Settings {
	s.AllowedOrigins = env.List("BROADCAST_ALLOWED_ORIGINS", s.AllowedOrigins)
	s.Bus = env.OneOf("BROADCAST_BUS", s.Bus, BusMemory, BusRedis)
	s.Heartbeat = env.Duration("BROADCAST_HEARTBEAT", s.Heartbeat)
	if addr, ok := env.Lookup("BROADCAST_REDIS_ADDR"); ok {
		s.Redis.Addr = addr
	} else {
		shared := config.SharedRedis(env)
		s.Redis.Addr = shared.Addr()
		s.Redis.Password = shared.Password
	}
	s.Redis.Password = env.String("BROADCAST_REDIS_PASSWORD", s.Redis.Password)
	s.Redis.DB = env.Int("BROADCAST_REDIS_DB", s.Redis.DB)
	s.Redis.Prefix = env.String("BROADCAST_REDIS_PREFIX", s.Redis.Prefix)
	s.Redis.PoolSize = env.Int("BROADCAST_REDIS_POOL_SIZE", s.Redis.PoolSize)
	return s
}

// Validate reports settings the provider cannot serve with.
func (s *Settings) Validate() error {
	var problems config.Problems
	add := func(key, value, reason string) {
		problems = append(problems, config.Problem{Key: key, Value: value, Reason: reason})
	}
	if len(s.AllowedOrigins) == 0 {
		add("BROADCAST_ALLOWED_ORIGINS", "", "AllowedOrigins is required: a WebSocket is not subject to CORS, "+
			"so without an allowlist any page on the internet can open an authenticated connection with the "+
			`viewer's cookies. Name your own origins, or "*" to say deliberately that you mean any`)
	}
	switch s.Bus {
	case BusMemory:
	case BusRedis:
		if strings.TrimSpace(s.Redis.Prefix) == "" {
			add("BROADCAST_REDIS_PREFIX", "", "required with BROADCAST_BUS=redis: pub/sub ignores the selected "+
				"database, so two applications sharing one Redis with no prefix deliver each other's events")
		}
		if s.Redis.Addr == "" {
			add("BROADCAST_REDIS_ADDR", "", "required with BROADCAST_BUS=redis")
		}
	default:
		add("BROADCAST_BUS", s.Bus, "not one of memory, redis")
	}
	if s.Heartbeat < time.Second {
		add("BROADCAST_HEARTBEAT", s.Heartbeat.String(), "must be at least 1s: every connection is written to this often")
	}
	if s.Redis.DB < 0 {
		add("BROADCAST_REDIS_DB", strconv.Itoa(s.Redis.DB), "must not be negative")
	}
	if len(problems) == 0 {
		return nil
	}
	return problems
}

// LoadConfig resolves the application's *provider.Settings in the configure
// phase, the allowlist defaulting to the application's own URL.
func (p *Provider) LoadConfig(c *app.ConfigContext) {
	appURL := c.App().URL
	app.ResolveConfig(c, "broadcast", func(env *config.Env) Settings {
		defaults := DefaultSettings()
		if appURL != "" {
			defaults.AllowedOrigins = []string{appURL}
		}
		return readEnv(env, defaults)
	}, p.Configure)
}
