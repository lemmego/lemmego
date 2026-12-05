package queue

import (
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	mysql "github.com/go-sql-driver/mysql"
	"lemmego.org/config"
)

func TestResolveConfigUsesDefaults(t *testing.T) {
	cfg, err := resolveConfig(nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Driver != "sql" || cfg.DriverName != "sqlite" || cfg.DSN != "./storage/database.sqlite" {
		t.Fatalf("unexpected SQL defaults: %#v", cfg)
	}
	if cfg.RoutePrefix != "/tasker" || cfg.RedisAddr != "localhost:6379" {
		t.Fatalf("unexpected defaults: %#v", cfg)
	}
}

func TestResolveConfigAppliesAppThenExplicitConfig(t *testing.T) {
	taskerConfig := config.M{
		"route_prefix":      "/from-app/",
		"max_open_conns":    40,
		"autoscale":         true,
		"redis_db":          0,
		"workers":           config.M{"mail": 2},
		"requeue_interval":  12,
		"prune_interval":    6,
		"conn_max_lifetime": time.Minute,
	}
	explicit := &Config{RoutePrefix: "/explicit/", MaxOpenConns: 50}
	cfg, err := resolveConfig(explicit, taskerConfig, nil)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.RoutePrefix != "/explicit" || cfg.MaxOpenConns != 50 {
		t.Fatalf("explicit config did not win: %#v", cfg)
	}
	if cfg.EnableAutoscale || cfg.Workers["mail"] != 2 || cfg.RequeueInterval != 12 || cfg.PruneInterval != 6 {
		t.Fatalf("app config was not applied: %#v", cfg)
	}
	if cfg.ConnMaxLifetime != time.Minute {
		t.Fatalf("duration override was not applied: %s", cfg.ConnMaxLifetime)
	}
}

func TestResolveConfigBuildsPostgresDSN(t *testing.T) {
	sqlConfig := config.M{
		"default": "pgsql",
		"connections": config.M{
			"pgsql": config.M{
				"driver": "postgres", "host": "db.internal", "port": 5433,
				"database": "queue db", "user": "queue@user", "password": "p:a/ss", "sslmode": "require",
			},
		},
	}
	cfg, err := resolveConfig(nil, nil, sqlConfig)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := url.Parse(cfg.DSN)
	if err != nil {
		t.Fatal(err)
	}
	password, _ := parsed.User.Password()
	if cfg.DriverName != "postgres" || parsed.Host != "db.internal:5433" || parsed.User.Username() != "queue@user" || password != "p:a/ss" || parsed.Query().Get("sslmode") != "require" {
		t.Fatalf("unexpected PostgreSQL DSN %q", cfg.DSN)
	}
}

func TestResolveConfigBuildsMySQLDSN(t *testing.T) {
	sqlConfig := config.M{
		"default": "mysql",
		"connections": config.M{
			"mysql": config.M{
				"driver": "mysql", "host": "mysql.internal", "port": 3307,
				"database": "queue_db", "user": "queue", "password": "secret",
			},
		},
	}
	cfg, err := resolveConfig(nil, nil, sqlConfig)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := mysql.ParseDSN(cfg.DSN)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DriverName != "mysql" || parsed.User != "queue" || parsed.Passwd != "secret" || parsed.Addr != "mysql.internal:3307" || parsed.DBName != "queue_db" || !parsed.ParseTime {
		t.Fatalf("unexpected MySQL config: %#v", cfg)
	}
}

func TestResolveConfigInheritsConnectionPoolWithQueueOverride(t *testing.T) {
	sqlConfig := config.M{
		"default": "sqlite",
		"connections": config.M{
			"sqlite": config.M{
				"driver": "sqlite", "database": "queue.sqlite",
				"max_open_conns": 80, "max_idle_conns": 20, "conn_max_lifetime": 2 * time.Hour,
			},
		},
	}
	cfg, err := resolveConfig(nil, config.M{"max_open_conns": 30}, sqlConfig)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.MaxOpenConns != 30 || cfg.MaxIdleConns != 20 || cfg.ConnMaxLifetime != 2*time.Hour {
		t.Fatalf("unexpected inherited pool config: %#v", cfg)
	}
}

func TestResolveConfigNormalizesSQLAliasesAndSQLiteURL(t *testing.T) {
	sqlConfig := config.M{
		"default": "sqlite",
		"connections": config.M{
			"sqlite": config.M{"driver": "sqlite3", "url": "file:queue.sqlite?cache=shared"},
		},
	}
	cfg, err := resolveConfig(nil, nil, sqlConfig)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DriverName != "sqlite" || cfg.DSN != "file:queue.sqlite?cache=shared" {
		t.Fatalf("unexpected SQLite config: %#v", cfg)
	}
}

func TestResolveConfigValidation(t *testing.T) {
	tests := []struct {
		name   string
		config config.M
		want   string
	}{
		{name: "route", config: config.M{"route_prefix": "jobs"}, want: "absolute URL path"},
		{name: "table prefix", config: config.M{"table_prefix": "jobs;drop"}, want: "table_prefix"},
		{name: "attempts", config: config.M{"max_attempts": 0}, want: "max_attempts"},
		{name: "workers", config: config.M{"workers": config.M{"default": 0}}, want: "worker queues"},
		{name: "worker type", config: config.M{"workers": config.M{"default": "three"}}, want: "workers must map"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := resolveConfig(nil, test.config, nil)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("expected error containing %q, got %v", test.want, err)
			}
		})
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

func TestWorkerConfigAcceptsSupportedMapShapesAndRejectsBadEntries(t *testing.T) {
	for _, value := range []any{
		map[string]int{"default": 2},
		config.M{"mail": 3},
		map[string]any{"reports": 4},
	} {
		workers, ok := workerConfig(value)
		if !ok || len(workers) != 1 {
			t.Errorf("workerConfig(%T) = %#v, %v", value, workers, ok)
		}
	}
	for _, value := range []any{
		"not a map",
		config.M{"mail": "three"},
		map[string]any{"reports": int64(4)},
	} {
		if workers, ok := workerConfig(value); ok || workers != nil {
			t.Errorf("workerConfig(%T) = %#v, %v; want rejection", value, workers, ok)
		}
	}
}

func TestApplyExplicitCopiesAllNonZeroProviderSettings(t *testing.T) {
	cfg := DefaultConfig()
	explicit := &Config{
		Driver: "redis", DSN: "redis://queue", DriverName: "pgx",
		TablePrefix: "jobs_", RoutePrefix: "/jobs", MaxOpenConns: 41, MaxIdleConns: 12,
		ConnMaxLifetime: time.Minute, RedisAddr: "redis.internal:6380", RedisPass: "secret",
		RedisDB: 2, RedisPoolSize: 8, RedisPrefix: "jobs:", DefaultQueue: "mail",
		DefaultMaxAttempts: 7, Workers: map[string]int{"mail": 4}, EnableAutoscale: true,
		HeartbeatInterval: 2, RequeueInterval: 3, RequeueTimeout: 4, PruneInterval: 5,
		PruneAfterHours: 6,
	}
	cfg.applyExplicit(explicit)
	if !reflect.DeepEqual(cfg, explicit) {
		t.Fatalf("applyExplicit() = %#v, want %#v", cfg, explicit)
	}
}

func TestAutoFillDatabaseSelectsAndRejectsConnections(t *testing.T) {
	cfg := DefaultConfig()
	cfg.DriverName = "postgres"
	connections := config.M{
		"default": config.M{"driver": "sqlite", "database": "default.db"},
		"primary": config.M{"driver": "postgresql", "database": "primary", "host": "db.internal"},
	}
	if err := cfg.autoFillDatabase(config.M{"default": "default", "connections": connections}); err != nil {
		t.Fatal(err)
	}
	if cfg.DriverName != "postgres" || !strings.Contains(cfg.DSN, "/primary") {
		t.Fatalf("driver selection ignored DriverName: %#v", cfg)
	}

	missing := DefaultConfig()
	if err := missing.autoFillDatabase(config.M{"default": "missing", "connections": connections}); err == nil {
		t.Fatal("missing default connection was accepted")
	}

	unsupported := DefaultConfig()
	if err := unsupported.autoFillDatabase(config.M{
		"default": "oracle", "connections": config.M{"oracle": config.M{"driver": "oracle"}},
	}); err == nil {
		t.Fatal("unsupported SQL driver was accepted")
	}

	redis := DefaultConfig()
	redis.Driver = " REDIS "
	redis.DSN = "redis://explicit"
	if err := redis.autoFillDatabase(nil); err != nil || redis.Driver != "redis" || !redis.dsnExplicit {
		t.Fatalf("explicit Redis config = %#v, %v", redis, err)
	}
}

func TestNormalizeAndValidateRejectsInvalidRedisAndSQLSettings(t *testing.T) {
	for _, tc := range []struct {
		name string
		set  func(*Config)
	}{
		{name: "root route", set: func(c *Config) { c.Driver, c.RoutePrefix = "redis", "/" }},
		{name: "empty queue", set: func(c *Config) { c.Driver, c.DefaultQueue = "redis", "" }},
		{name: "blank worker name", set: func(c *Config) { c.Driver, c.Workers = "redis", map[string]int{" ": 1} }},
		{name: "zero workers", set: func(c *Config) { c.Driver, c.Workers = "redis", map[string]int{"default": 0} }},
		{name: "nonpositive intervals", set: func(c *Config) { c.Driver, c.RequeueInterval = "redis", 0 }},
		{name: "empty Redis address", set: func(c *Config) { c.Driver, c.RedisAddr = "redis", "" }},
		{name: "negative Redis database", set: func(c *Config) { c.Driver, c.RedisDB = "redis", -1 }},
		{name: "negative Redis pool", set: func(c *Config) { c.Driver, c.RedisPoolSize = "redis", -1 }},
		{name: "unsupported SQL driver", set: func(c *Config) { c.Driver, c.DriverName, c.DSN = "sql", "oracle", "db" }},
		{name: "empty DSN", set: func(c *Config) { c.Driver, c.DriverName, c.DSN = "sql", "sqlite", "" }},
		{name: "negative pool", set: func(c *Config) { c.Driver, c.DriverName, c.DSN, c.MaxOpenConns = "sql", "sqlite", "db", -1 }},
		{name: "idle pool too large", set: func(c *Config) {
			c.Driver, c.DriverName, c.DSN, c.MaxOpenConns, c.MaxIdleConns = "sql", "sqlite", "db", 1, 2
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := DefaultConfig()
			tc.set(cfg)
			if err := cfg.normalizeAndValidate(); err == nil {
				t.Fatal("invalid configuration was accepted")
			}
		})
	}
}
