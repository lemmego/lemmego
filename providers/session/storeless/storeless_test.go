// Package storeless_test boots the session provider in a binary that imports
// no store package.
package storeless_test

import (
	"database/sql"
	"database/sql/driver"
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

// A binary that imports no store package boots with the database driver: the
// SQL store serves every dialect. Before it, this was the binary that forgot
// the import and refused to boot.
func TestDatabaseDriverNeedsNoStoreImport(t *testing.T) {
	pool, err := sql.Open("lemmego-session-storeless", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pool.Close() })
	provider := &sessionprovider.Provider{}
	a := app.Configure(app.WithEnv(map[string]string{"SESSION_DRIVER": session.DriverDatabase}))
	a.WithProviders([]app.Provider{
		app.ProviderFunc(func(p *app.ProviderContext) error {
			_, err := db.Register(p, connection{pool: pool})
			return err
		}),
		provider,
	})
	if err := a.Boot(); err != nil {
		t.Fatalf("Boot() with the database driver and no store import: %v", err)
	}
	_ = provider.Shutdown(t.Context())
}
