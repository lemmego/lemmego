package dbtest

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"testing"

	"github.com/lemmego/api/db"
)

type pingDriver struct{}
type pingConn struct{}

func (pingDriver) Open(string) (driver.Conn, error)  { return pingConn{}, nil }
func (pingConn) Prepare(string) (driver.Stmt, error) { return nil, nil }
func (pingConn) Close() error                        { return nil }
func (pingConn) Begin() (driver.Tx, error)           { return nil, nil }
func (pingConn) Ping(context.Context) error          { return nil }

type validConnection struct{ pool *sql.DB }

func (c validConnection) SQLDB() *sql.DB    { return c.pool }
func (validConnection) Dialect() db.Dialect { return db.SQLite }
func (validConnection) Name() string        { return "sqlite" }

func TestAssertConnectionAcceptsLiveNamedConnection(t *testing.T) {
	const driverName = "lemmego-api-dbtest-ping"
	sql.Register(driverName, pingDriver{})
	pool, err := sql.Open(driverName, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pool.Close() })
	AssertConnection(t, validConnection{pool: pool})
}
