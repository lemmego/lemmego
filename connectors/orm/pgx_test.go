package ormconnector

import (
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"testing"

	"lemmego.org/db/dbconfig"
	"lemmego.org/db/stmtcache"
)

// refusingDriver stands in for lib/pq, which registered itself as "postgres":
// a project upgrading may still import it, and nothing may open it.
type refusingDriver struct{}

func (refusingDriver) Open(string) (driver.Conn, error) {
	return nil, errors.New("the lib/pq stand-in was opened")
}

func init() { sql.Register("postgres", refusingDriver{}) }

// Every spelling of Postgres opens pgx, with lib/pq's "postgres" registered
// beside it and never used — Connect, and ConnectWith naming "postgres" too.
func TestPostgresOpensThroughPgx(t *testing.T) {
	for _, configured := range []string{"postgres", "postgresql", "pgsql", "pgx"} {
		settings := dbconfig.Connection{Driver: configured, URL: "postgres://nobody@127.0.0.1:1/x?sslmode=disable"}
		for _, open := range []string{"", "postgres"} {
			db, err := ConnectWith(settings, open)
			if err != nil {
				t.Fatalf("%s through %q: %v", configured, open, err)
			}
			if got := fmt.Sprintf("%T", db.SQLDB().Driver()); got != "*stdlib.Driver" {
				t.Errorf("%s through %q opened %s, want pgx's *stdlib.Driver", configured, open, got)
			}
			_ = db.Close()
		}
	}
}

// pgx prepares and caches statements on each connection by itself, so the
// ORM keeps no cache of its own on Postgres, whatever DB_STATEMENT_CACHE_SIZE
// says; every other dialect keeps its default.
func TestStatementCacheIsLeftToPgxOnPostgres(t *testing.T) {
	if got := statementCacheSize(dbconfig.Connection{Driver: "postgres"}, "postgres", "host=x"); got != 0 {
		t.Errorf("Postgres by default: size %d, want 0", got)
	}
	if got := statementCacheSize(dbconfig.Connection{Driver: "postgres", StatementCacheSize: 32}, "postgres", "host=x"); got != 0 {
		t.Errorf("Postgres with DB_STATEMENT_CACHE_SIZE=32: size %d, want 0", got)
	}
	if got := statementCacheSize(dbconfig.Connection{Driver: "mysql"}, "mysql", "u@tcp(127.0.0.1:1)/x"); got != stmtcache.DefaultSize {
		t.Errorf("MySQL by default: size %d, want %d", got, stmtcache.DefaultSize)
	}
	db, err := Connect(dbconfig.Connection{Driver: "postgres", URL: "postgres://nobody@127.0.0.1:1/x?sslmode=disable"})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if db.StatementCache() != nil {
		t.Error("a Postgres connection has the ORM's statement cache")
	}
}
