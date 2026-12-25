package provider

import (
	"database/sql"
	"database/sql/driver"
	"errors"
	"testing"

	"lemmego.org/app"
	"lemmego.org/db"
)

type noDriver struct{}

func (noDriver) Open(string) (driver.Conn, error) { return nil, errors.New("not opened in this test") }

func init() { sql.Register("search-default-db-test", noDriver{}) }

type testConnection struct{ pool *sql.DB }

func (c testConnection) SQLDB() *sql.DB      { return c.pool }
func (c testConnection) Dialect() db.Dialect { return db.Postgres }
func (c testConnection) Name() string        { return "pgsql" }

// With DB nil, the postgres engine searches the application's connection,
// whichever connector registered it, without a closure in providers.go.
func TestANilDBSearchesTheApplicationsConnection(t *testing.T) {
	pool, err := sql.Open("search-default-db-test", "")
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	connector := app.ProviderFunc(func(a *app.ProviderContext) error {
		_, err := db.Register(a, testConnection{pool: pool})
		return err
	})
	var got any
	var queryErr error
	p := &Provider{}
	probe := app.ProviderFunc(func(a *app.ProviderContext) error {
		got, queryErr = p.querier(a)
		return nil
	})
	engine := app.Configure(app.WithProviders([]app.Provider{connector, probe}))
	if err := engine.Boot(); err != nil {
		t.Fatalf("Boot() = %v", err)
	}
	if queryErr != nil {
		t.Fatalf("querier() = %v", queryErr)
	}
	if got != any(pool) {
		t.Fatalf("querier() = %v, want the connection's pool", got)
	}
}
