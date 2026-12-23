package cli

// The types below name the choices a new project makes. Each is a string so
// templates can compare it directly — {{if eq .CacheDriver "redis"}} — the way
// ProjectPreset and FrontendPreset already do.
//
// Three of them have a None. That is not uniform because the subsystems are
// not: a project can run without a database, a cache or a queue, but not
// without sessions, because the HTTP server wraps its router in the session
// manager and sessions carry the CSRF token, validation errors and flash
// messages that error pages depend on.

// SQLDriver is the database backend.
//
// It is a separate question from OrmChoice: the ORM decides which library maps
// rows to structs, the driver decides what the rows are stored in. Neither
// implies the other.
type SQLDriver string

const (
	SQLNone     SQLDriver = "none"
	SQLSQLite   SQLDriver = "sqlite"
	SQLMySQL    SQLDriver = "mysql"
	SQLPostgres SQLDriver = "postgres"

	// SQLLibSQL is a libSQL server, reached over HTTP.
	//
	// It is SQLite's SQL and SQLite's DDL -- libSQL is a fork -- so migration
	// targets it as sqlite and orm uses a dialect that differs from SQLite in
	// exactly one way: its driver refuses a read-only transaction, which
	// orm.LibSQL() declares so the option is dropped rather than the request
	// failing.
	//
	// Unlike every other choice here, its address is a URL rather than a host
	// and a port, which is why the connection block carries a "url" key and
	// the environment carries DATABASE_URL for the migrator.
	SQLLibSQL SQLDriver = "libsql"
)

func (d SQLDriver) Enabled() bool { return d != "" && d != SQLNone }

// ConnectionName is the key this driver occupies under sql.connections, which
// is what DB_CONNECTION selects. It is not always the driver name: the
// Postgres connection has always been called "pgsql" while its driver value is
// "postgres".
func (d SQLDriver) ConnectionName() string {
	if d == SQLPostgres {
		return "pgsql"
	}
	return string(d)
}

// DriverName is the connection's "driver" value, and what the migrate command
// reads from DB_DRIVER.
func (d SQLDriver) DriverName() string { return string(d) }

// DefaultPort is the port the server listens on out of the box. SQLite has
// none, being a file.
func (d SQLDriver) DefaultPort() int {
	switch d {
	case SQLMySQL:
		return 3306
	case SQLPostgres:
		return 5432
	case SQLLibSQL:
		return 8080
	}
	return 0
}

// NeedsURL reports whether this driver is addressed by a URL rather than by a
// host and a port. Templates branch on it so a libSQL block does not sprout
// DB_HOST and DB_PORT it cannot use.
func (d SQLDriver) NeedsURL() bool { return d == SQLLibSQL }

// SessionStorePackage is the package that registers SESSION_DRIVER=database's
// store for this driver's dialect when imported, or "" when there is none.
// libSQL registers its connection as SQLite, so it takes SQLite's store.
func (d SQLDriver) SessionStorePackage() string {
	switch d {
	case SQLPostgres:
		return "lemmego.org/providers/session/postgresstore"
	case SQLMySQL:
		return "lemmego.org/providers/session/mysqlstore"
	case SQLSQLite, SQLLibSQL:
		return "lemmego.org/providers/session/sqlite3store"
	}
	return ""
}

// CacheDriver is where cached values are kept.
type CacheDriver string

const (
	// CacheNone leaves the cache out of the project entirely: no dependency,
	// no provider, no config file. It is not the cache module's "null" store,
	// which is registered and configured and simply misses every read.
	CacheNone   CacheDriver = "none"
	CacheFile   CacheDriver = "file"
	CacheMemory CacheDriver = "memory"
	CacheRedis  CacheDriver = "redis"
)

func (d CacheDriver) Enabled() bool { return d != "" && d != CacheNone }

// QueueDriver is where background jobs are kept.
type QueueDriver string

const (
	QueueNone  QueueDriver = "none"
	QueueSQL   QueueDriver = "sql"
	QueueRedis QueueDriver = "redis"
)

func (d QueueDriver) Enabled() bool { return d != "" && d != QueueNone }

// SessionDriver is where session data is kept.
//
// There is no None. The server builds its handler as
// session.LoadAndSave(router), and the session carries the CSRF token,
// validation errors and flash messages — an application without one cannot
// render its own error pages.
type SessionDriver string

const (
	SessionFile   SessionDriver = "file"
	SessionMemory SessionDriver = "memory"
	SessionRedis  SessionDriver = "redis"
	// SessionDatabase keeps sessions in the project's own SQL database, in a
	// `sessions` table the first migration creates. It needs a database, which
	// validate enforces.
	//
	// It is the only durable choice that costs a deployment nothing extra:
	// file needs a writable volume that outlives the container, and redis
	// needs a service. Without it a container platform with neither leaves
	// memory, which signs everybody out on every deploy.
	SessionDatabase SessionDriver = "database"
)

// FilesystemDisk is the default storage disk.
//
// There is no None, and only these two exist: the resolver understands local
// and s3 and falls back to local for anything else.
type FilesystemDisk string

const (
	DiskLocal FilesystemDisk = "local"
	DiskS3    FilesystemDisk = "s3"
)
