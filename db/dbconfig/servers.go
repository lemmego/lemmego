package dbconfig

import (
	"context"
	"database/sql"
	"fmt"
	"slices"

	"lemmego.org/config"
	"lemmego.org/db/dbserver"
	"lemmego.org/migration"
)

// CheckServers asks each MySQL-family connection's server whether it is
// what the connection's driver says — MySQL for mysql, MariaDB for mariadb —
// and new enough for its dialect. It is how config:check reports what a
// connector would refuse at boot, without booting.
//
// A mismatch is a problem keyed on DB_DRIVER. A server that cannot be asked
// — not reachable from where config:check runs, its driver not linked into
// the binary — is a warning instead: config:check checks the configuration,
// and the database being down is not a configuration that needs fixing.
// Every other driver is skipped.
func (c *Config) CheckServers(ctx context.Context) (warnings []string, err error) {
	var problems config.Problems
	for _, name := range c.names() {
		conn := c.Connections[name]
		if !dbserver.Checks(conn.Driver) {
			continue
		}
		label := fmt.Sprintf("connection %q", name)
		if !slices.Contains(sql.Drivers(), migration.DriverMySQL) {
			warnings = append(warnings, label+": the MySQL driver is not linked into this binary, so the server was not checked")
			continue
		}
		dsn, err := conn.DSN()
		if err != nil {
			warnings = append(warnings, label+": "+err.Error())
			continue
		}
		pool, err := sql.Open(migration.DriverMySQL, dsn)
		if err != nil {
			warnings = append(warnings, label+": "+err.Error())
			continue
		}
		server, err := detect(ctx, pool)
		_ = pool.Close()
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("%s: could not ask the database server which it is, so DB_DRIVER=%s is unchecked: %v", label, conn.Driver, err))
			continue
		}
		if err := dbserver.Check(conn.Driver, server); err != nil {
			reason := err.Error()
			if name != c.Default {
				reason = label + ": " + reason
			}
			problems = append(problems, config.Problem{Key: "DB_DRIVER", Value: conn.Driver, Scope: "db", Reason: reason})
		}
	}
	if len(problems) == 0 {
		return warnings, nil
	}
	return warnings, problems
}

// detect is dbserver.Detect bounded by dbserver.Timeout.
func detect(ctx context.Context, pool *sql.DB) (dbserver.Server, error) {
	ctx, cancel := context.WithTimeout(ctx, dbserver.Timeout)
	defer cancel()
	return dbserver.Detect(ctx, pool)
}
