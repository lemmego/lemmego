package session_test

import (
	"database/sql"
	"database/sql/driver"
	"strings"
	"testing"

	"github.com/alexedwards/scs/v2"
	"lemmego.org/app"
	"lemmego.org/db"
	sessionprovider "lemmego.org/providers/session"
	_ "lemmego.org/providers/session/mysqlstore" // deprecated, still compiles
	"lemmego.org/session"
	"lemmego.org/session/sqlstore"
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

// One store serves every dialect, with nothing to import: the configuration
// names the capability and the connection supplies the dialect.
func TestDatabaseDriverUsesTheSQLStoreOnEveryDialect(t *testing.T) {
	for _, dialect := range []db.Dialect{db.Postgres, db.MySQL, db.SQLite} {
		t.Run(string(dialect), func(t *testing.T) {
			a := appWithConnection(t, dialect, string(dialect))

			provider := &sessionprovider.Provider{}
			a.WithProviders([]app.Provider{provider})
			if err := a.Boot(); err != nil {
				t.Fatalf("Provide() with a %s connection error = %v", dialect, err)
			}
			t.Cleanup(func() { _ = provider.Shutdown(t.Context()) })
			sess := app.Get[*session.Session](a)
			if _, ok := sess.Store.(*sqlstore.Store); !ok {
				t.Fatalf("the session store is %T; want *sqlstore.Store", sess.Store)
			}
		})
	}
}

// Provider.Store replaces whatever the driver would have built.
func TestProviderStoreReplacesTheDriversStore(t *testing.T) {
	a := app.Configure(app.WithEnv(map[string]string{"SESSION_DRIVER": session.DriverMemory}))
	own := session.NewMemoryStore(0)
	a.WithProviders([]app.Provider{&sessionprovider.Provider{Store: own}})
	if err := a.Boot(); err != nil {
		t.Fatal(err)
	}
	if got := app.Get[*session.Session](a).Store; got != scs.Store(own) {
		t.Fatalf("the session store is %T; want the one Provider.Store named", got)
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

// A dialect the store writes no SQL for is refused at boot, naming the
// connection, rather than failing one request at a time.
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
