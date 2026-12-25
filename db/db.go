// Package db declares the seam between whatever opened the application's SQL
// connection and every framework package that needs to store something in it.
//
// Use it when a package needs its own tables and cannot know which SQL layer
// the application chose. The service container keys on a concrete type, so
// resolving "the database" would mean naming *orm.DB, *gorm.DB or *bun.DB at
// compile time; the GPA registry keys on a vendor string, is off by default,
// and cannot hand out a repository through an interface. Without this seam the
// remaining option is to re-derive a DSN from configuration and open a second
// pool, which silently puts the package on a different database from the rest
// of the application.
//
// Exactly one connector registers a Connection during bootstrap; everything
// else asks Resolve. An application with no database at all is normal and
// supported: Resolve reports false and nothing panics.
//
// The seam is narrow on purpose. It answers "which pool, and what dialect",
// and nothing else. Quoting, upserts and RETURNING belong to orm.Dialect and
// to the queue's own dialect layer; unifying them here would turn this into a
// SQL-generation library.
package db

import (
	"database/sql"
	"fmt"
	"strconv"
	"strings"

	"lemmego.org/app"
	"lemmego.org/config"
	"lemmego.org/db/dbconfig"
	"lemmego.org/db/sqlbind"
)

// Dialect names a SQL flavour, normalised away from the many spellings that
// appear in configuration and in driver registration.
type Dialect string

const (
	// DialectUnknown means the connector opened something this package does
	// not name. It is a real state, not an error: a caller writing
	// dialect-sensitive SQL must handle it rather than assume a default.
	DialectUnknown Dialect = ""

	SQLite    Dialect = "sqlite"
	MySQL     Dialect = "mysql"
	Postgres  Dialect = "postgres"
	SQLServer Dialect = "sqlserver"
)

// Connection is the application's SQL connection, whichever ORM opened it.
//
// A Connection is borrowed, never owned. The connector that registered it
// closes the pool during shutdown, so callers must not call Close on the
// value returned by SQLDB.
type Connection interface {
	// SQLDB returns the live pool. It is never nil for a registered
	// Connection.
	SQLDB() *sql.DB

	// Dialect reports the SQL flavour, or DialectUnknown when the connector
	// opened something this package does not name.
	Dialect() Dialect

	// Name is the name in Config.Connections that this connection was
	// built from ("sqlite", "pgsql", ...). It is for diagnostics and for
	// reading connection-scoped configuration, not for routing: there is one
	// connection, and this reports which one it is.
	Name() string
}

func init() {
	app.ProvidedBy[Connection]("a database connector — &ormconnector.Provider{} (lemmego.org/connectors/orm), " +
		"&gormconnector.Provider{} (lemmego.org/connectors/gorm) or &bunconnector.Provider{} (lemmego.org/connectors/bun)")
}

// Resolve returns the application's SQL connection when one is registered.
//
// Reporting false is the ordinary answer for a project scaffolded without a
// database, not a failure. A caller that cannot work without one should say
// so with an error naming the fix, rather than dereferencing the zero value.
func Resolve(a app.App) (Connection, bool) {
	return app.Lookup[Connection](a)
}

// Has reports whether the application has a SQL connection.
func Has(a app.App) bool {
	_, ok := Resolve(a)
	return ok
}

// Register makes c the application's connection, reporting whether it did.
//
// The first connector to register wins and a later one is ignored, so an
// application that deliberately wires two connectors — one ORM for its own
// models, another for a legacy schema — boots with a deterministic answer
// instead of a panic. The rule is that the first connector listed in
// LoadProviders owns the seam, which matches the order providers already run
// in. Connectors call this at the end of Provide.
func Register(p *app.ProviderContext, c Connection) (bool, error) {
	return p.RegisterIfAbsent[Connection](c)
}

// ParseDialect normalises the driver spellings that appear in configuration
// and in driver registration onto a Dialect, reporting whether it recognised
// the name. An unrecognised name yields DialectUnknown.
func ParseDialect(driver string) (Dialect, bool) {
	switch strings.ToLower(strings.TrimSpace(driver)) {
	case "sqlite", "sqlite3", "libsql":
		// libSQL is a fork of SQLite, so its SQL, its placeholders and its
		// DDL are SQLite's — which is all a Dialect describes. Where it
		// differs is capability: its Go driver refuses a read-only
		// transaction, and that belongs on orm.Dialect (orm.LibSQL()), not
		// here. A separate Dialect const would make every consumer that
		// already handles SQLite correctly refuse it for no reason.
		return SQLite, true
	case "mysql", "mariadb":
		return MySQL, true
	case "postgres", "postgresql", "pgsql", "pgx":
		return Postgres, true
	case "sqlserver", "mssql":
		return SQLServer, true
	}
	return DialectUnknown, false
}

// Placeholder renders the nth (1-based) bind parameter for d.
//
// PostgreSQL numbers its parameters and the others do not. This is the one
// piece of dialect-specific SQL that every raw-SQL consumer needs, and the
// only reason a small package writing one INSERT would otherwise have to
// import a whole ORM.
func Placeholder(d Dialect, n int) string {
	if d == Postgres {
		return "$" + strconv.Itoa(n)
	}
	return "?"
}

// Rebind rewrites hand-written SQL written with ? placeholders for d, the
// way the ORM's Raw and Exec do: $1, $2, … on PostgreSQL and ? elsewhere,
// nothing inside a string, a quoted name or a comment touched, ?? written as
// a literal ? (PostgreSQL's jsonb operators), and an InList argument spread
// into one placeholder per value. It returns the arguments to bind with the
// statement — the same slice unless a list was spread — and refuses a
// statement whose placeholders and arguments differ in number. See
// lemmego.org/db/sqlbind for the rules.
//
//	query, args, err := db.Rebind(conn.Dialect(), "DELETE FROM jobs WHERE id IN (?)", db.InList(ids))
//	_, err = conn.SQLDB().ExecContext(ctx, query, args...)
func Rebind(d Dialect, query string, args ...any) (string, []any, error) {
	flavor := sqlbind.SQLite
	switch d {
	case Postgres:
		flavor = sqlbind.Postgres
	case MySQL:
		flavor = sqlbind.MySQL
	}
	return sqlbind.Rebind(flavor, query, args)
}

// InList is an argument standing for a list of values, for an IN list in
// SQL passed to Rebind.
func InList[T any](values []T) sqlbind.List { return sqlbind.ListOf(values) }

// Config is the application's SQL connections, resolved in the configure
// phase from DB_* by whichever connector is registered and published as
// *db.Config:
//
//	cfg := app.Get[*db.Config](a)
//	conn := cfg.Connections[cfg.Default]
//
// See dbconfig.Config, which this is.
type Config = dbconfig.Config

// ConnectionConfig is one configured SQL connection: driver, address,
// credentials, parameters and pool. It is the configuration a Connection is
// opened from, and dbconfig.Connection is what it is.
type ConnectionConfig = dbconfig.Connection

// DefaultConfig is one SQLite connection, named sqlite, at
// ./storage/database.sqlite.
func DefaultConfig() Config { return dbconfig.DefaultConfig() }

// ConfigFromEnv reads one connection, named DB_CONNECTION, from DB_DRIVER,
// DB_URL, DB_HOST, DB_PORT, DB_DATABASE, DB_USERNAME, DB_PASSWORD, DB_PARAMS,
// DB_SSLMODE, DB_MAX_OPEN_CONNS, DB_MAX_IDLE_CONNS, DB_CONN_MAX_LIFETIME,
// DB_CONN_MAX_IDLE_TIME, DB_STATEMENT_CACHE and DB_STATEMENT_CACHE_SIZE. See
// dbconfig.ConfigFromEnv for the defaults.
func ConfigFromEnv(env *config.Env) Config { return dbconfig.ConfigFromEnv(env) }

// ConnectionFromEnv reads a connection from prefix_DRIVER, prefix_HOST and
// the rest — "ANALYTICS_DB" reads ANALYTICS_DB_HOST — for a second
// connection added in a connector's Configure hook.
func ConnectionFromEnv(env *config.Env, prefix string) ConnectionConfig {
	return dbconfig.ConnectionFromEnv(env, prefix)
}

// ConnectionFor returns the configured connection named name — the default,
// DB_CONNECTION, when name is empty — from the *db.Config a's configure phase
// resolved, along with the name it resolved. It is what a connector opens.
func ConnectionFor(a app.App, name string) (ConnectionConfig, string, error) {
	cfg, err := app.RequireConfig[Config](a, "db")
	if err != nil {
		return ConnectionConfig{}, "", err
	}
	if name == "" {
		name = cfg.Default
	}
	conn, ok := cfg.Connections[name]
	if !ok {
		return ConnectionConfig{}, "", fmt.Errorf("db: connection %q is not configured", name)
	}
	return conn, name, nil
}
