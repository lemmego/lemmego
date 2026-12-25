package dbconfig_test

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"lemmego.org/config"
	"lemmego.org/db/dbconfig"
)

func problems(t *testing.T, env *config.Env) config.Problems {
	t.Helper()
	err := env.Err()
	if err == nil {
		return nil
	}
	var ps config.Problems
	if !errors.As(err, &ps) {
		t.Fatalf("Err() = %T, want config.Problems", err)
	}
	return ps
}

// With nothing set, the application has a SQLite database where the scaffold
// puts one, rather than no database at all.
func TestConfigFromEnvDefaultsToSQLite(t *testing.T) {
	env := config.MapEnv(nil)
	cfg := dbconfig.ConfigFromEnv(env)
	if ps := problems(t, env); ps != nil {
		t.Fatalf("problems: %v", ps)
	}
	if cfg.Default != "sqlite" {
		t.Fatalf("Default = %q", cfg.Default)
	}
	conn := cfg.Connections["sqlite"]
	if conn.Driver != "sqlite" || conn.Database != "./storage/database.sqlite" {
		t.Errorf("connection = %+v", conn)
	}
	if !reflect.DeepEqual(cfg, dbconfig.DefaultConfig()) {
		t.Errorf("ConfigFromEnv with nothing set = %+v, DefaultConfig = %+v", cfg, dbconfig.DefaultConfig())
	}
}

// DB_CONNECTION is a name; pgsql implies postgres, and the postgres defaults
// — port, sslmode=disable, the pool the scaffold sized — follow from it.
func TestConfigFromEnvReadsAPostgresConnection(t *testing.T) {
	env := config.MapEnv(map[string]string{
		"DB_CONNECTION":        "pgsql",
		"DB_HOST":              "db.internal",
		"DB_DATABASE":          "shop",
		"DB_USERNAME":          "ada",
		"DB_PASSWORD":          "s3cret",
		"DB_PARAMS":            "connect_timeout=5&application_name=shop",
		"DB_MAX_OPEN_CONNS":    "7",
		"DB_MAX_IDLE_CONNS":    "3",
		"DB_CONN_MAX_LIFETIME": "15m",
	})
	cfg := dbconfig.ConfigFromEnv(env)
	if ps := problems(t, env); ps != nil {
		t.Fatalf("problems: %v", ps)
	}
	want := dbconfig.Connection{
		Driver: "postgres", Host: "db.internal", Port: 5432, Database: "shop",
		Username: "ada", Password: "s3cret",
		Params:       map[string]string{"sslmode": "disable", "connect_timeout": "5", "application_name": "shop"},
		MaxOpenConns: 7, MaxIdleConns: 3, ConnMaxLifetime: 15 * time.Minute,
	}
	if cfg.Default != "pgsql" || !reflect.DeepEqual(cfg.Connections["pgsql"], want) {
		t.Fatalf("config = %+v\nwant pgsql: %+v", cfg, want)
	}
	if err := cfg.Validate(); err != nil {
		t.Errorf("Validate: %v", err)
	}
}

// DB_SSLMODE is the more specific of the two places sslmode can be given.
func TestSSLModeWinsOverParams(t *testing.T) {
	env := config.MapEnv(map[string]string{
		"DB_DRIVER": "postgres", "DB_PARAMS": "sslmode=prefer", "DB_SSLMODE": "verify-full",
	})
	conn := dbconfig.ConfigFromEnv(env).Connections["pgsql"]
	if conn.Params["sslmode"] != "verify-full" {
		t.Errorf("sslmode = %q", conn.Params["sslmode"])
	}
	if gpa := conn.GPA(); !gpa.SSL.Enabled || gpa.SSL.Mode != "verify-full" {
		t.Errorf("GPA().SSL = %+v", gpa.SSL)
	}
}

// Every unreadable variable is reported, each against its own key, and the
// build carries on with the defaults.
func TestUnreadableValuesAreProblems(t *testing.T) {
	env := config.MapEnv(map[string]string{
		"DB_CONNECTION":        "pgsql",
		"DB_PORT":              "54x2",
		"DB_PARAMS":            "%zz",
		"DB_MAX_OPEN_CONNS":    "lots",
		"DB_CONN_MAX_LIFETIME": "2",
	})
	cfg := dbconfig.ConfigFromEnv(env)
	got := map[string]bool{}
	for _, p := range problems(t, env) {
		got[p.Key] = true
	}
	for _, key := range []string{"DB_PORT", "DB_PARAMS", "DB_MAX_OPEN_CONNS", "DB_CONN_MAX_LIFETIME"} {
		if !got[key] {
			t.Errorf("no problem reported for %s; got %v", key, got)
		}
	}
	if port := cfg.Connections["pgsql"].Port; port != 5432 {
		t.Errorf("an unreadable port left %d, want the default 5432", port)
	}
}

// A connection name that implies no driver needs DB_DRIVER, and an unknown
// driver is named as such.
func TestADriverIsRequiredAndKnown(t *testing.T) {
	env := config.MapEnv(map[string]string{"DB_CONNECTION": "main"})
	dbconfig.ConfigFromEnv(env)
	ps := problems(t, env)
	if len(ps) != 1 || ps[0].Key != "DB_DRIVER" || !strings.Contains(ps[0].Reason, `"main"`) {
		t.Errorf("problems = %v, want one about DB_DRIVER naming main", ps)
	}

	env = config.MapEnv(map[string]string{"DB_DRIVER": "oracle"})
	dbconfig.ConfigFromEnv(env)
	ps = problems(t, env)
	if len(ps) != 1 || ps[0].Key != "DB_DRIVER" || ps[0].Value != "oracle" {
		t.Errorf("problems = %v, want one about DB_DRIVER=oracle", ps)
	}
}

// A second connection is read from a prefix of its own.
func TestConnectionFromEnvReadsAPrefix(t *testing.T) {
	env := config.MapEnv(map[string]string{
		"DB_HOST":              "primary",
		"ANALYTICS_DB_DRIVER":  "mysql",
		"ANALYTICS_DB_HOST":    "replica",
		"ANALYTICS_DB_PORT":    "3307",
		"ANALYTICS_DB_SSLMODE": "require", // Postgres only; ignored here
	})
	conn := dbconfig.ConnectionFromEnv(env, "ANALYTICS_DB")
	if ps := problems(t, env); ps != nil {
		t.Fatalf("problems: %v", ps)
	}
	if conn.Driver != "mysql" || conn.Host != "replica" || conn.Port != 3307 || conn.Username != "root" || conn.Database != "lemmego" {
		t.Errorf("connection = %+v", conn)
	}
	if _, ok := conn.Params["sslmode"]; ok {
		t.Errorf("a MySQL connection took sslmode: %v", conn.Params)
	}
}

func TestValidateRefusesWhatNoConnectorCanOpen(t *testing.T) {
	for _, tc := range []struct {
		name string
		cfg  dbconfig.Config
		key  string
	}{
		{"default names nothing", dbconfig.Config{Default: "x", Connections: map[string]dbconfig.Connection{}}, "DB_CONNECTION"},
		{"libsql without a url", dbconfig.Config{Default: "l", Connections: map[string]dbconfig.Connection{"l": {Driver: "libsql"}}}, "DB_URL"},
		{"no database", dbconfig.Config{Default: "p", Connections: map[string]dbconfig.Connection{"p": {Driver: "postgres", Host: "h"}}}, "DB_DATABASE"},
		{"negative pool", dbconfig.Config{Default: "s", Connections: map[string]dbconfig.Connection{"s": {Driver: "sqlite", Database: "a", MaxOpenConns: -1}}}, "DB_MAX_OPEN_CONNS"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.cfg.Validate()
			var ps config.Problems
			if !errors.As(err, &ps) || len(ps) == 0 || ps[0].Key != tc.key {
				t.Errorf("Validate() = %v, want a problem with %s", err, tc.key)
			}
		})
	}
}

// DSN is the one builder: a URL wins, and otherwise the fields and Params
// become the driver's own form.
func TestDSN(t *testing.T) {
	for _, tc := range []struct {
		name string
		conn dbconfig.Connection
		want string
	}{
		{"url wins", dbconfig.Connection{Driver: "postgres", URL: "postgres://u@h/d", Host: "ignored", Database: "x"}, "postgres://u@h/d"},
		{"postgres", dbconfig.Connection{Driver: "pgsql", Host: "h", Port: 5433, Database: "d", Username: "u", Params: map[string]string{"sslmode": "disable", "connect_timeout": "5"}},
			"host=h port=5433 user=u dbname=d connect_timeout=5 sslmode=disable"},
		{"mysql", dbconfig.Connection{Driver: "mysql", Host: "h", Port: 3306, Database: "d", Username: "root", Password: "p", Params: map[string]string{"parseTime": "true"}},
			"root:p@tcp(h:3306)/d?parseTime=true"},
		{"sqlite", dbconfig.Connection{Driver: "sqlite3", Database: "./app.db"}, "file:./app.db?"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.conn.DSN()
			if err != nil || got != tc.want {
				t.Errorf("DSN() = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
	if _, err := (dbconfig.Connection{Driver: "libsql", Database: "x"}).DSN(); err == nil {
		t.Error("a libsql connection without a URL got a DSN; it would be a local file")
	}
}

// The statement cache is on unless DB_STATEMENT_CACHE says otherwise, and its
// size is read from DB_STATEMENT_CACHE_SIZE.
func TestConfigFromEnvReadsTheStatementCache(t *testing.T) {
	for _, tc := range []struct {
		name     string
		env      map[string]string
		disabled bool
		size     int
		problem  string
	}{
		{name: "unset", env: nil},
		{name: "present but empty is unset", env: map[string]string{"DB_STATEMENT_CACHE": "", "DB_STATEMENT_CACHE_SIZE": ""}},
		{name: "off", env: map[string]string{"DB_STATEMENT_CACHE": "false"}, disabled: true},
		{name: "off, as no", env: map[string]string{"DB_STATEMENT_CACHE": "no"}, disabled: true},
		{name: "on", env: map[string]string{"DB_STATEMENT_CACHE": "true"}},
		{name: "sized", env: map[string]string{"DB_STATEMENT_CACHE_SIZE": "200"}, size: 200},
		{name: "not a boolean", env: map[string]string{"DB_STATEMENT_CACHE": "sometimes"}, problem: "DB_STATEMENT_CACHE"},
		{name: "zero is not off", env: map[string]string{"DB_STATEMENT_CACHE_SIZE": "0"}, problem: "DB_STATEMENT_CACHE_SIZE"},
		{name: "not a number", env: map[string]string{"DB_STATEMENT_CACHE_SIZE": "lots"}, problem: "DB_STATEMENT_CACHE_SIZE"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := config.MapEnv(tc.env)
			cfg := dbconfig.ConfigFromEnv(env)
			ps := problems(t, env)
			if tc.problem != "" {
				if len(ps) != 1 || ps[0].Key != tc.problem {
					t.Fatalf("problems %v, want exactly one about %s", ps, tc.problem)
				}
				return
			}
			if ps != nil {
				t.Fatalf("problems: %v", ps)
			}
			conn := cfg.Connections[cfg.Default]
			if conn.DisableStatementCache != tc.disabled || conn.StatementCacheSize != tc.size {
				t.Fatalf("DisableStatementCache=%v StatementCacheSize=%d, want %v and %d",
					conn.DisableStatementCache, conn.StatementCacheSize, tc.disabled, tc.size)
			}
		})
	}

	t.Run("a negative size fails validation", func(t *testing.T) {
		env := config.MapEnv(map[string]string{"DB_STATEMENT_CACHE_SIZE": "-5"})
		cfg := dbconfig.ConfigFromEnv(env)
		err := cfg.Validate()
		if err == nil || !strings.Contains(err.Error(), "DB_STATEMENT_CACHE_SIZE") {
			t.Fatalf("Validate() = %v, want a problem with DB_STATEMENT_CACHE_SIZE", err)
		}
	})
}

// pgx prepares and caches statements on each Postgres connection itself and
// the ORM keeps no cache of its own there, so a statement-cache setting on a
// Postgres connection would do nothing. Set, it is refused rather than
// ignored; unset, or present and empty, is fine.
func TestStatementCacheSettingsAreRefusedOnPostgres(t *testing.T) {
	for _, tc := range []struct {
		name    string
		env     map[string]string
		problem string
	}{
		{name: "unset", env: map[string]string{"DB_CONNECTION": "pgsql"}},
		{name: "present but empty", env: map[string]string{"DB_CONNECTION": "pgsql", "DB_STATEMENT_CACHE": " ", "DB_STATEMENT_CACHE_SIZE": ""}},
		{name: "cache off", env: map[string]string{"DB_CONNECTION": "pgsql", "DB_STATEMENT_CACHE": "false"}, problem: "DB_STATEMENT_CACHE"},
		{name: "cache on", env: map[string]string{"DB_DRIVER": "postgres", "DB_STATEMENT_CACHE": "true"}, problem: "DB_STATEMENT_CACHE"},
		{name: "size", env: map[string]string{"DB_CONNECTION": "pgsql", "DB_STATEMENT_CACHE_SIZE": "200"}, problem: "DB_STATEMENT_CACHE_SIZE"},
		{name: "mysql keeps its cache", env: map[string]string{"DB_CONNECTION": "mysql", "DB_STATEMENT_CACHE_SIZE": "200"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := config.MapEnv(tc.env)
			dbconfig.ConfigFromEnv(env)
			ps := problems(t, env)
			if tc.problem == "" {
				if ps != nil {
					t.Fatalf("problems: %v", ps)
				}
				return
			}
			if len(ps) != 1 || ps[0].Key != tc.problem || !strings.Contains(ps[0].Reason, "pgx") {
				t.Fatalf("problems %v, want exactly one about %s that names pgx", ps, tc.problem)
			}
		})
	}

	t.Run("a prefixed connection too", func(t *testing.T) {
		env := config.MapEnv(map[string]string{"ANALYTICS_DB_DRIVER": "pgsql", "ANALYTICS_DB_STATEMENT_CACHE_SIZE": "10"})
		dbconfig.ConnectionFromEnv(env, "ANALYTICS_DB")
		ps := problems(t, env)
		if len(ps) != 1 || ps[0].Key != "ANALYTICS_DB_STATEMENT_CACHE_SIZE" {
			t.Fatalf("problems %v, want one about ANALYTICS_DB_STATEMENT_CACHE_SIZE", ps)
		}
	})
}
