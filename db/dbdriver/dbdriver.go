// Package dbdriver names the database/sql driver a configured database is
// opened through, and opens it.
//
// It exists for Postgres. Every other dialect is opened under the name its
// configuration already spells — "mysql", "sqlite", "libsql" — because that is
// the name its driver registers. Postgres is configured as postgres, pgsql,
// postgresql or pgx, and opened through pgx's database/sql adapter, which
// registers itself as "pgx". Every package that opens a pool from
// configuration — the ORM connector, the migrator, the queue, apptest — asks
// here, so none of them can open Postgres through a different driver from
// the rest.
//
// The package registers nothing. As with every driver, registering it is the
// application's choice, made with a blank import:
//
//	import _ "github.com/jackc/pgx/v5/stdlib"
//
// It imports nothing outside the standard library, so the queue and the
// migrator can use it without linking a driver they were not asked for.
package dbdriver

import (
	"database/sql"
	"fmt"
	"slices"
	"strings"
)

// Postgres is the database/sql name every Postgres connection is opened
// under: the name pgx's stdlib adapter registers.
const Postgres = "pgx"

// PostgresImport is the package whose blank import registers [Postgres].
const PostgresImport = "github.com/jackc/pgx/v5/stdlib"

// Name returns the database/sql driver name a database configured as driver
// is opened under. Every spelling of Postgres is [Postgres]; any other name
// is returned as it was given, a custom registered name included.
func Name(driver string) string {
	if IsPostgres(driver) {
		return Postgres
	}
	return driver
}

// IsPostgres reports whether driver is one of the spellings of Postgres a
// configuration may use: postgres, postgresql, pgsql or pgx.
func IsPostgres(driver string) bool {
	switch strings.ToLower(strings.TrimSpace(driver)) {
	case "postgres", "postgresql", "pgsql", "pgx":
		return true
	}
	return false
}

// Open is sql.Open under [Name](driver). When that is Postgres and pgx is not
// registered, the error names the import to add, rather than database/sql's
// "unknown driver" — the likeliest cause is a project still importing
// github.com/lib/pq, which lemmego used to open and no longer does.
func Open(driver, dsn string) (*sql.DB, error) {
	name := Name(driver)
	if err := Registered(name); err != nil {
		return nil, err
	}
	return sql.Open(name, dsn)
}

// Registered reports, as an error, that the Postgres driver is not
// registered when name is [Postgres]. Any other name is database/sql's to
// judge, and is reported as nil.
func Registered(name string) error {
	if name != Postgres || slices.Contains(sql.Drivers(), Postgres) {
		return nil
	}
	return fmt.Errorf("Postgres is opened through pgx, which is not registered: "+
		"import _ %q, in place of github.com/lib/pq if the project imports that", PostgresImport)
}
