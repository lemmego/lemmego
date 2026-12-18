package cache

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"lemmego.org/config"
)

// Config describes how to build a cache. The provider resolves it in the
// configure phase from CACHE_* and publishes it as *cache.Config.
type Config struct {
	// Driver selects the store: memory, file, redis or null (or any driver
	// registered with Register). CACHE_DRIVER, default file. "array",
	// Laravel's name for an in-process cache, is read as memory.
	Driver string

	// Prefix namespaces every key. It also bounds what Flush removes, which is
	// why a store sharing its backing with other data insists on one.
	// CACHE_PREFIX, default "lemmego_cache:".
	Prefix string

	// DefaultTTL is used where a caller does not give one. CACHE_TTL, in
	// seconds ("3600") or as a duration ("1h"); default one hour.
	DefaultTTL time.Duration

	// Codec selects the encoding: json or gob. CACHE_CODEC, default json.
	Codec string

	// Events enables bridging cache events onto the application's emitter.
	// Off by default: dispatching is synchronous, so a listener runs on the
	// goroutine that read the cache. CACHE_EVENTS.
	Events bool

	// Lenient degrades to the null store when the configured backend cannot be
	// reached, rather than failing the boot. The cache then misses on every
	// read, which is slow but serving. CACHE_LENIENT.
	Lenient bool

	File  FileConfig
	Redis RedisConfig
}

// FileConfig configures the file driver.
type FileConfig struct {
	// Path is the directory the file store keeps its entries in.
	// CACHE_FILE_PATH, default storage/framework/cache.
	Path string
}

// RedisConfig configures the redis driver.
type RedisConfig struct {
	// Addr is host:port. CACHE_REDIS_ADDR, falling back to the shared
	// REDIS_* connection (localhost:6379 when that says nothing either).
	Addr string
	// Password is CACHE_REDIS_PASSWORD, falling back to the shared
	// REDIS_PASSWORD when CACHE_REDIS_ADDR is unset too.
	Password string `secret:"true"`
	// DB is CACHE_REDIS_DB, default 1 — not the shared REDIS_DB, so the
	// cache keeps out of the database the session and the queue use.
	DB int
	// PoolSize is CACHE_REDIS_POOL_SIZE; zero leaves the client's default.
	PoolSize int

	// AllowFlushDB lets Flush empty the whole database instead of scanning for
	// the prefix. Only safe when the database holds nothing but this cache.
	// CACHE_REDIS_ALLOW_FLUSHDB.
	AllowFlushDB bool
}

// MemoryGCInterval is how often the memory driver sweeps expired entries.
const MemoryGCInterval = time.Minute

// DefaultConfig returns the configuration used when nothing overrides it.
//
// The driver is file rather than memory on purpose: the CLI and the server are
// separate processes, so a memory cache would make `cache:clear` a silent
// no-op and leave the two with different views of the same data.
func DefaultConfig() Config {
	return Config{
		Driver:     "file",
		Prefix:     "lemmego_cache:",
		DefaultTTL: time.Hour,
		Codec:      "json",
		File:       FileConfig{Path: "storage/framework/cache"},
		Redis:      RedisConfig{Addr: "localhost:6379", DB: 1},
	}
}

// ConfigFromEnv reads the cache configuration from CACHE_DRIVER,
// CACHE_PREFIX, CACHE_TTL (seconds), CACHE_CODEC, CACHE_EVENTS,
// CACHE_LENIENT, CACHE_FILE_PATH, CACHE_REDIS_ADDR, CACHE_REDIS_PASSWORD,
// CACHE_REDIS_DB, CACHE_REDIS_POOL_SIZE and CACHE_REDIS_ALLOW_FLUSHDB,
// starting from DefaultConfig.
//
// An application usually has one Redis, so with CACHE_REDIS_ADDR unset the
// cache uses the shared REDIS_* connection's address and password
// (config.SharedRedis); CACHE_REDIS_ADDR points the cache somewhere else.
func ConfigFromEnv(env *config.Env) Config {
	cfg := DefaultConfig()
	cfg.Driver = normalizeDriver(env.String("CACHE_DRIVER", cfg.Driver))
	cfg.Prefix = env.String("CACHE_PREFIX", cfg.Prefix)
	cfg.DefaultTTL = env.Value("CACHE_TTL", cfg.DefaultTTL, config.Seconds)
	cfg.Codec = env.OneOf("CACHE_CODEC", cfg.Codec, "json", "gob")
	cfg.Events = env.Bool("CACHE_EVENTS", cfg.Events)
	cfg.Lenient = env.Bool("CACHE_LENIENT", cfg.Lenient)
	cfg.File.Path = env.String("CACHE_FILE_PATH", cfg.File.Path)

	if addr, ok := env.Lookup("CACHE_REDIS_ADDR"); ok {
		cfg.Redis.Addr = addr
	} else {
		shared := config.SharedRedis(env)
		cfg.Redis.Addr = shared.Addr()
		cfg.Redis.Password = shared.Password
	}
	cfg.Redis.Password = env.String("CACHE_REDIS_PASSWORD", cfg.Redis.Password)
	cfg.Redis.DB = env.Int("CACHE_REDIS_DB", cfg.Redis.DB)
	cfg.Redis.PoolSize = env.Int("CACHE_REDIS_POOL_SIZE", cfg.Redis.PoolSize)
	cfg.Redis.AllowFlushDB = env.Bool("CACHE_REDIS_ALLOW_FLUSHDB", cfg.Redis.AllowFlushDB)
	return cfg
}

// Validate reports a cache configuration Build would refuse — a driver
// nobody registered, an unknown codec — and settings no store can use, so
// they fail the boot with the rest of the configuration.
func (c *Config) Validate() error {
	var problems config.Problems
	add := func(key, value, reason string) {
		problems = append(problems, config.Problem{Key: key, Value: value, Reason: reason})
	}
	if driver := normalizeDriver(c.Driver); driver == "" {
		add("CACHE_DRIVER", "", "the cache needs a driver")
	} else if _, ok := lookupDriver(driver); !ok {
		add("CACHE_DRIVER", c.Driver, fmt.Sprintf(
			"no driver is registered under that name (registered: %s); import lemmego.org/cache/drivers to register the built-in stores",
			strings.Join(SupportedDrivers(), ", ")))
	}
	if c.Prefix == "" {
		add("CACHE_PREFIX", "", "the cache needs a key prefix; it is what bounds a flush")
	}
	if c.DefaultTTL <= 0 {
		add("CACHE_TTL", c.DefaultTTL.String(), "must be longer than zero")
	}
	if _, ok := codecFor(c.Codec); !ok {
		add("CACHE_CODEC", c.Codec, "not one of json, gob")
	}
	if c.Redis.DB < 0 {
		add("CACHE_REDIS_DB", strconv.Itoa(c.Redis.DB), "must not be negative")
	}
	if c.Redis.PoolSize < 0 {
		add("CACHE_REDIS_POOL_SIZE", strconv.Itoa(c.Redis.PoolSize), "must not be negative")
	}
	if len(problems) == 0 {
		return nil
	}
	return problems
}

func normalizeDriver(driver string) string {
	driver = strings.ToLower(strings.TrimSpace(driver))
	if driver == "array" {
		// Laravel's name for an in-process cache.
		return "memory"
	}
	return driver
}

// normalizeAndValidate fills in blanks and rejects what cannot work, for a
// Config handed to Build directly rather than resolved by the provider.
func (c *Config) normalizeAndValidate() error {
	defaults := DefaultConfig()
	c.Driver = normalizeDriver(c.Driver)
	if c.Driver == "" {
		c.Driver = defaults.Driver
	}
	if c.Prefix == "" {
		c.Prefix = defaults.Prefix
	}
	if c.DefaultTTL <= 0 {
		c.DefaultTTL = defaults.DefaultTTL
	}
	if _, ok := codecFor(c.Codec); !ok {
		return fmt.Errorf("cache: unsupported codec %q (supported: json, gob)", c.Codec)
	}

	// Driver-specific blanks. An unknown driver is not rejected here: Build
	// reports it against the set actually registered, which is the set that
	// matters.
	if c.File.Path == "" {
		c.File.Path = defaults.File.Path
	}
	if c.Redis.Addr == "" {
		c.Redis.Addr = defaults.Redis.Addr
	}
	return nil
}
