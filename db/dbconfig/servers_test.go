package dbconfig_test

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	_ "github.com/go-sql-driver/mysql"
	"lemmego.org/config"
	"lemmego.org/db/dbconfig"
)

// config:check asks each MySQL-family server what it is, and reports a
// driver that does not match as a DB_DRIVER problem — what the connector
// would refuse at boot, found before booting.
//
//	ORM_MYSQL_DSN='root@tcp(127.0.0.1:3306)/lemmego_orm_test?parseTime=true'
//	ORM_MARIADB_DSN='root@tcp(127.0.0.1:3307)/lemmego_orm_test?parseTime=true'
func TestIntegrationCheckServers(t *testing.T) {
	for _, tc := range []struct{ server, env, driver, problem string }{
		{"mysql", "ORM_MYSQL_DSN", "mysql", ""},
		{"mysql", "ORM_MYSQL_DSN", "mariadb", "set DB_DRIVER=mysql"},
		{"mariadb", "ORM_MARIADB_DSN", "mariadb", ""},
		{"mariadb", "ORM_MARIADB_DSN", "mysql", "set DB_DRIVER=mariadb"},
	} {
		t.Run(tc.driver+" on "+tc.server, func(t *testing.T) {
			dsn := os.Getenv(tc.env)
			if dsn == "" {
				t.Skipf("set %s to run the %s integration tests", tc.env, tc.server)
			}
			cfg := dbconfig.Config{Default: "main", Connections: map[string]dbconfig.Connection{
				"main": {Driver: tc.driver, URL: dsn},
				// Never asked: only MySQL-family servers are.
				"local": {Driver: "sqlite", Database: ":memory:"},
			}}
			warnings, err := cfg.CheckServers(context.Background())
			if len(warnings) > 0 {
				t.Errorf("warnings: %q", warnings)
			}
			if tc.problem == "" {
				if err != nil {
					t.Fatalf("CheckServers = %v, want nil", err)
				}
				return
			}
			var problems config.Problems
			if !errors.As(err, &problems) || len(problems) != 1 || problems[0].Key != "DB_DRIVER" || problems[0].Value != tc.driver {
				t.Fatalf("CheckServers = %#v, want one DB_DRIVER=%s problem", err, tc.driver)
			}
			if !strings.Contains(problems[0].Reason, tc.problem) {
				t.Fatalf("the problem says %q, want %q", problems[0].Reason, tc.problem)
			}
		})
	}
}

// A server config:check cannot reach is a warning, not a problem: the
// configuration may be right, and config:check often runs where the
// database is not.
func TestCheckServersWarnsAboutAServerItCannotReach(t *testing.T) {
	cfg := dbconfig.Config{Default: "main", Connections: map[string]dbconfig.Connection{
		"main": {Driver: "mariadb", URL: "root@tcp(127.0.0.1:1)/nothing?timeout=1s"},
	}}
	warnings, err := cfg.CheckServers(context.Background())
	if err != nil {
		t.Fatalf("CheckServers = %v, want no problem", err)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], `connection "main": could not ask the database server which it is, so DB_DRIVER=mariadb is unchecked`) {
		t.Fatalf("warnings = %q", warnings)
	}
}
