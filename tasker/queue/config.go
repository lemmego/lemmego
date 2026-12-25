package queue

import (
	"fmt"
	"log/slog"
	"maps"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"lemmego.org/config"
	"lemmego.org/db"
)

// Config is how the queue stores its jobs and runs its workers. The provider
// resolves it in the configure phase from TASKER_* and publishes it as
// *queue.Config.
type Config struct {
	// Driver is where jobs are kept: sql (the default) or redis.
	// TASKER_DRIVER. A SQL driver's name — postgres, mysql, sqlite — means
	// sql on that driver.
	Driver string
	// DSN is TASKER_DSN: a database of the queue's own. Empty, the default,
	// means the application's database — the connection the connector
	// opened is shared, and when there is none the DSN is derived from
	// *db.Config.
	DSN string `secret:"true"`
	// DriverName is the SQL driver, TASKER_SQL_DRIVER: sqlite, postgres or
	// mysql. Empty takes the application connection's, or reads it off DSN.
	DriverName string
	// TablePrefix is TASKER_TABLE_PREFIX, default tasker_.
	TablePrefix string
	// RoutePrefix is where the dashboard is mounted: TASKER_ROUTE_PREFIX,
	// default /tasker.
	RoutePrefix string
	// The pool the queue opens for a database of its own:
	// TASKER_MAX_OPEN_CONNS (25), TASKER_MAX_IDLE_CONNS (10) and
	// TASKER_CONN_MAX_LIFETIME_SEC (0, no limit). Unused when the
	// application's connection is shared.
	MaxOpenConns    int
	MaxIdleConns    int
	ConnMaxLifetime time.Duration

	// Redis is the redis driver's connection.
	Redis RedisConfig

	// DefaultQueue is TASKER_QUEUE, default "default".
	DefaultQueue string
	// DefaultMaxAttempts is TASKER_MAX_ATTEMPTS, default 3.
	DefaultMaxAttempts int

	// Workers is how many workers each queue runs: TASKER_WORKERS, either a
	// count for DefaultQueue ("3", the default) or queue=count pairs
	// ("default=3,mail=2").
	Workers map[string]int
	// EnableAutoscale is TASKER_AUTOSCALE, default false.
	EnableAutoscale bool

	// LegacyKinds is TASKER_LEGACY_KINDS, default false: dispatch each job
	// with its v0.7 kind ("*jobs.SendDigest") rather than its full one, so
	// v0.7 workers still draining the queue during a rolling deploy can run
	// what v0.8 processes queue. Turn it off once every worker runs v0.8.
	// v0.8 workers read both kinds either way.
	LegacyKinds bool

	// The supervisor's timings: TASKER_HEARTBEAT_SEC (5s, how often a node
	// reports to the registry), TASKER_REQUEUE_INTERVAL_SEC (30s, how often
	// expired leases are reaped), TASKER_REQUEUE_SEC (60s, how long a
	// running job's lease lasts without a heartbeat — its worker renews it
	// every third of that, so only a job whose worker died or stalled is put
	// back), TASKER_PRUNE_INTERVAL_HOURS (24h) and TASKER_PRUNE_HOURS (168h,
	// how long a finished job is kept). Each takes a whole number in its
	// unit or a duration ("90s"). tasker:work runs on them too.
	HeartbeatInterval time.Duration
	RequeueInterval   time.Duration
	RequeueTimeout    time.Duration
	PruneInterval     time.Duration
	PruneAfter        time.Duration

	// dsnExplicit records, on the copy the provider runs with, that DSN was
	// configured rather than derived from the application's database. Only
	// an explicit DSN keeps the queue off the application's connection.
	dsnExplicit bool
	// dsnErr is why a DSN could not be derived; it matters only when there
	// is no connection to share.
	dsnErr error
}

// RedisConfig is the redis driver's connection.
type RedisConfig struct {
	// Addr is TASKER_REDIS_ADDR, falling back to the shared REDIS_*
	// connection (localhost:6379 when that says nothing either).
	Addr string
	// Password is TASKER_REDIS_PASSWORD; with TASKER_REDIS_ADDR unset too,
	// the shared REDIS_PASSWORD.
	Password string `secret:"true"`
	// DB is TASKER_REDIS_DB; with TASKER_REDIS_ADDR unset too, the shared
	// REDIS_DB (default 0).
	DB int
	// PoolSize is TASKER_REDIS_POOL_SIZE; zero leaves the client's default.
	PoolSize int
	// Prefix is TASKER_REDIS_PREFIX, default "tasker:".
	Prefix string
}

// DefaultConfig is a SQL queue on the application's database with three
// workers on the default queue.
func DefaultConfig() Config {
	return Config{
		Driver:             "sql",
		TablePrefix:        "tasker_",
		RoutePrefix:        "/tasker",
		MaxOpenConns:       25,
		MaxIdleConns:       10,
		Redis:              RedisConfig{Addr: "localhost:6379", Prefix: "tasker:"},
		DefaultQueue:       "default",
		DefaultMaxAttempts: 3,
		Workers:            map[string]int{"default": 3},
		HeartbeatInterval:  5 * time.Second,
		RequeueInterval:    30 * time.Second,
		RequeueTimeout:     60 * time.Second,
		PruneInterval:      24 * time.Hour,
		PruneAfter:         168 * time.Hour,
	}
}

// ConfigFromEnv reads the queue configuration from TASKER_DRIVER,
// TASKER_DSN, TASKER_SQL_DRIVER, TASKER_ROUTE_PREFIX, TASKER_TABLE_PREFIX,
// TASKER_MAX_OPEN_CONNS, TASKER_MAX_IDLE_CONNS,
// TASKER_CONN_MAX_LIFETIME_SEC, TASKER_REDIS_ADDR, TASKER_REDIS_PASSWORD,
// TASKER_REDIS_DB, TASKER_REDIS_POOL_SIZE, TASKER_REDIS_PREFIX,
// TASKER_QUEUE, TASKER_MAX_ATTEMPTS, TASKER_WORKERS, TASKER_HEARTBEAT_SEC,
// TASKER_REQUEUE_INTERVAL_SEC, TASKER_REQUEUE_SEC,
// TASKER_PRUNE_INTERVAL_HOURS, TASKER_PRUNE_HOURS, TASKER_AUTOSCALE and
// TASKER_LEGACY_KINDS,
// starting from DefaultConfig.
//
// An application usually has one Redis, so with TASKER_REDIS_ADDR unset the
// queue uses the shared REDIS_* connection (config.SharedRedis).
func ConfigFromEnv(env *config.Env) Config {
	cfg := DefaultConfig()
	cfg.Driver = strings.ToLower(env.String("TASKER_DRIVER", cfg.Driver))
	cfg.DSN = env.String("TASKER_DSN", cfg.DSN)
	cfg.DriverName = env.String("TASKER_SQL_DRIVER", cfg.DriverName)
	cfg.RoutePrefix = env.String("TASKER_ROUTE_PREFIX", cfg.RoutePrefix)
	cfg.TablePrefix = env.String("TASKER_TABLE_PREFIX", cfg.TablePrefix)
	cfg.MaxOpenConns = env.Int("TASKER_MAX_OPEN_CONNS", cfg.MaxOpenConns)
	cfg.MaxIdleConns = env.Int("TASKER_MAX_IDLE_CONNS", cfg.MaxIdleConns)
	cfg.ConnMaxLifetime = env.Value("TASKER_CONN_MAX_LIFETIME_SEC", cfg.ConnMaxLifetime, config.Seconds)

	if addr, ok := env.Lookup("TASKER_REDIS_ADDR"); ok {
		cfg.Redis.Addr = addr
	} else {
		shared := config.SharedRedis(env)
		cfg.Redis.Addr = shared.Addr()
		cfg.Redis.Password = shared.Password
		cfg.Redis.DB = shared.DB
	}
	cfg.Redis.Password = env.String("TASKER_REDIS_PASSWORD", cfg.Redis.Password)
	cfg.Redis.DB = env.Int("TASKER_REDIS_DB", cfg.Redis.DB)
	cfg.Redis.PoolSize = env.Int("TASKER_REDIS_POOL_SIZE", cfg.Redis.PoolSize)
	cfg.Redis.Prefix = env.String("TASKER_REDIS_PREFIX", cfg.Redis.Prefix)

	cfg.DefaultQueue = env.String("TASKER_QUEUE", cfg.DefaultQueue)
	cfg.DefaultMaxAttempts = env.Int("TASKER_MAX_ATTEMPTS", cfg.DefaultMaxAttempts)
	cfg.Workers = env.Value("TASKER_WORKERS", map[string]int{cfg.DefaultQueue: 3}, func(s string) (map[string]int, error) {
		return parseWorkers(s, cfg.DefaultQueue)
	})
	cfg.EnableAutoscale = env.Bool("TASKER_AUTOSCALE", cfg.EnableAutoscale)
	cfg.LegacyKinds = env.Bool("TASKER_LEGACY_KINDS", cfg.LegacyKinds)

	cfg.HeartbeatInterval = env.Value("TASKER_HEARTBEAT_SEC", cfg.HeartbeatInterval, config.Seconds)
	cfg.RequeueInterval = env.Value("TASKER_REQUEUE_INTERVAL_SEC", cfg.RequeueInterval, config.Seconds)
	cfg.RequeueTimeout = env.Value("TASKER_REQUEUE_SEC", cfg.RequeueTimeout, config.Seconds)
	cfg.PruneInterval = env.Value("TASKER_PRUNE_INTERVAL_HOURS", cfg.PruneInterval, config.Hours)
	cfg.PruneAfter = env.Value("TASKER_PRUNE_HOURS", cfg.PruneAfter, config.Hours)
	return cfg
}

// parseWorkers reads TASKER_WORKERS: a count for the default queue, or
// queue=count pairs separated by commas.
func parseWorkers(s, defaultQueue string) (map[string]int, error) {
	const reason = `not a worker count; use a whole number ("3") or queue=count pairs ("default=3,mail=2")`
	if n, err := strconv.Atoi(strings.TrimSpace(s)); err == nil {
		return map[string]int{defaultQueue: n}, nil
	}
	workers := map[string]int{}
	for _, pair := range strings.Split(s, ",") {
		name, count, ok := strings.Cut(pair, "=")
		name = strings.TrimSpace(name)
		n, err := strconv.Atoi(strings.TrimSpace(count))
		if !ok || name == "" || err != nil {
			return nil, fmt.Errorf("%s", reason)
		}
		workers[name] = n
	}
	return workers, nil
}

var tablePrefixPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// Validate reports a queue configuration the provider could not run with.
func (c *Config) Validate() error {
	n := c.normalized()
	var problems config.Problems
	add := func(key, value, reason string) {
		problems = append(problems, config.Problem{Key: key, Value: value, Reason: reason})
	}

	switch {
	case !strings.HasPrefix(n.RoutePrefix, "/") || strings.ContainsAny(n.RoutePrefix, "?#"):
		add("TASKER_ROUTE_PREFIX", c.RoutePrefix, `must be an absolute URL path, such as "/tasker"`)
	case n.RoutePrefix == "/":
		add("TASKER_ROUTE_PREFIX", c.RoutePrefix, "cannot be the root path")
	}
	if n.TablePrefix != "" && !tablePrefixPattern.MatchString(n.TablePrefix) {
		add("TASKER_TABLE_PREFIX", n.TablePrefix, "use only letters, digits and underscores, not starting with a digit")
	}
	if n.DefaultQueue == "" {
		add("TASKER_QUEUE", "", "the queue needs a default queue name")
	}
	if n.DefaultMaxAttempts < 1 {
		add("TASKER_MAX_ATTEMPTS", strconv.Itoa(n.DefaultMaxAttempts), "must be at least 1")
	}
	for _, name := range slices.Sorted(maps.Keys(n.Workers)) {
		if strings.TrimSpace(name) == "" || n.Workers[name] < 1 {
			add("TASKER_WORKERS", fmt.Sprintf("%s=%d", name, n.Workers[name]), "every queue needs a name and at least one worker")
		}
	}
	for _, timing := range []struct {
		key   string
		value time.Duration
	}{
		{"TASKER_HEARTBEAT_SEC", n.HeartbeatInterval},
		{"TASKER_REQUEUE_INTERVAL_SEC", n.RequeueInterval},
		{"TASKER_REQUEUE_SEC", n.RequeueTimeout},
		{"TASKER_PRUNE_INTERVAL_HOURS", n.PruneInterval},
		{"TASKER_PRUNE_HOURS", n.PruneAfter},
	} {
		if timing.value <= 0 {
			add(timing.key, timing.value.String(), "must be longer than zero")
		}
	}

	if n.Driver == "redis" {
		if n.Redis.Addr == "" {
			add("TASKER_REDIS_ADDR", "", "the redis driver needs an address")
		}
		if n.Redis.DB < 0 {
			add("TASKER_REDIS_DB", strconv.Itoa(n.Redis.DB), "must not be negative")
		}
		if n.Redis.PoolSize < 0 {
			add("TASKER_REDIS_POOL_SIZE", strconv.Itoa(n.Redis.PoolSize), "must not be negative")
		}
	} else {
		switch {
		case n.DriverName != "" && !supportedSQLDriver(n.DriverName):
			key := "TASKER_SQL_DRIVER"
			if c.Driver != "sql" && c.Driver != "" {
				key = "TASKER_DRIVER"
			}
			add(key, n.DriverName, "not a driver the queue supports; use sql or redis, or a SQL driver: sqlite, postgres or mysql")
		case n.DriverName == "" && n.DSN != "":
			add("TASKER_SQL_DRIVER", "", "required with TASKER_DSN when the driver cannot be read off the DSN: sqlite, postgres or mysql")
		}
		if n.MaxOpenConns < 0 || n.MaxIdleConns < 0 || n.ConnMaxLifetime < 0 {
			add("TASKER_MAX_OPEN_CONNS", strconv.Itoa(n.MaxOpenConns), "the pool settings must not be negative")
		} else if n.MaxOpenConns > 0 && n.MaxIdleConns > n.MaxOpenConns {
			add("TASKER_MAX_IDLE_CONNS", strconv.Itoa(n.MaxIdleConns), "must not exceed TASKER_MAX_OPEN_CONNS")
		}
	}
	if len(problems) == 0 {
		return nil
	}
	return problems
}

// normalized is c with its spellings settled: Driver is sql or redis (a SQL
// driver's name moving to DriverName), DriverName is canonical, and
// RoutePrefix is a clean path. The resolved configuration is left as it was
// written.
func (c *Config) normalized() Config {
	n := *c
	n.Workers = maps.Clone(c.Workers)
	n.Driver = strings.ToLower(strings.TrimSpace(n.Driver))
	if n.Driver != "redis" {
		if n.Driver != "sql" && n.Driver != "" {
			n.DriverName = n.Driver
		}
		n.Driver = "sql"
		n.DriverName = canonicalSQLDriver(n.DriverName)
		if n.DriverName == "" {
			n.DriverName = inferSQLDriver(n.DSN)
		}
	}
	prefix := strings.TrimSpace(n.RoutePrefix)
	if prefix == "" {
		prefix = "/tasker"
	}
	if strings.HasPrefix(prefix, "/") && !strings.ContainsAny(prefix, "?#") {
		prefix = path.Clean(prefix)
	}
	n.RoutePrefix = prefix
	return n
}

// effective is the configuration the provider runs with: normalized, and
// for a SQL queue with no DSN of its own, the DSN of the application's
// database from dbCfg — the connection DriverName asks for, or the default
// one — built with ConnectionConfig.DSN, the same builder the connector and
// `migrate` use. With no database configured at all, the queue keeps its jobs
// in ./storage/database.sqlite.
func (c *Config) effective(dbCfg *db.Config) Config {
	n := c.normalized()
	if n.Driver == "redis" {
		return n
	}
	if n.DSN != "" {
		n.dsnExplicit = true
		return n
	}
	if dbCfg == nil || len(dbCfg.Connections) == 0 {
		if n.DriverName == "" {
			n.DriverName = "sqlite"
		}
		if n.DriverName == "sqlite" {
			n.DSN = "./storage/database.sqlite"
		} else {
			n.dsnErr = fmt.Errorf("tasker: no database is configured for the %s queue; set TASKER_DSN", n.DriverName)
		}
		return n
	}

	name := dbCfg.Default
	if n.DriverName != "" {
		for _, candidate := range slices.Sorted(maps.Keys(dbCfg.Connections)) {
			if canonicalSQLDriver(dbCfg.Connections[candidate].Driver) == n.DriverName {
				name = candidate
				break
			}
		}
	}
	conn, ok := dbCfg.Connections[name]
	if !ok {
		n.dsnErr = fmt.Errorf("tasker: SQL connection %q is not configured", name)
		return n
	}
	if n.DriverName == "" {
		n.DriverName = canonicalSQLDriver(conn.Driver)
	}
	dsn, err := conn.DSN()
	if err != nil {
		n.dsnErr = fmt.Errorf("tasker: the %q connection has no DSN the queue can open (%v); set TASKER_DSN", name, err)
		return n
	}
	n.DSN = dsn
	warnIfEphemeral(dsn)
	return n
}

func supportedSQLDriver(name string) bool {
	switch name {
	case "sqlite", "postgres", "mysql":
		return true
	}
	return false
}

func inferSQLDriver(dsn string) string {
	lowerDSN := strings.ToLower(strings.TrimSpace(dsn))
	switch {
	case strings.HasPrefix(lowerDSN, "postgres://"), strings.HasPrefix(lowerDSN, "postgresql://"):
		return "postgres"
	case strings.Contains(lowerDSN, "@tcp("), strings.Contains(lowerDSN, "@unix("):
		return "mysql"
	case lowerDSN == ":memory:", strings.HasPrefix(lowerDSN, "file:"), strings.HasSuffix(lowerDSN, ".sqlite"), strings.HasSuffix(lowerDSN, ".db"):
		return "sqlite"
	default:
		return ""
	}
}

func canonicalSQLDriver(driver string) string {
	switch strings.ToLower(strings.TrimSpace(driver)) {
	case "sqlite", "sqlite3", "modernc.org/sqlite", "libsql":
		// libsql included because libSQL is a fork of SQLite: the queue's DDL
		// and its SQL are SQLite's, and shouldBorrow resolves both this and
		// the application's connection through db.ParseDialect, which maps
		// libsql onto SQLite too -- so the queue shares the application's
		// handle rather than opening one of its own.
		//
		// Without it, validateConfig rejected the name before borrowing was
		// ever considered, and a scaffolded libsql project panicked at boot
		// with `tasker: unsupported SQL driver "libsql"`.
		return "sqlite"
	case "postgres", "postgresql", "pgsql", "pgx":
		return "postgres"
	case "mysql", "mariadb":
		return "mysql"
	default:
		return strings.ToLower(strings.TrimSpace(driver))
	}
}

// warnIfEphemeral reports a SQL DSN that does not outlive the process.
//
// A queue on an in-memory database accepts jobs and loses every one of them on
// restart, silently — the tables are recreated empty and nothing reports that
// anything was dropped. It is a legitimate choice in tests, so this warns
// rather than refusing, but it should never be true of a running application.
func warnIfEphemeral(dsn string) {
	lowered := strings.ToLower(dsn)
	if !strings.Contains(lowered, "mode=memory") && !strings.Contains(lowered, ":memory:") {
		return
	}
	slog.Warn("tasker: the configured database is in memory, so queued jobs will not survive a restart",
		"dsn", dsn)
}
