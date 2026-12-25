package session_test

import (
	"database/sql"
	"database/sql/driver"
	"strings"
	"testing"

	"lemmego.org/app"
	"lemmego.org/db"
	sessionprovider "lemmego.org/providers/session"
	_ "lemmego.org/providers/session/mysqlstore"
	_ "lemmego.org/providers/session/postgresstore"
	_ "lemmego.org/providers/session/sqlite3store"
	"lemmego.org/session"
)

// A driver that is registered but never dialled. sql.Open does not connect, and
// the stores' cleanup sweeps are five minutes apart, so no test here ever
// reaches the wire — which is the point: this exercises store *selection*, and
// the SQL each store writes is scs's to get right, not ours.
type idleDriver struct{}

func (idleDriver) Open(string) (driver.Conn, error) {
	return nil, driver.ErrBadConn
}

func init() {
	sql.Register("lemmego-session-idle", idleDriver{})
}

type fakeConnection struct {
	pool    *sql.DB
	dialect db.Dialect
	name    string
}

func (f *fakeConnection) SQLDB() *sql.DB      { return f.pool }
func (f *fakeConnection) Dialect() db.Dialect { return f.dialect }
func (f *fakeConnection) Name() string        { return f.name }

func appWithConnection(t *testing.T, dialect db.Dialect, name string) app.AppEngine {
	t.Helper()
	pool, err := sql.Open("lemmego-session-idle", "")
	if err != nil {
		t.Fatalf("sql.Open() error = %v", err)
	}
	t.Cleanup(func() { _ = pool.Close() })

	a := app.Configure(app.WithEnv(map[string]string{"SESSION_DRIVER": session.DriverDatabase}))
	a.WithProviders([]app.Provider{app.ProviderFunc(func(p *app.ProviderContext) error {
		_, err := db.Register(p, &fakeConnection{pool: pool, dialect: dialect, name: name})
		return err
	})})
	return a
}

// The three dialects scs ships a store for, each registered by importing its
// package. One name in configuration, the product supplied by whichever
// connector registered the connection — which is the whole reason this driver
// is called "database" and not after one of them.
func TestDatabaseDriverSelectsAStorePerDialect(t *testing.T) {
	for _, dialect := range []db.Dialect{db.Postgres, db.MySQL, db.SQLite} {
		t.Run(string(dialect), func(t *testing.T) {
			a := appWithConnection(t, dialect, string(dialect))

			provider := &sessionprovider.Provider{}
			a.WithProviders([]app.Provider{provider})
			if err := a.Boot(); err != nil {
				t.Fatalf("Provide() with a %s connection error = %v", dialect, err)
			}
			sess := app.Get[*session.Session](a)
			if sess == nil {
				t.Fatal("no session was registered")
			}
			if sess.Store == nil {
				t.Fatal("the session was registered with no store")
			}
		})
	}
}

// This is the failure the error text exists for. The session provider starts
// after any connector wherever it is listed, so no connection means no
// connector in the providers — and the application would otherwise boot
// looking healthy and sign everybody out, which is indistinguishable from a
// cookie problem.
func TestDatabaseDriverWithoutAConnectionNamesTheFix(t *testing.T) {
	a := app.Configure(app.WithEnv(map[string]string{"SESSION_DRIVER": session.DriverDatabase}))

	provider := &sessionprovider.Provider{}
	a.WithProviders([]app.Provider{provider})
	err := a.Boot()
	if err == nil {
		t.Fatal("Provide() with no registered connection returned no error")
	}
	// The fix, not just the symptom: an error saying only "no connection"
	// sends the reader looking for a broken DSN.
	if !strings.Contains(err.Error(), "add a database connector to the providers") {
		t.Errorf("error does not say to add a connector: %v", err)
	}
}

// A store issuing another dialect's SQL fails one request at a time, long after
// boot. Refusing here turns that into a startup error that names the
// connection.
func TestDatabaseDriverRefusesADialectWithNoStore(t *testing.T) {
	a := appWithConnection(t, db.SQLServer, "mssql")

	provider := &sessionprovider.Provider{}
	a.WithProviders([]app.Provider{provider})
	err := a.Boot()
	if err == nil {
		t.Fatal("Provide() with a sqlserver connection returned no error")
	}
	for _, want := range []string{"mssql", string(db.SQLServer)} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error does not mention %q: %v", want, err)
		}
	}
}

// The unsupported-driver message is the only place a reader learns what the
// choices are, so it has to list the one just added.
func TestUnknownDriverErrorListsTheDatabaseDriver(t *testing.T) {
	a := app.Configure(app.WithEnv(map[string]string{"SESSION_DRIVER": "memcached"}))

	provider := &sessionprovider.Provider{}
	a.WithProviders([]app.Provider{provider})
	err := a.Boot()
	if err == nil {
		t.Fatal("Provide() with an unknown driver returned no error")
	}
	if !strings.Contains(err.Error(), session.DriverDatabase) {
		t.Errorf("the supported-driver list omits %q: %v", session.DriverDatabase, err)
	}
}
