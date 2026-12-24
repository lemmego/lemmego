package gormconnector

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"lemmego.org/app"
	"lemmego.org/db/dbserver"
)

// serverMatrix is each MySQL-family server, booted with the driver it is and
// the one it is not.
//
//	ORM_MYSQL_DSN='root@tcp(127.0.0.1:3306)/lemmego_orm_test?parseTime=true'
//	ORM_MARIADB_DSN='root@tcp(127.0.0.1:3307)/lemmego_orm_test?parseTime=true'
var serverMatrix = []struct {
	server, env, driver string
	refused             string // what the boot error says, or "" for a boot
}{
	{"mysql", "ORM_MYSQL_DSN", "mysql", ""},
	{"mysql", "ORM_MYSQL_DSN", "mariadb", "the database server is MySQL 8"},
	{"mariadb", "ORM_MARIADB_DSN", "mariadb", ""},
	{"mariadb", "ORM_MARIADB_DSN", "mysql", "the database server is MariaDB 1"},
}

// The connector refuses, at boot, a MariaDB server opened as mysql and a
// MySQL one opened as mariadb, naming the DB_DRIVER that fixes it — with GPA
// and without.
func TestIntegrationBootRefusesADriverTheServerIsNot(t *testing.T) {
	for _, useGPA := range []bool{false, true} {
		for _, tc := range serverMatrix {
			name := tc.driver + " on " + tc.server
			if useGPA {
				name += " with GPA"
			}
			t.Run(name, func(t *testing.T) {
				dsn := os.Getenv(tc.env)
				if dsn == "" {
					t.Skipf("set %s to run the %s integration tests", tc.env, tc.server)
				}
				a := app.Configure(app.WithEnv(map[string]string{"DB_DRIVER": tc.driver, "DB_URL": dsn}))
				p := &Provider{UseGPA: useGPA}
				a.WithProviders([]app.Provider{p})
				err := a.Boot()
				t.Cleanup(func() { _ = p.Shutdown(context.Background()) })
				if tc.refused == "" {
					if err != nil {
						t.Fatalf("DB_DRIVER=%s on a %s server: %v, want a boot", tc.driver, tc.server, err)
					}
					return
				}
				if err == nil {
					t.Fatalf("DB_DRIVER=%s on a %s server booted", tc.driver, tc.server)
				}
				if !errors.Is(err, dbserver.ErrMismatch) {
					t.Errorf("the boot error is not dbserver.ErrMismatch: %v", err)
				}
				for _, says := range []string{tc.refused, "set DB_DRIVER=" + tc.server} {
					if !strings.Contains(err.Error(), says) {
						t.Errorf("the boot error does not say %q: %v", says, err)
					}
				}
			})
		}
	}
}
