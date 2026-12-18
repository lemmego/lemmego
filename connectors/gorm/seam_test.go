package gormconnector

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"lemmego.org/app"
	"lemmego.org/db"
	"lemmego.org/db/dbtest"
)

// Provide must publish the connection under the seam in both modes. Whether
// the application writes its queries through GPA or through the ORM directly
// says nothing about whether a framework package can find the pool.
//
// Asserted twice because it is easy to get wrong in exactly one mode: the
// gorm and bun connectors register mutually exclusive products in an if/else,
// so a db.Register placed inside either arm would leave half of all projects
// with no resolvable connection and a passing test suite.
func TestProvideRegistersConnection(t *testing.T) {
	for _, useGPA := range []bool{false, true} {
		name := "without GPA"
		if useGPA {
			name = "with GPA"
		}
		t.Run(name, func(t *testing.T) {
			a := app.Configure(app.WithEnv(map[string]string{
				"DB_CONNECTION": "sqlite",
				"DB_DRIVER":     "sqlite",
				"DB_DATABASE":   filepath.Join(t.TempDir(), "seam.sqlite"),
			}))
			p := &Provider{UseGPA: useGPA}
			a.WithProviders([]app.Provider{p})
			if err := a.Boot(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = p.Shutdown(context.Background()) })

			conn, ok := db.Resolve(a)
			if !ok {
				t.Fatal("Provide registered no db.Connection")
			}
			dbtest.AssertConnection(t, conn)

			if conn.Dialect() != db.SQLite {
				t.Errorf("Dialect = %q, want %q", conn.Dialect(), db.SQLite)
			}
			if conn.Name() != "sqlite" {
				t.Errorf("Name = %q, want %q", conn.Name(), "sqlite")
			}
			if conn.SQLDB() != p.SQLDB() {
				t.Error("the registered connection is not the connector's own pool")
			}
			if useGPA && Get(a) == nil {
				t.Error("Get did not return the GPA provider registered in the service container")
			}
		})
	}
}

// A Configure hook is the code path a GPA config used to be: it decides the
// connection after the environment has been read.
func TestProvideUsesTheConfigureHook(t *testing.T) {
	path := filepath.Join(t.TempDir(), "override.sqlite")
	a := app.Configure(app.WithEnv(map[string]string{"DB_DRIVER": "sqlite", "DB_DATABASE": ":memory:"}))
	p := &Provider{Configure: func(cfg *db.Config, c *app.ConfigContext) {
		conn := cfg.Connections[cfg.Default]
		conn.Database = path
		cfg.Connections[cfg.Default] = conn
	}}
	a.WithProviders([]app.Provider{p})
	if err := a.Boot(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Shutdown(context.Background()) })
	connection, ok := db.Resolve(a)
	if !ok || connection.SQLDB() != p.SQLDB() {
		t.Fatal("the hook's configuration did not build and register the connection")
	}
	if _, err := connection.SQLDB().Exec(`CREATE TABLE probe (id INTEGER)`); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("the connection did not open the hook's database file: %v", err)
	}
}
