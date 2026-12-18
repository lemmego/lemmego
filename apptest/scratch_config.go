package apptest

import (
	"net/url"
	"strings"

	"lemmego.org/app"
	"lemmego.org/config"
	"lemmego.org/db"
	"lemmego.org/db/dbconfig"
	"lemmego.org/migration"
)

// The scratch options act on the application's resolved *db.Config, as an
// optional override (app.WithOptionalOverride): when the connector resolves
// the configuration in the configure phase, the override reads the
// connection the application is about to open — exactly that one, from the
// same DB_* variables and Configure hook — creates the scratch database
// beside it, migrates it, and points the connection's Database (and URL, if
// it has one) at it.
//
// Nothing is rewritten anywhere else. The *db.Config is this App's own, built
// for it by its own configure phase, so two Apps in one process — parallel or
// not — never see each other's scratch databases, and there is nothing to
// restore when the test ends.

// scratchOverride is the override New registers for whichever scratch option
// the test chose.
//
// The configure phase applies overrides again when a second provider resolves
// *db.Config with a Configure hook of its own, so the scratch database is set
// up once and the same rewrite repeated after that.
func (a *App) scratchOverride(o *options) app.OptFunc {
	var pointed func(cfg *db.Config)
	return app.WithOptionalOverride(func(cfg *db.Config) {
		a.t.Helper()
		if pointed == nil {
			switch {
			case o.serverScratch:
				pointed = a.setUpServerScratch(o, cfg)
			case o.sqlite:
				pointed = a.setUpSQLite(o, cfg)
			case o.libsql:
				pointed = a.setUpLibSQL(o, cfg)
			}
		}
		if pointed != nil {
			pointed(cfg)
		}
	})
}

// scratchConfigLoader resolves *db.Config when nothing earlier in the
// provider list did — a test that asks for a scratch database and registers
// no connector, to migrate one and open it itself. Listed last, so when a
// connector did resolve it this returns the same configuration and changes
// nothing.
type scratchConfigLoader struct{}

func (scratchConfigLoader) LoadConfig(c *app.ConfigContext) {
	app.ResolveConfig(c, "db", db.ConfigFromEnv, nil)
}

func (scratchConfigLoader) Provide(*app.ProviderContext) error { return nil }

// selectedConnection is the connection the application opens — the one
// cfg.Default names — refusing a configuration that names none.
func selectedConnection(t testingT, cfg *db.Config, option string) (string, db.ConnectionConfig, bool) {
	t.Helper()
	if cfg == nil {
		t.Fatalf("apptest: %s found no database configuration", option)
		return "", db.ConnectionConfig{}, false
	}
	conn, ok := cfg.Connections[cfg.Default]
	if !ok {
		t.Fatalf("apptest: %s: DB_CONNECTION=%q names no configured connection; under a test binary DB_* come from %s or apptest.WithEnv",
			option, cfg.Default, config.DotEnvTestFile)
		return "", db.ConnectionConfig{}, false
	}
	return cfg.Default, conn, true
}

// serverConnection is the connection WithScratchDB makes a database beside:
// its name, its configuration and its dialect, which must be Postgres or
// MySQL.
func serverConnection(t testingT, cfg *db.Config) (string, db.ConnectionConfig, string, bool) {
	t.Helper()
	name, conn, ok := selectedConnection(t, cfg, "WithScratchDB")
	if !ok {
		return "", conn, "", false
	}
	driver := dbconfig.Canonical(conn.Driver)
	if (driver != migration.DriverPostgres && driver != migration.DriverMySQL) || strings.EqualFold(conn.Driver, DriverLibSQL) {
		t.Fatalf("apptest: connection %q has driver %q; scratch databases are implemented for postgres and mysql", name, conn.Driver)
		return "", conn, "", false
	}
	return name, conn, driver, true
}

// serverDSN is the DSN conn opens, in the form this package's drivers take:
// lib/pq reads both of Postgres's forms, and a MySQL URL is turned into the
// driver's own user:pass@tcp(host)/db with parseTime asked for unless the
// connection says otherwise, as the ORM connector does.
func serverDSN(t testingT, name, driver string, conn db.ConnectionConfig) string {
	t.Helper()
	if driver == migration.DriverMySQL && conn.URL == "" {
		if _, set := conn.Params["parseTime"]; !set {
			params := map[string]string{"parseTime": "true"}
			for key, value := range conn.Params {
				params[key] = value
			}
			conn.Params = params
		}
	}
	dsn, err := conn.DSN()
	if err != nil {
		t.Fatalf("apptest: connection %q: %v; under a test binary DB_* come from %s or apptest.WithEnv", name, err, config.DotEnvTestFile)
		return ""
	}
	if driver == migration.DriverMySQL {
		rewritten, err := mysqlDSN(dsn, "")
		if err != nil {
			t.Fatalf("apptest: connection %q: %v", name, err)
			return ""
		}
		return rewritten
	}
	return dsn
}

// pointAt points the selected connection at database, keeping everything
// else — host, role, password, sslmode and the rest are the application's
// own, because that is where the scratch database was made. A connection
// that names its server with a URL has the URL pointed there too, or the
// connector, which prefers the URL, would open the configured database and
// the test would write to it.
func pointAt(t testingT, cfg *db.Config, driver, database string) {
	t.Helper()
	conn := cfg.Connections[cfg.Default]
	conn.Database = database
	if conn.URL != "" {
		rewritten, err := urlForDatabase(driver, conn.URL, database)
		if err != nil {
			t.Fatalf("apptest: connection %q url: %v", cfg.Default, err)
			return
		}
		conn.URL = rewritten
	}
	cfg.Connections[cfg.Default] = conn
}

// urlForDatabase points a connection's URL at database, keeping its form.
func urlForDatabase(driver, raw, database string) (string, error) {
	switch driver {
	case migration.DriverMySQL:
		return mysqlURL(raw, database)
	case migration.DriverPostgres:
		if parsed, err := url.Parse(raw); err == nil && (parsed.Scheme == "postgres" || parsed.Scheme == "postgresql") {
			parsed.Path = "/" + database
			return parsed.String(), nil
		}
		return dsnForDatabase(raw, database), nil
	}
	return raw, nil
}
