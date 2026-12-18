package queue

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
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

	want, err := app.Get[*db.Config](a).Connections["sqlite"].DSN()
	if err != nil || !strings.Contains(want, path) {
		t.Fatalf("the application's DSN = %q, %v", want, err)
	}
	queue.mu.RLock()
	resolved := queue.resolved
	queue.mu.RUnlock()
	if resolved == nil || resolved.DSN != want {
		t.Fatalf("the queue's DSN = %v, want the application's database %q", resolved, want)
	}
}

// configOnly resolves *db.Config and opens nothing, as apptest does for a
// scratch database no connector serves.
type configOnly struct{}

func (configOnly) LoadConfig(c *app.ConfigContext)    { app.ResolveConfig(c, "db", db.ConfigFromEnv, nil) }
func (configOnly) Provide(*app.ProviderContext) error { return nil }

// With no connection to share, the queue opens the DSN it derived — and it
// is the application's database it opens, not a file of its own.
func TestWithNoConnectionTheQueueOpensTheDerivedDSN(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.sqlite")
	a := app.Configure(app.WithEnv(map[string]string{
		"DB_CONNECTION": "sqlite", "DB_DRIVER": "sqlite", "DB_DATABASE": path, "DB_URL": "",
		"TASKER_DRIVER": "", "TASKER_DSN": "", "TASKER_TABLE_PREFIX": "derived_",
	}))
	a.WithProviders([]app.Provider{configOnly{}, &Provider{}})
	if err := a.Boot(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Shutdown(context.Background()) })

	pool, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pool.Close() })
	var tables int
	if err := pool.QueryRow(`SELECT count(*) FROM sqlite_master WHERE name LIKE 'derived_%'`).Scan(&tables); err != nil {
		t.Fatal(err)
	}
	if tables == 0 {
		t.Errorf("the queue's tables are not in the application's database at %s", path)
	}
}
