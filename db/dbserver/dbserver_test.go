package dbserver

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"strings"
	"testing"

	_ "github.com/go-sql-driver/mysql"
)

func TestParse(t *testing.T) {
	for _, tc := range []struct {
		version, comment string
		want             Product
		v                Version
		complete         bool
	}{
		{"8.4.13", "Homebrew", MySQL, Version{8, 4, 13}, true},
		{"8.0.36-28", "Percona Server (GPL), Release 28", MySQL, Version{8, 0, 36}, true},
		{"10.11.20-MariaDB-ubu2204", "mariadb.org binary distribution", MariaDB, Version{10, 11, 20}, true},
		{"5.5.5-10.6.16-MariaDB", "", MariaDB, Version{10, 6, 16}, true},
		// An administrator who replaced MariaDB's version string still has
		// its comment give it away.
		{"8.0.30", "MariaDB Server", MariaDB, Version{8, 0, 30}, true},
		{"8.0.11-TiDB-v7.5.1", "TiDB Server (Apache License 2.0) Community Edition", TiDB, Version{8, 0, 11}, true},
		{"8.0.mysql_aurora.3.04.0", "Source distribution", MySQL, Version{8, 0, 0}, false},
	} {
		got := Parse(tc.version, tc.comment)
		if got.Product != tc.want || got.Version != tc.v || got.Complete != tc.complete {
			t.Errorf("Parse(%q, %q) = %+v, want %s %v complete=%v", tc.version, tc.comment, got, tc.want, tc.v, tc.complete)
		}
	}
}

func TestCheck(t *testing.T) {
	mariadb := Parse("10.11.20-MariaDB-ubu2204", "mariadb.org binary distribution")
	mysql := Parse("8.4.13", "Homebrew")
	for _, tc := range []struct {
		name   string
		driver string
		server Server
		want   error
		says   string
	}{
		{"mysql on MariaDB", "mysql", mariadb, ErrMismatch, "the database server is MariaDB 10.11.20, but DB_DRIVER is mysql; set DB_DRIVER=mariadb"},
		{"MySQL spelled in capitals", "MySQL", mariadb, ErrMismatch, "set DB_DRIVER=mariadb"},
		{"mariadb on MySQL", "mariadb", mysql, ErrMismatch, "the database server is MySQL 8.4.13, but DB_DRIVER is mariadb; set DB_DRIVER=mysql"},
		{"mariadb on TiDB", "mariadb", Parse("8.0.11-TiDB-v7.5.1", ""), ErrMismatch, "TiDB is not MariaDB; set DB_DRIVER=mysql"},
		{"mysql on MySQL", "mysql", mysql, nil, ""},
		{"mariadb on MariaDB", "mariadb", mariadb, nil, ""},
		{"MySQL before the row alias", "mysql", Parse("8.0.18", ""), ErrTooOld, "needs MySQL 8.0.19 or later"},
		{"MySQL 5.7", "mysql", Parse("5.7.44-log", ""), ErrTooOld, "the database server is MySQL 5.7.44"},
		{"the first MySQL with the row alias", "mysql", Parse("8.0.19", ""), nil, ""},
		{"MariaDB before SKIP LOCKED", "mariadb", Parse("10.5.27-MariaDB", ""), ErrTooOld, "needs MariaDB 10.6 or later"},
		{"the first MariaDB with SKIP LOCKED", "mariadb", Parse("10.6.0-MariaDB", ""), nil, ""},
		{"TiDB's MySQL number is not held to MySQL's minimum", "mysql", Parse("8.0.11-TiDB-v7.5.1", ""), nil, ""},
		{"a version without three numbers is not refused", "mysql", Parse("8.0.mysql_aurora.3.04.0", ""), nil, ""},
		{"postgres is never asked", "postgres", mariadb, nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := Check(tc.driver, tc.server)
			if tc.want == nil {
				if err != nil {
					t.Fatalf("Check = %v, want nil", err)
				}
				return
			}
			if !errors.Is(err, tc.want) {
				t.Fatalf("Check = %v, want %v", err, tc.want)
			}
			var serverErr *Error
			if !errors.As(err, &serverErr) || serverErr.Driver != tc.driver {
				t.Fatalf("Check = %#v, want an *Error for driver %q", err, tc.driver)
			}
			if !strings.Contains(err.Error(), tc.says) {
				t.Fatalf("Check = %q, want it to say %q", err, tc.says)
			}
		})
	}
}

// Verify against the servers themselves, with the driver each is and the one
// it is not.
//
//	ORM_MYSQL_DSN='root@tcp(127.0.0.1:3306)/lemmego_orm_test?parseTime=true'
//	ORM_MARIADB_DSN='root@tcp(127.0.0.1:3307)/lemmego_orm_test?parseTime=true'
func TestIntegrationVerify(t *testing.T) {
	for _, server := range []struct{ name, env, is, isNot string }{
		{"mysql", "ORM_MYSQL_DSN", "mysql", "mariadb"},
		{"mariadb", "ORM_MARIADB_DSN", "mariadb", "mysql"},
	} {
		t.Run(server.name, func(t *testing.T) {
			dsn := os.Getenv(server.env)
			if dsn == "" {
				t.Skipf("set %s to run the %s integration tests", server.env, server.name)
			}
			pool, err := sql.Open("mysql", dsn)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { pool.Close() })
			ctx := context.Background()
			if err := Verify(ctx, pool, server.is); err != nil {
				t.Errorf("Verify(%s) on a %s server = %v, want nil", server.is, server.name, err)
			}
			err = Verify(ctx, pool, server.isNot)
			if !errors.Is(err, ErrMismatch) || !strings.Contains(err.Error(), "set DB_DRIVER="+server.is) {
				t.Errorf("Verify(%s) on a %s server = %v, want a mismatch naming DB_DRIVER=%s", server.isNot, server.name, err, server.is)
			}
		})
	}
}

// A server that cannot be asked is not refused: the connection problem is
// every query's to report, and an application whose database starts after it
// has always booted.
func TestVerifyDoesNotRefuseAnUnreachableServer(t *testing.T) {
	pool, err := sql.Open("mysql", "root@tcp(127.0.0.1:1)/nothing?timeout=1s")
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := Verify(context.Background(), pool, "mysql"); err != nil {
		t.Fatalf("Verify on an unreachable server = %v, want nil", err)
	}
}
