package ormconnector

import (
	"context"
	"testing"

	"lemmego.org/db/dbconfig"
	"lemmego.org/db/stmtcache"
	"lemmego.org/orm"
)

// The provider must pass an application's orm options to the handle it
// builds, or a multi-tenant application cannot use this provider at all:
// orm.WithTenantEnter is how the database is told which tenant a transaction
// is for, and it can only be installed at Open.
func TestConnectForwardsOrmOptions(t *testing.T) {
	called := false
	settings := dbconfig.Connection{Driver: "sqlite", Database: ":memory:"}

	db, err := Connect(settings, orm.WithTenantEnter(
		func(ctx context.Context, tx *orm.Tx, value any) error {
			called = true
			return nil
		}))
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { db.SQLDB().Close() })

	// Opening a tenant transaction is what runs the hook, so that is the
	// observation — asserting on a private field would pass against a
	// provider that stored the option and never called it.
	if err := db.TenantTx(context.Background(), "acme", func(tx *orm.Tx) error {
		return nil
	}); err != nil {
		t.Fatalf("tenant transaction: %v", err)
	}
	if !called {
		t.Fatal("the TenantEnter hook was not installed, so the option was dropped")
	}
}

// The connection's configuration decides the ORM's statement cache, and an
// application's own orm.WithStatementCache still has the last word.
func TestConnectSizesTheStatementCacheFromConfiguration(t *testing.T) {
	for _, tc := range []struct {
		name     string
		settings dbconfig.Connection
		options  []orm.Option
		want     int // 0: off
	}{
		{name: "default", settings: dbconfig.Connection{Driver: "sqlite", Database: ":memory:"}, want: stmtcache.DefaultSize},
		{name: "sized", settings: dbconfig.Connection{Driver: "sqlite", Database: ":memory:", StatementCacheSize: 9}, want: 9},
		{name: "off", settings: dbconfig.Connection{Driver: "sqlite", Database: ":memory:", DisableStatementCache: true}, want: 0},
		{name: "an option wins", settings: dbconfig.Connection{Driver: "sqlite", Database: ":memory:", DisableStatementCache: true},
			options: []orm.Option{orm.WithStatementCache(3)}, want: 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, err := Connect(tc.settings, tc.options...)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { db.Close() })
			cache := db.StatementCache()
			switch {
			case tc.want == 0 && cache != nil:
				t.Fatalf("the cache is on (size %d)", cache.Size())
			case tc.want != 0 && (cache == nil || cache.Size() != tc.want):
				t.Fatalf("cache %v, want size %d", cache, tc.want)
			}
		})
	}
}

// interpolateParams=true asks go-sql-driver/mysql to prepare nothing, and its
// text protocol spells some values differently from the binary one a
// prepared statement answers in; the cache stays out of its way.
func TestMySQLInterpolationTurnsTheStatementCacheOff(t *testing.T) {
	settings := dbconfig.Connection{Driver: "mysql", Host: "127.0.0.1", Port: 1, Database: "x", Username: "u"}
	if got := statementCacheSize(settings, "mysql", "u@tcp(127.0.0.1:1)/x?parseTime=true"); got != stmtcache.DefaultSize {
		t.Fatalf("plain MySQL: size %d", got)
	}
	for _, dsn := range []string{
		"u@tcp(127.0.0.1:1)/x?interpolateParams=true",
		"u@tcp(127.0.0.1:1)/x?parseTime=true&interpolateParams=1",
	} {
		if got := statementCacheSize(settings, "mysql", dsn); got != 0 {
			t.Errorf("%s: size %d, want off", dsn, got)
		}
	}
	if got := statementCacheSize(settings, "mysql", "u@tcp(127.0.0.1:1)/x?interpolateParams=false"); got != stmtcache.DefaultSize {
		t.Errorf("interpolateParams=false: size %d", got)
	}
	// The parameter means nothing to another driver.
	if got := statementCacheSize(dbconfig.Connection{Driver: "postgres"}, "postgres", "host=x interpolateParams=true"); got != stmtcache.DefaultSize {
		t.Errorf("postgres: size %d", got)
	}
}
