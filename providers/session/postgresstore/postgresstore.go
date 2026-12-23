// Package postgresstore registers the PostgreSQL store for
// SESSION_DRIVER=database. Import it for its side effect:
//
//	import _ "lemmego.org/providers/session/postgresstore"
package postgresstore

import (
	"database/sql"
	"time"

	"github.com/alexedwards/scs/postgresstore"
	"github.com/alexedwards/scs/v2"
	"lemmego.org/db"
	sessionprovider "lemmego.org/providers/session"
)

func init() {
	sessionprovider.RegisterDatabaseStore(db.Postgres, func(pool *sql.DB, cleanupInterval time.Duration) scs.Store {
		return postgresstore.NewWithCleanupInterval(pool, cleanupInterval)
	})
}
