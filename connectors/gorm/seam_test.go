package gormconnector

import (
	"context"
	"path/filepath"
	"testing"

	"lemmego.org/app"
	"lemmego.org/config"
	"lemmego.org/db"
	"lemmego.org/db/dbtest"
	"lemmego.org/gpa"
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
			appConfig := config.M{"sql": config.M{
				"default": "sqlite",
				"connections": config.M{
					"sqlite": config.M{
						"driver":   "sqlite",
						"database": filepath.Join(t.TempDir(), "seam.sqlite"),
					},
				},
			}}

			a := app.Configure(app.WithConfig(appConfig))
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

func TestProvideUsesExplicitGPAConfig(t *testing.T) {
	appConfig := config.M{"sql": config.M{
		"default":     "sqlite",
		"connections": config.M{"sqlite": config.M{"driver": "sqlite", "database": ":memory:"}},
	}}
	a := app.Configure(app.WithConfig(appConfig))
	p := &Provider{config: gpa.Config{Driver: "sqlite", Database: filepath.Join(t.TempDir(), "override.sqlite"), Host: "override"}}
	a.WithProviders([]app.Provider{p})
	if err := a.Boot(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Shutdown(context.Background()) })
	connection, ok := db.Resolve(a)
	if !ok || connection.SQLDB() != p.SQLDB() {
		t.Fatal("the explicit GPA configuration did not build and register the connection")
	}
}
