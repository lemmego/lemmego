// Package storeless_test boots the session provider in a binary that imports
// no store package, which is the situation of an application that chose the
// database driver and forgot the import.
package storeless_test

import (
	"database/sql"
	"database/sql/driver"
	"strings"
	"testing"

	"lemmego.org/app"
	"lemmego.org/db"
	sessionprovider "lemmego.org/providers/session"
	"lemmego.org/session"
)

type idleDriver struct{}

func (idleDriver) Open(string) (driver.Conn, error) { return nil, driver.ErrBadConn }

func init() { sql.Register("lemmego-session-storeless", idleDriver{}) }

type connection struct{ pool *sql.DB }

func (c connection) SQLDB() *sql.DB      { return c.pool }
func (c connection) Dialect() db.Dialect { return db.Postgres }
func (c connection) Name() string        { return "pgsql" }

// Without the import the provider refuses to boot, and the error names the
// package to import rather than only the dialect it lacks.
func TestDatabaseDriverWithoutAStoreImportNamesThePackage(t *testing.T) {
	pool, err := sql.Open("lemmego-session-storeless", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pool.Close() })
	a := app.Configure(app.WithEnv(map[string]string{"SESSION_DRIVER": session.DriverDatabase}))
	a.WithProviders([]app.Provider{
		app.ProviderFunc(func(p *app.ProviderContext) error {
			_, err := db.Register(p, connection{pool: pool})
			return err
		}),
		&sessionprovider.Provider{},
	})
	err = a.Boot()
	if err == nil {
		t.Fatal("Provide() with no registered store returned no error")
	}
	if !strings.Contains(err.Error(), "lemmego.org/providers/session/postgresstore") {
		t.Errorf("error does not name the store package to import: %v", err)
	}
}
