package queue

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"lemmego.org/app"
	"lemmego.org/config"
	"lemmego.org/db"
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
	if ps := problemKeys(t, env.Err()); len(ps) != 0 {
		t.Fatalf("problems: %v", ps)
	}
	if want := DefaultConfig(); !reflect.DeepEqual(cfg, want) {
		t.Errorf("config = %+v\nwant     %+v", cfg, want)
	}
	if cfg.Driver != "sql" || cfg.DSN != "" || cfg.RoutePrefix != "/tasker" || cfg.Redis.Addr != "localhost:6379" {
		t.Errorf("defaults = %+v", cfg)
	}
	if cfg.HeartbeatInterval != 5*time.Second || cfg.PruneAfter != 168*time.Hour || cfg.Workers["default"] != 3 {
		t.Errorf("default timings and workers = %+v", cfg)
	}
	if err := cfg.Validate(); err != nil {
		t.Errorf("Validate: %v", err)
	}
}

// Every variable keeps its old name and reaches its field, the intervals in
// the unit their names give.
func TestConfigFromEnvReadsEveryVariable(t *testing.T) {
	env := config.MapEnv(map[string]string{
		"TASKER_DRIVER":                "redis",
		"TASKER_DSN":                   "postgres://queue@db.internal/jobs",
		"TASKER_SQL_DRIVER":            "postgres",
		"TASKER_ROUTE_PREFIX":          "/admin/jobs",
		"TASKER_TABLE_PREFIX":          "jobs_",
		"TASKER_MAX_OPEN_CONNS":        "40",
		"TASKER_MAX_IDLE_CONNS":        "4",
		"TASKER_CONN_MAX_LIFETIME_SEC": "90",
		"TASKER_REDIS_ADDR":            "queue.internal:6391",
		"TASKER_REDIS_PASSWORD":        "hunter2",
		"TASKER_REDIS_DB":              "2",
		"TASKER_REDIS_POOL_SIZE":       "8",
		"TASKER_REDIS_PREFIX":          "jobs:",
		"TASKER_QUEUE":                 "mail",
		"TASKER_MAX_ATTEMPTS":          "7",
		"TASKER_WORKERS":               "mail=2, reports=1",
		"TASKER_AUTOSCALE":             "true",
		"TASKER_HEARTBEAT_SEC":         "2",
		"TASKER_REQUEUE_INTERVAL_SEC":  "12",
		"TASKER_REQUEUE_SEC":           "45",
		"TASKER_PRUNE_INTERVAL_HOURS":  "6",
		"TASKER_PRUNE_HOURS":           "48",
	})
	cfg := ConfigFromEnv(env)
	if ps := problemKeys(t, env.Err()); len(ps) != 0 {
		t.Fatalf("problems: %v", ps)
	}
	want := Config{
		Driver: "redis", DSN: "postgres://queue@db.internal/jobs", DriverName: "postgres",
		TablePrefix: "jobs_", RoutePrefix: "/admin/jobs", MaxOpenConns: 40, MaxIdleConns: 4, ConnMaxLifetime: 90 * time.Second,
		Redis:        RedisConfig{Addr: "queue.internal:6391", Password: "hunter2", DB: 2, PoolSize: 8, Prefix: "jobs:"},
		DefaultQueue: "mail", DefaultMaxAttempts: 7, Workers: map[string]int{"mail": 2, "reports": 1}, EnableAutoscale: true,
		HeartbeatInterval: 2 * time.Second, RequeueInterval: 12 * time.Second, RequeueTimeout: 45 * time.Second,
		PruneInterval: 6 * time.Hour, PruneAfter: 48 * time.Hour,
	}
	if !reflect.DeepEqual(cfg, want) {
		t.Errorf("config = %+v\nwant     %+v", cfg, want)
	}
}

// A bare TASKER_WORKERS is the default queue's count, whatever that queue is
// called — not a queue literally named "default" nobody dispatches to.
func TestABareWorkerCountIsTheDefaultQueues(t *testing.T) {
	if got := ConfigFromEnv(config.MapEnv(map[string]string{"TASKER_QUEUE": "jobs", "TASKER_WORKERS": "4"})).Workers; !reflect.DeepEqual(got, map[string]int{"jobs": 4}) {
		t.Errorf("workers = %v, want jobs=4", got)
	}
	if got := ConfigFromEnv(config.MapEnv(map[string]string{"TASKER_QUEUE": "jobs"})).Workers; !reflect.DeepEqual(got, map[string]int{"jobs": 3}) {
		t.Errorf("workers = %v, want jobs=3", got)
	}
}

// Unreadable values are problems against their own keys, and the build
// carries on with the defaults.
func TestUnreadableValuesAreProblems(t *testing.T) {
	env := config.MapEnv(map[string]string{
		"TASKER_HEARTBEAT_SEC":         "5 secs",
		"TASKER_PRUNE_HOURS":           "a week",
		"TASKER_CONN_MAX_LIFETIME_SEC": "-5",
		"TASKER_WORKERS":               "lots",
		"TASKER_AUTOSCALE":             "maybe",
		"TASKER_MAX_ATTEMPTS":          "x",
	})
	cfg := ConfigFromEnv(env)
	ps := problemKeys(t, env.Err())
	for _, key := range []string{"TASKER_HEARTBEAT_SEC", "TASKER_PRUNE_HOURS", "TASKER_CONN_MAX_LIFETIME_SEC", "TASKER_WORKERS", "TASKER_AUTOSCALE", "TASKER_MAX_ATTEMPTS"} {
		if _, ok := ps[key]; !ok {
			t.Errorf("no problem for %s; got %v", key, ps)
		}
	}
	if cfg.HeartbeatInterval != 5*time.Second || cfg.PruneAfter != 168*time.Hour || cfg.Workers["default"] != 3 {
		t.Errorf("unreadable values left %+v, want the defaults", cfg)
	}
}

func TestValidateReportsWhatTheQueueCannotRunWith(t *testing.T) {
	for _, tc := range []struct {
		name string
		set  func(*Config)
		key  string
	}{
		{"relative route", func(c *Config) { c.RoutePrefix = "jobs" }, "TASKER_ROUTE_PREFIX"},
		{"root route", func(c *Config) { c.RoutePrefix = "/" }, "TASKER_ROUTE_PREFIX"},
		{"table prefix", func(c *Config) { c.TablePrefix = "jobs;drop" }, "TASKER_TABLE_PREFIX"},
		{"empty queue", func(c *Config) { c.DefaultQueue = "" }, "TASKER_QUEUE"},
		{"attempts", func(c *Config) { c.DefaultMaxAttempts = 0 }, "TASKER_MAX_ATTEMPTS"},
		{"zero workers", func(c *Config) { c.Workers = map[string]int{"default": 0} }, "TASKER_WORKERS"},
		{"blank worker name", func(c *Config) { c.Workers = map[string]int{" ": 1} }, "TASKER_WORKERS"},
		{"interval", func(c *Config) { c.RequeueInterval = 0 }, "TASKER_REQUEUE_INTERVAL_SEC"},
		{"empty redis address", func(c *Config) { c.Driver, c.Redis.Addr = "redis", "" }, "TASKER_REDIS_ADDR"},
		{"negative redis database", func(c *Config) { c.Driver, c.Redis.DB = "redis", -1 }, "TASKER_REDIS_DB"},
		{"unsupported SQL driver", func(c *Config) { c.DriverName = "oracle" }, "TASKER_SQL_DRIVER"},
		{"unsupported driver", func(c *Config) { c.Driver = "oracle" }, "TASKER_DRIVER"},
		{"a DSN of no known driver", func(c *Config) { c.DSN = "opaque-dsn" }, "TASKER_SQL_DRIVER"},
		{"negative pool", func(c *Config) { c.MaxOpenConns = -1 }, "TASKER_MAX_OPEN_CONNS"},
		{"idle pool too large", func(c *Config) { c.MaxOpenConns, c.MaxIdleConns = 1, 2 }, "TASKER_MAX_IDLE_CONNS"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := DefaultConfig()
			tc.set(&cfg)
			if _, ok := problemKeys(t, cfg.Validate())[tc.key]; !ok {
				t.Fatalf("Validate() = %v, want a %s problem", cfg.Validate(), tc.key)
			}
		})
	}
}

// A SQL driver's name in TASKER_DRIVER means sql on that driver, and the
// dashboard's prefix is cleaned.
func TestNormalizedSettlesTheSpellings(t *testing.T) {
	cfg := ConfigFromEnv(config.MapEnv(map[string]string{"TASKER_DRIVER": "SQLite3", "TASKER_ROUTE_PREFIX": "/from-app/"}))
	n := cfg.normalized()
	if n.Driver != "sql" || n.DriverName != "sqlite" || n.RoutePrefix != "/from-app" {
		t.Errorf("normalized = driver %q, driver name %q, route %q", n.Driver, n.DriverName, n.RoutePrefix)
	}
	if cfg.Driver != "sqlite3" {
		t.Errorf("normalizing changed the resolved configuration: %q", cfg.Driver)
	}
}

// With no TASKER_DSN the queue runs on the application's database: its DSN is
// the default connection's, built by the same ConnectionConfig.DSN the
// connector and migrate use.
func TestTheDSNIsDerivedFromTheApplicationsDatabase(t *testing.T) {
	conn := db.ConnectionConfig{Driver: "postgres", Host: "db.internal", Port: 5433, Database: "app", Username: "app", Password: "secret",
		Params: map[string]string{"sslmode": "require"}}
	dbCfg := &db.Config{Default: "pgsql", Connections: map[string]db.ConnectionConfig{"pgsql": conn}}

	cfg := DefaultConfig()
	got := cfg.effective(dbCfg)
	want, err := conn.DSN()
	if err != nil {
		t.Fatal(err)
	}
	if got.DSN != want || got.DriverName != "postgres" || got.dsnExplicit {
		t.Errorf("effective = DSN %q driver %q explicit %v, want DSN %q on postgres, derived", got.DSN, got.DriverName, got.dsnExplicit, want)
	}
}

// TASKER_SQL_DRIVER picks the connection on that driver when the application
// has several.
func TestTheRequestedDriverPicksTheConnection(t *testing.T) {
	dbCfg := &db.Config{Default: "default", Connections: map[string]db.ConnectionConfig{
		"default": {Driver: "sqlite", Database: "default.db"},
		"primary": {Driver: "postgresql", Host: "db.internal", Database: "primary", Username: "app"},
	}}
	cfg := DefaultConfig()
	cfg.DriverName = "postgres"
	got := cfg.effective(dbCfg)
	if got.DriverName != "postgres" || !strings.Contains(got.DSN, "dbname=primary") {
		t.Errorf("effective = %q on %q, want the primary connection", got.DSN, got.DriverName)
	}

	missing := DefaultConfig()
	if got := missing.effective(&db.Config{Default: "missing", Connections: dbCfg.Connections}); got.dsnErr == nil {
		t.Error("a default connection that is not configured was accepted")
	}
}

// An explicit DSN is the queue's own database, and nothing derives over it.
func TestAnExplicitDSNIsKept(t *testing.T) {
	cfg := DefaultConfig()
	cfg.DSN = "file:queue.sqlite?cache=shared"
	got := cfg.effective(&db.Config{Default: "sqlite", Connections: map[string]db.ConnectionConfig{"sqlite": {Driver: "sqlite", Database: "app.db"}}})
	if got.DSN != "file:queue.sqlite?cache=shared" || got.DriverName != "sqlite" || !got.dsnExplicit {
		t.Errorf("effective = %+v", got)
	}
}

// With no database configured at all, the queue keeps its jobs where a
// scaffolded SQLite project keeps its data.
func TestNoDatabaseMeansTheDefaultSQLiteFile(t *testing.T) {
	cfg := effectiveDefault()
	if cfg.DSN != "./storage/database.sqlite" || cfg.DriverName != "sqlite" || cfg.dsnExplicit {
		t.Errorf("effective = %+v", cfg)
	}
}

// A libSQL connection must reach the queue as sqlite, or validateConfig
// rejects the name before shouldBorrow is ever consulted.
//
// This is what panicked a scaffolded libsql project at boot with
// `tasker: unsupported SQL driver "libsql"`. The queue never needed its own
// libsql support: shouldBorrow resolves both the requested driver and the
// application's connection through db.ParseDialect, which maps libsql onto
// SQLite, so the queue shares the application's handle. It only needed to
// stop refusing the name.
func TestLibSQLIsCanonicalisedToSQLite(t *testing.T) {
	for _, spelling := range []string{"libsql", "LibSQL", "  libsql  "} {
		if got := canonicalSQLDriver(spelling); got != "sqlite" {
			t.Errorf("canonicalSQLDriver(%q) = %q, want sqlite", spelling, got)
		}
	}
	// The control: an unknown name is still passed through unchanged, so
	// validateConfig can name it.
	if got := canonicalSQLDriver("nonsense"); got != "nonsense" {
		t.Errorf("canonicalSQLDriver(nonsense) = %q, want it handed through", got)
	}
}

func TestInferSQLDriverRecognizesSupportedDSNForms(t *testing.T) {
	for dsn, want := range map[string]string{
		" postgres://db/app ":            "postgres",
		"postgresql://db/app":            "postgres",
		"user@tcp(db:3306)/app":          "mysql",
		"user@unix(/tmp/mysql.sock)/app": "mysql",
		":memory:":                       "sqlite",
		"file:app.db?mode=memory":        "sqlite",
		"./app.sqlite":                   "sqlite",
		"./app.db":                       "sqlite",
		"opaque-dsn":                     "",
	} {
		if got := inferSQLDriver(dsn); got != want {
			t.Errorf("inferSQLDriver(%q) = %q, want %q", dsn, got, want)
		}
	}
}

// An application usually has one Redis. Before this, the queue read
// tasker.redis_addr, the cache read cache.stores.redis.addr and the session
// read keyvalue.connections.redis — three settings for one server, with three
// different defaults.
func TestTheSharedRedisConnectionIsTheFallback(t *testing.T) {
	cfg := ConfigFromEnv(config.MapEnv(map[string]string{
		"TASKER_DRIVER": "redis", "REDIS_HOST": "10.0.0.7", "REDIS_PORT": "6380", "REDIS_PASSWORD": "hunter2", "REDIS_DB": "3",
	}))
	if cfg.Redis.Addr != "10.0.0.7:6380" || cfg.Redis.Password != "hunter2" || cfg.Redis.DB != 3 {
		t.Errorf("redis = %+v, want the shared connection", cfg.Redis)
	}

	own := ConfigFromEnv(config.MapEnv(map[string]string{
		"TASKER_DRIVER": "redis", "REDIS_HOST": "10.0.0.7", "REDIS_PASSWORD": "hunter2", "TASKER_REDIS_ADDR": "queue-only:6391",
	}))
	if own.Redis.Addr != "queue-only:6391" || own.Redis.Password != "" {
		t.Errorf("redis = %+v, want the queue's own address and no shared password", own.Redis)
	}
}

// defaults < env < Configure < overrides.
func TestConfigureHookPrecedence(t *testing.T) {
	var seen string
	queue := &Provider{Configure: func(cfg *Config, _ *app.ConfigContext) {
		seen = cfg.DefaultQueue
		cfg.DefaultQueue = "from-hook"
		cfg.TablePrefix = "from_hook_"
		cfg.Driver, cfg.DriverName, cfg.DSN = "sqlite", "sqlite", ":memory:"
	}}
	a := app.Configure(
		app.WithEnv(map[string]string{"TASKER_QUEUE": "from-env", "TASKER_TABLE_PREFIX": "", "TASKER_DSN": ""}),
		app.WithOverride(func(cfg *Config) { cfg.DefaultQueue = "from-override" }),
	)
	a.WithProviders([]app.Provider{queue})
	if err := a.Boot(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Shutdown(t.Context()) })

	if seen != "from-env" {
		t.Errorf("the hook saw queue %q, want the environment's", seen)
	}
	if cfg := app.Get[*Config](a); cfg.DefaultQueue != "from-override" || cfg.TablePrefix != "from_hook_" {
		t.Errorf("resolved = %+v", cfg)
	}
}

// The old Config field was merged field by field, and EnableAutoscale was
// copied whatever it said — so setting any one field on the provider turned
// TASKER_AUTOSCALE=true off. A Configure hook changes only what it sets, and
// the supervisor gets what was resolved.
func TestAConfigureHookLeavesAutoscaleAlone(t *testing.T) {
	queue := &Provider{Configure: func(cfg *Config, _ *app.ConfigContext) {
		cfg.RoutePrefix = "/jobs"
		cfg.Driver, cfg.DriverName, cfg.DSN = "sqlite", "sqlite", ":memory:"
	}}
	a := app.Configure(app.WithEnv(map[string]string{"TASKER_AUTOSCALE": "true", "TASKER_HEARTBEAT_SEC": "2"}))
	a.WithProviders([]app.Provider{queue})
	if err := a.Boot(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Shutdown(t.Context()) })

	sup := supervisorConfig(app.Get[*Config](a))
	if !sup.EnableAutoscale {
		t.Error("TASKER_AUTOSCALE=true did not reach the supervisor once a Configure hook was set")
	}
	if sup.HeartbeatInterval != 2*time.Second {
		t.Errorf("heartbeat = %v, want TASKER_HEARTBEAT_SEC's 2s", sup.HeartbeatInterval)
	}
}
