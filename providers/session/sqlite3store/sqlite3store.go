// Package sqlite3store registers the SQLite store for SESSION_DRIVER=database.
// Import it for its side effect:
//
//	import _ "lemmego.org/providers/session/sqlite3store"
package sqlite3store

import (
	"database/sql"
	"time"

	"github.com/alexedwards/scs/sqlite3store"
	"github.com/alexedwards/scs/v2"
	"lemmego.org/db"
	sessionprovider "lemmego.org/providers/session"
)

func init() {
	sessionprovider.RegisterDatabaseStore(db.SQLite, func(pool *sql.DB, cleanupInterval time.Duration) scs.Store {
		return sqlite3store.NewWithCleanupInterval(pool, cleanupInterval)
	})
}
