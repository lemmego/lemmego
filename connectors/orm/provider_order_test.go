package ormconnector_test

import (
	"context"
	"testing"

	"lemmego.org/app"
	ormconnector "lemmego.org/connectors/orm"
	"lemmego.org/db"
	"lemmego.org/providers/session"
	_ "lemmego.org/providers/session/sqlite3store"
	"lemmego.org/tasker/queue"
)

// The database session store and the SQL queue borrow the connector's
// connection, and they declare it: listed before the connector, they start
// after it. Before providers declared their needs, the session provider
// listed first refused to boot for want of a connection, and the queue
// listed first opened a pool of its own.
func TestProvidersNeedingTheConnectionStartAfterTheConnectorWhereverListed(t *testing.T) {
	engine := app.Configure(
		app.WithProviders([]app.Provider{&session.Provider{}, &queue.Provider{}, &ormconnector.Provider{}}),
		app.WithEnv(map[string]string{
			"DB_DRIVER": "sqlite", "DB_DATABASE": t.TempDir() + "/app.db",
			"SESSION_DRIVER": "database", "TASKER_DRIVER": "sql",
		}),
	)
	t.Cleanup(func() { _ = engine.Shutdown(context.Background()) })
	if err := engine.Boot(); err != nil {
		t.Fatalf("Boot() = %v", err)
	}
	if _, ok := db.Resolve(engine); !ok {
		t.Fatal("no connection registered")
	}
}
