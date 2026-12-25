// Package dbconfig is the typed configuration of an application's SQL
// connections, read from DB_* and shared by every connector, the queue,
// apptest and `migrate`.
//
// Applications use it as db.Config, db.ConnectionConfig, db.ConfigFromEnv and
// db.ConnectionFromEnv: package db re-exports everything here. It is a
// package of its own only because the migrate command, which the app package
// links into every binary, builds its DSN with the same code, and package db
// imports app — so the shared part has to sit below both.
package dbconfig

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"lemmego.org/config"
	"lemmego.org/gpa"
	"lemmego.org/migration"
)

// Config is an application's SQL connections: one or more named connections
// and the one the application opens.
//
// ConfigFromEnv reads a single connection, named by DB_CONNECTION. A second
// one — an analytics replica, say — is added in a connector's Configure hook
// with ConnectionFromEnv:
//
//	&ormconnector.Provider{Configure: func(cfg *db.Config, c *app.ConfigContext) {
//	    cfg.Connections["analytics"] = db.ConnectionFromEnv(c.Env(), "ANALYTICS_DB")
//	}}
type Config struct {
	// Default names the connection the connector opens: DB_CONNECTION.
	Default string
	// Connections are the configured connections by name.
	Connections map[string]Connection
}

// Connection is one SQL connection: where it is, how to reach it, and how
// its pool is sized.
type Connection struct {
	// Driver is the configured driver: sqlite, libsql, mysql or postgres (or
	// an alias such as pgsql, sqlite3, mariadb). It is kept as written —
	// libsql in particular must stay libsql, because its dialect differs
	// from SQLite's in what a transaction may be.
	Driver string
	// URL is a whole DSN, which wins over the fields below when set. A
	// libSQL server is addressed this way (http://host:8080), and it is how
	// a managed database's connection string is given.
	URL string `secret:"true"`

	Host     string
	Port     int
	Database string // the database name, or the file path for sqlite
	Username string
	Password string `secret:"true"`
	// Params are the driver's connection parameters, such as sslmode. They
	// are added to the DSN built from the fields, not to URL.
	Params map[string]string

	// Pool settings, applied to the *sql.DB the connector opens. Zero leaves
	// database/sql's own default.
	MaxOpenConns    int
	MaxIdleConns    int
	ConnMaxLifetime time.Duration
	ConnMaxIdleTime time.Duration

	// DisableStatementCache turns off the prepared-statement cache the ORM
	// keeps on this connection: DB_STATEMENT_CACHE=false. Turn it off behind
	// a connection pooler that cannot keep prepared statements — PgBouncer
	// in transaction mode before 1.21, or with max_prepared_statements = 0.
	//
	// Not on Postgres, where the ORM keeps no statement cache and pgx
	// prepares on each connection itself: DB_STATEMENT_CACHE or
	// DB_STATEMENT_CACHE_SIZE set on a Postgres connection is a
	// configuration problem.
	DisableStatementCache bool
	// StatementCacheSize is how many prepared statements the cache keeps:
	// DB_STATEMENT_CACHE_SIZE. Zero is the default, 64. Each is prepared on
	// every pool connection that runs it, so the server holds up to this
	// many times MaxOpenConns; MySQL caps the total across all clients at
	// max_prepared_stmt_count (16382 by default).
	StatementCacheSize int
}

// DefaultConfig is one SQLite connection, named sqlite, at
// ./storage/database.sqlite.
func DefaultConfig() Config {
	return Config{
		Default:     "sqlite",
		Connections: map[string]Connection{"sqlite": defaultConnection("sqlite")},
	}
}

// defaultConnection is a connection with the defaults for driver.
func defaultConnection(driver string) Connection {
	conn := Connection{Driver: driver}
	switch canonical(driver) {
	case migration.DriverSQLite:
		if !isLibSQL(driver) {
			conn.Database = "./storage/database.sqlite"
		}
	case migration.DriverMySQL:
		conn.Host, conn.Port, conn.Database, conn.Username = "localhost", 3306, "lemmego", "root"
		conn.MaxOpenConns, conn.MaxIdleConns, conn.ConnMaxLifetime = 100, 10, 2*time.Hour
	case migration.DriverPostgres:
		conn.Host, conn.Port, conn.Database = "localhost", 5432, "lemmego"
		// A local Postgres almost never serves TLS, so the default says
		// plainly not to ask for it — rather than leaving pgx to try TLS
		// first and fall back (sslmode=prefer), which would let a remote
		// database be reached in the clear without anybody having chosen
		// that. Set DB_SSLMODE wherever the database is not on this machine.
		conn.Params = map[string]string{"sslmode": "disable"}
		conn.MaxOpenConns, conn.MaxIdleConns, conn.ConnMaxLifetime = 100, 10, 2*time.Hour
	}
	return conn
}

// ConfigFromEnv reads one connection, named DB_CONNECTION, from DB_*.
//
// DB_CONNECTION is a name, not a driver: the scaffold names its connections
// sqlite, libsql, mysql and pgsql. When DB_DRIVER is unset the driver is the
// one that name implies (pgsql is postgres), and a name that implies none
// needs DB_DRIVER. When DB_CONNECTION is unset the name is the
// conventional one for DB_DRIVER, or sqlite.
func ConfigFromEnv(env *config.Env) Config {
	name, _ := env.Lookup("DB_CONNECTION")
	driver, _ := env.Lookup("DB_DRIVER")
	switch {
	case name == "" && driver == "":
		name, driver = "sqlite", "sqlite"
	case name == "":
		name = conventionalName(driver)
	case driver == "":
		driver = driverForName(name)
		if driver == "" {
			env.Problem("DB_DRIVER", fmt.Sprintf("required: DB_CONNECTION=%q names no driver; set DB_DRIVER to sqlite, libsql, mysql or postgres", name))
			driver = "sqlite"
		}
	}
	return Config{
		Default:     name,
		Connections: map[string]Connection{name: connectionFromEnv(env, "DB", driver)},
	}
}

// ConnectionFromEnv reads a connection from the variables named prefix_*:
// with "ANALYTICS_DB", ANALYTICS_DB_DRIVER, ANALYTICS_DB_URL,
// ANALYTICS_DB_HOST, _PORT, _DATABASE, _USERNAME, _PASSWORD, _PARAMS,
// _SSLMODE, _MAX_OPEN_CONNS, _MAX_IDLE_CONNS, _CONN_MAX_LIFETIME,
// _CONN_MAX_IDLE_TIME, _STATEMENT_CACHE and _STATEMENT_CACHE_SIZE. An unset
// driver is sqlite.
//
// The defaults follow the driver: port 5432 or 3306, host localhost, database
// lemmego (./storage/database.sqlite for sqlite), user root on MySQL, and on
// Postgres sslmode=disable and a pool of 100 open, 10 idle, recycled every
// two hours.
func ConnectionFromEnv(env *config.Env, prefix string) Connection {
	return connectionFromEnv(env, prefix, "sqlite")
}

func connectionFromEnv(env *config.Env, prefix, fallbackDriver string) Connection {
	key := func(name string) string { return prefix + "_" + name }

	driver := env.String(key("DRIVER"), fallbackDriver)
	if _, ok := migration.NormaliseDialect(driver); !ok && !isSQLServer(driver) {
		env.Problem(key("DRIVER"), "not a supported driver; use sqlite, libsql, mysql or postgres")
	}
	conn := defaultConnection(driver)

	conn.URL = env.String(key("URL"), conn.URL)
	conn.Host = env.String(key("HOST"), conn.Host)
	conn.Port = env.Int(key("PORT"), conn.Port)
	conn.Database = env.String(key("DATABASE"), conn.Database)
	conn.Username = env.String(key("USERNAME"), conn.Username)
	conn.Password = env.String(key("PASSWORD"), conn.Password)

	if params := env.Value(key("PARAMS"), map[string]string(nil), config.ParseQuery); len(params) > 0 {
		if conn.Params == nil {
			conn.Params = map[string]string{}
		}
		for name, value := range params {
			conn.Params[name] = value
		}
	}
	// DB_SSLMODE wins over an sslmode in DB_PARAMS: it is the more specific
	// of the two. It means something only to Postgres.
	if mode, ok := env.Lookup(key("SSLMODE")); ok && canonical(driver) == migration.DriverPostgres {
		if conn.Params == nil {
			conn.Params = map[string]string{}
		}
		conn.Params["sslmode"] = mode
	}

	conn.MaxOpenConns = env.Int(key("MAX_OPEN_CONNS"), conn.MaxOpenConns)
	conn.MaxIdleConns = env.Int(key("MAX_IDLE_CONNS"), conn.MaxIdleConns)
	conn.ConnMaxLifetime = env.Duration(key("CONN_MAX_LIFETIME"), conn.ConnMaxLifetime)
	conn.ConnMaxIdleTime = env.Duration(key("CONN_MAX_IDLE_TIME"), conn.ConnMaxIdleTime)

	conn.DisableStatementCache = !env.Bool(key("STATEMENT_CACHE"), true)
	conn.StatementCacheSize = env.Int(key("STATEMENT_CACHE_SIZE"), conn.StatementCacheSize)
	if value, ok := env.Lookup(key("STATEMENT_CACHE_SIZE")); ok {
		if n, err := strconv.Atoi(strings.TrimSpace(value)); err == nil && n == 0 {
			env.Problem(key("STATEMENT_CACHE_SIZE"), "0 is not a size; to turn the cache off, set "+key("STATEMENT_CACHE")+"=false")
		}
	}
	// On Postgres the ORM keeps no statement cache: pgx prepares and caches
	// every statement with arguments on each connection itself. A setting
	// that does nothing is refused rather than ignored, so nobody believes
	// it turned something off behind a pooler.
	if canonical(driver) == migration.DriverPostgres {
		for _, name := range []string{key("STATEMENT_CACHE"), key("STATEMENT_CACHE_SIZE")} {
			if env.Has(name) {
				env.Problem(name, "does nothing on Postgres, where pgx prepares and caches statements on each connection itself; remove it (behind a pooler that cannot keep prepared statements, set default_query_exec_mode=exec in "+key("PARAMS")+")")
			}
		}
	}
	return conn
}

// Validate reports a configuration no connector can open: a default naming
// no connection, an unsupported driver, a connection with neither a database
// nor a URL, a port out of range or a negative pool size.
func (c *Config) Validate() error {
	var problems config.Problems
	if _, ok := c.Connections[c.Default]; !ok {
		problems = append(problems, config.Problem{Key: "DB_CONNECTION", Value: c.Default,
			Reason: "names no configured connection; the connections are " + strings.Join(c.names(), ", ")})
	}
	for _, name := range c.names() {
		conn := c.Connections[name]
		if err := conn.Validate(); err != nil {
			for _, p := range config.AsProblems(err, "") {
				if name != c.Default || p.Key == "" {
					p.Reason = fmt.Sprintf("connection %q: %s", name, p.Reason)
				}
				problems = append(problems, p)
			}
		}
	}
	if len(problems) == 0 {
		return nil
	}
	return problems
}

func (c *Config) names() []string {
	names := make([]string, 0, len(c.Connections))
	for name := range c.Connections {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// Validate reports a connection that cannot be opened. Problems are keyed on
// the DB_* variable that would fix them.
func (c Connection) Validate() error {
	var problems config.Problems
	add := func(key, value, reason string) {
		problems = append(problems, config.Problem{Key: key, Value: value, Reason: reason})
	}
	if _, ok := migration.NormaliseDialect(c.Driver); !ok && !isSQLServer(c.Driver) {
		add("DB_DRIVER", c.Driver, "not a supported driver; use sqlite, libsql, mysql or postgres")
	}
	switch {
	case isLibSQL(c.Driver) && c.URL == "":
		add("DB_URL", "", "required for libsql: a libSQL server is addressed by URL, such as http://127.0.0.1:8080")
	case c.URL == "" && c.Database == "":
		add("DB_DATABASE", "", "required and not set (or set DB_URL)")
	}
	if c.Port < 0 || c.Port > 65535 {
		add("DB_PORT", strconv.Itoa(c.Port), "not a port; use 1 to 65535")
	}
	if c.MaxOpenConns < 0 {
		add("DB_MAX_OPEN_CONNS", strconv.Itoa(c.MaxOpenConns), "must not be negative")
	}
	if c.MaxIdleConns < 0 {
		add("DB_MAX_IDLE_CONNS", strconv.Itoa(c.MaxIdleConns), "must not be negative")
	}
	if c.ConnMaxLifetime < 0 {
		add("DB_CONN_MAX_LIFETIME", c.ConnMaxLifetime.String(), "must not be negative")
	}
	if c.ConnMaxIdleTime < 0 {
		add("DB_CONN_MAX_IDLE_TIME", c.ConnMaxIdleTime.String(), "must not be negative")
	}
	if c.StatementCacheSize < 0 {
		add("DB_STATEMENT_CACHE_SIZE", strconv.Itoa(c.StatementCacheSize), "must not be negative; to turn the cache off, set DB_STATEMENT_CACHE=false")
	}
	if len(problems) == 0 {
		return nil
	}
	return problems
}

// DSN is the data source name database/sql opens: URL when it is set, and
// otherwise one built from the fields — a sqlite file: path, a MySQL
// user:pass@tcp(host:port)/db, or Postgres keyword=value pairs, each with
// Params appended.
//
// It is the one DSN builder: ormconnector opens it, `migrate` migrates it and
// apptest creates its scratch databases beside it, so the three cannot
// disagree about which database a setting names.
func (c Connection) DSN() (string, error) {
	if c.URL != "" {
		return c.URL, nil
	}
	if isLibSQL(c.Driver) {
		return "", errors.New("a libsql connection needs a URL (DB_URL): a libSQL server is addressed as http://host:8080, not by host and database")
	}
	dialect, ok := migration.NormaliseDialect(c.Driver)
	if !ok {
		return "", fmt.Errorf("unsupported driver %q; use sqlite, libsql, mysql or postgres", c.Driver)
	}
	source := migration.DataSource{
		Driver:   dialect,
		Host:     c.Host,
		Username: c.Username,
		Password: c.Password,
		Name:     c.Database,
		Params:   EncodeParams(c.Params),
	}
	if c.Port > 0 {
		source.Port = strconv.Itoa(c.Port)
	}
	return source.String()
}

// GPA is the connection as a gpa.Config, for the GPA providers and the GORM
// and Bun connectors. An sslmode other than disable turns SSL on.
func (c Connection) GPA() gpa.Config {
	cfg := gpa.Config{
		Driver:          c.Driver,
		ConnectionURL:   c.URL,
		Host:            c.Host,
		Port:            c.Port,
		Database:        c.Database,
		Username:        c.Username,
		Password:        c.Password,
		MaxOpenConns:    c.MaxOpenConns,
		MaxIdleConns:    c.MaxIdleConns,
		ConnMaxLifetime: c.ConnMaxLifetime,
		ConnMaxIdleTime: c.ConnMaxIdleTime,
	}
	if len(c.Params) > 0 {
		cfg.Options = make(map[string]any, len(c.Params))
		for name, value := range c.Params {
			cfg.Options[name] = value
		}
	}
	if mode := c.Params["sslmode"]; mode != "" && mode != "disable" {
		cfg.SSL = gpa.SSLConfig{Enabled: true, Mode: mode}
	}
	return cfg
}

// EncodeParams renders params as name=value pairs joined by "&", sorted by
// name so the DSN is the same on every run. Values are not escaped: the
// builders split on "&" and the Postgres keyword form reads them as written.
func EncodeParams(params map[string]string) string {
	if len(params) == 0 {
		return ""
	}
	names := make([]string, 0, len(params))
	for name := range params {
		names = append(names, name)
	}
	slices.Sort(names)
	pairs := make([]string, 0, len(names))
	for _, name := range names {
		pairs = append(pairs, name+"="+params[name])
	}
	return strings.Join(pairs, "&")
}

// Canonical is the dialect a driver name generates DDL for: sqlite, mysql or
// postgres, or "" for one it does not know. libsql is sqlite.
func Canonical(driver string) string { return canonical(driver) }

func canonical(driver string) string {
	dialect, _ := migration.NormaliseDialect(driver)
	return dialect
}

func isLibSQL(driver string) bool { return strings.EqualFold(strings.TrimSpace(driver), "libsql") }

// isSQLServer is accepted for the GORM connector, which can open it; the
// others refuse it when they open.
func isSQLServer(driver string) bool {
	switch strings.ToLower(strings.TrimSpace(driver)) {
	case "sqlserver", "mssql":
		return true
	}
	return false
}

// driverForName is the driver a conventional connection name implies, or ""
// for a name that implies none.
func driverForName(name string) string {
	switch strings.ToLower(name) {
	case "sqlite", "sqlite3":
		return "sqlite"
	case "libsql":
		return "libsql"
	case "mysql", "mariadb":
		return "mysql"
	case "pgsql", "postgres", "postgresql", "pgx":
		return "postgres"
	case "sqlserver", "mssql":
		return "sqlserver"
	}
	return ""
}

// conventionalName is the connection name the scaffold gives driver.
func conventionalName(driver string) string {
	switch {
	case isLibSQL(driver):
		return "libsql"
	case canonical(driver) == migration.DriverPostgres:
		return "pgsql"
	case canonical(driver) != "":
		return canonical(driver)
	}
	return strings.ToLower(driver)
}
