package queue

import (
	"context"
	"path/filepath"
	"testing"

	"lemmego.org/app"
	"lemmego.org/db"
)

// fakeConnector resolves *db.Config as a connector does and registers a
// SQLite pool under the seam.
type fakeConnector struct{ conn *fakeConn }

func (f *fakeConnector) LoadConfig(c *app.ConfigContext) {
	app.ResolveConfig(c, "db", db.ConfigFromEnv, nil)
}

func (f *fakeConnector) Provide(p *app.ProviderContext) error {
	_, err := db.Register(p, f.conn)
	return err
}

// The queue reads the application's connections from the *db.Config the
// connector resolved, not from a configuration map the application may no
// longer have — so its own DSN names the application's database.
func TestTheQueueReadsTheResolvedDatabaseConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.sqlite")
	queue := &Provider{}
	a := app.Configure(app.WithEnv(map[string]string{
		"DB_CONNECTION": "sqlite", "DB_DRIVER": "sqlite", "DB_DATABASE": path, "DB_URL": "",
		"TASKER_DRIVER": "", "TASKER_DSN": "",
	}))
	a.WithProviders([]app.Provider{&fakeConnector{conn: sqliteConn(t)}, queue})
	if err := a.Boot(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Shutdown(context.Background()) })

	queue.mu.RLock()
	resolved := queue.resolved
	queue.mu.RUnlock()
	if resolved == nil || resolved.DSN != path {
		t.Fatalf("the queue's DSN = %v, want the application's database %q", resolved, path)
	}
}
