package cache_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"lemmego.org/app"
	"lemmego.org/cache"
	_ "lemmego.org/cache/drivers"
	"lemmego.org/config"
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

// The scaffold default is file, not memory: the CLI and the server are
// separate processes, so a memory cache would make cache:clear a silent no-op.
func TestConfigFromEnvDefaults(t *testing.T) {
	env := config.MapEnv(nil)
	cfg := cache.ConfigFromEnv(env)
	if ps := problemKeys(t, env.Err()); len(ps) != 0 {
		t.Fatalf("problems: %v", ps)
	}
	want := cache.DefaultConfig()
	if cfg != want {
		t.Errorf("config = %+v\nwant     %+v", cfg, want)
	}
	if cfg.Driver != "file" || cfg.DefaultTTL != time.Hour || cfg.Redis.Addr != "localhost:6379" || cfg.Redis.DB != 1 {
		t.Errorf("defaults = %+v", cfg)
	}
	if err := cfg.Validate(); err != nil {
		t.Errorf("Validate: %v", err)
	}
}

// Each variable reaches its field, CACHE_TTL as seconds and "array" as
// memory.
func TestConfigFromEnvReadsEveryVariable(t *testing.T) {
	env := config.MapEnv(map[string]string{
		"CACHE_DRIVER":              "array",
		"CACHE_PREFIX":              "acme:",
		"CACHE_TTL":                 "120",
		"CACHE_CODEC":               "GOB",
		"CACHE_EVENTS":              "true",
		"CACHE_LENIENT":             "yes",
		"CACHE_FILE_PATH":           "/var/cache/acme",
		"CACHE_REDIS_ADDR":          "cache.internal:6390",
		"CACHE_REDIS_PASSWORD":      "hunter2",
		"CACHE_REDIS_DB":            "4",
		"CACHE_REDIS_POOL_SIZE":     "20",
		"CACHE_REDIS_ALLOW_FLUSHDB": "true",
		"REDIS_HOST":                "shared.internal",
	})
	cfg := cache.ConfigFromEnv(env)
	if ps := problemKeys(t, env.Err()); len(ps) != 0 {
		t.Fatalf("problems: %v", ps)
	}
	want := cache.Config{
		Driver: "memory", Prefix: "acme:", DefaultTTL: 2 * time.Minute, Codec: "gob", Events: true, Lenient: true,
		File:  cache.FileConfig{Path: "/var/cache/acme"},
		Redis: cache.RedisConfig{Addr: "cache.internal:6390", Password: "hunter2", DB: 4, PoolSize: 20, AllowFlushDB: true},
	}
	if cfg != want {
		t.Errorf("config = %+v\nwant     %+v", cfg, want)
	}
}

// An application usually has one Redis, configured once: with no
// CACHE_REDIS_ADDR the cache uses the shared REDIS_* connection's address and
// password — but keeps its own database, so it stays out of the session's.
func TestTheSharedRedisConnectionIsTheFallback(t *testing.T) {
	cfg := cache.ConfigFromEnv(config.MapEnv(map[string]string{
		"REDIS_HOST": "10.0.0.7", "REDIS_PORT": "6380", "REDIS_PASSWORD": "shared-secret", "REDIS_DB": "0",
	}))
	if cfg.Redis.Addr != "10.0.0.7:6380" || cfg.Redis.Password != "shared-secret" {
		t.Errorf("redis = %+v, want the shared connection", cfg.Redis)
	}
	if cfg.Redis.DB != 1 {
		t.Errorf("redis db = %d, want the cache's own 1", cfg.Redis.DB)
	}

	// The cache's own address wins, and then the shared password is not
	// sent to a server it was never meant for.
	own := cache.ConfigFromEnv(config.MapEnv(map[string]string{
		"REDIS_HOST": "10.0.0.7", "REDIS_PASSWORD": "shared-secret", "CACHE_REDIS_ADDR": "cache-only:6390",
	}))
	if own.Redis.Addr != "cache-only:6390" || own.Redis.Password != "" {
		t.Errorf("redis = %+v, want the cache's own address and no shared password", own.Redis)
	}
}

// Unreadable values are problems against their own keys, and the build
// carries on with the defaults.
func TestUnreadableValuesAreProblems(t *testing.T) {
	env := config.MapEnv(map[string]string{
		"CACHE_TTL":             "an hour",
		"CACHE_CODEC":           "protobuf",
		"CACHE_EVENTS":          "maybe",
		"CACHE_REDIS_DB":        "one",
		"CACHE_REDIS_POOL_SIZE": "lots",
	})
	cfg := cache.ConfigFromEnv(env)
	ps := problemKeys(t, env.Err())
	for _, key := range []string{"CACHE_TTL", "CACHE_CODEC", "CACHE_EVENTS", "CACHE_REDIS_DB", "CACHE_REDIS_POOL_SIZE"} {
		if _, ok := ps[key]; !ok {
			t.Errorf("no problem for %s; got %v", key, ps)
		}
	}
	if cfg.DefaultTTL != time.Hour || cfg.Codec != "json" {
		t.Errorf("unreadable values left %+v, want the defaults", cfg)
	}
}

// What Build would refuse is refused with the rest of the configuration.
func TestValidateRefusesWhatNoStoreCanUse(t *testing.T) {
	cfg := cache.DefaultConfig()
	cfg.Driver = "memcached"
	cfg.Codec = "protobuf"
	cfg.Prefix = ""
	cfg.DefaultTTL = 0
	ps := problemKeys(t, cfg.Validate())
	for _, key := range []string{"CACHE_DRIVER", "CACHE_CODEC", "CACHE_PREFIX", "CACHE_TTL"} {
		if _, ok := ps[key]; !ok {
			t.Errorf("no problem for %s; got %v", key, ps)
		}
	}
	if reason := ps["CACHE_DRIVER"].Reason; !strings.Contains(reason, "memory") {
		t.Errorf("the driver problem does not list the registered drivers: %q", reason)
	}
}

// defaults < env < Configure < overrides: a hook sees the environment's
// values and may set a false or a zero, which the old Config field could not.
func TestConfigureHookPrecedence(t *testing.T) {
	var seen string
	a := app.Configure(
		app.WithEnv(map[string]string{"CACHE_DRIVER": "memory", "CACHE_PREFIX": "from-env:", "CACHE_EVENTS": "true"}),
		app.WithOverride(func(cfg *cache.Config) { cfg.Prefix = "from-override:" }),
	)
	provider := &cache.Provider{Configure: func(cfg *cache.Config, _ *app.ConfigContext) {
		seen = cfg.Prefix
		cfg.Prefix = "from-hook:"
		cfg.Events = false
	}}
	a.WithProviders([]app.Provider{provider})
	if err := a.Boot(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = provider.Shutdown(t.Context()) })

	if seen != "from-env:" {
		t.Errorf("the hook saw prefix %q, want the environment's", seen)
	}
	cfg := app.Get[*cache.Config](a)
	if cfg.Prefix != "from-override:" || cfg.Events || cfg.Driver != "memory" {
		t.Errorf("resolved = %+v", cfg)
	}
}
