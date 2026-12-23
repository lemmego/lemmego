// Package mysqlstore registers the MySQL store for SESSION_DRIVER=database.
// Import it for its side effect:
//
//	import _ "lemmego.org/providers/session/mysqlstore"
package mysqlstore

import (
	"database/sql"
	"time"

	"github.com/alexedwards/scs/mysqlstore"
	"github.com/alexedwards/scs/v2"
	"lemmego.org/db"
	sessionprovider "lemmego.org/providers/session"
)

func init() {
	sessionprovider.RegisterDatabaseStore(db.MySQL, func(pool *sql.DB, cleanupInterval time.Duration) scs.Store {
		return mysqlstore.NewWithCleanupInterval(pool, cleanupInterval)
	})
}
