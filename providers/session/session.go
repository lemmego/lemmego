package session

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/alexedwards/scs/redisstore"
	"github.com/alexedwards/scs/v2"
	"github.com/gomodule/redigo/redis"
	"lemmego.org/app"
	"lemmego.org/db"
	"lemmego.org/session"
)

// DatabaseStore builds the session store for one SQL dialect over the
// application's pool. cleanupInterval is how often it sweeps expired rows.
type DatabaseStore func(pool *sql.DB, cleanupInterval time.Duration) scs.Store

var (
	databaseStoresMu sync.RWMutex
	databaseStores   = map[db.Dialect]DatabaseStore{}
)

// RegisterDatabaseStore makes SESSION_DRIVER=database available for one
// dialect. The stores register themselves when imported, one package each:
//
//	import _ "lemmego.org/providers/session/postgresstore"
//	import _ "lemmego.org/providers/session/mysqlstore"
//	import _ "lemmego.org/providers/session/sqlite3store"
//
// Importing them here instead linked all three stores into every
// application, including the SQLite one into an application that has never
// opened a SQLite database, and the store is an application's choice in the
// same way its database driver is.
func RegisterDatabaseStore(dialect db.Dialect, store DatabaseStore) {
	if store == nil {
		panic("session: RegisterDatabaseStore with a nil store for " + string(dialect))
	}
	databaseStoresMu.Lock()
	defer databaseStoresMu.Unlock()
	databaseStores[dialect] = store
}

func databaseStore(dialect db.Dialect) (DatabaseStore, bool) {
	databaseStoresMu.RLock()
	defer databaseStoresMu.RUnlock()
	store, ok := databaseStores[dialect]
	return store, ok
}

func registeredDatabaseDialects() []string {
	databaseStoresMu.RLock()
	defer databaseStoresMu.RUnlock()
	names := make([]string, 0, len(databaseStores))
	for dialect := range databaseStores {
		names = append(names, string(dialect))
	}
	sort.Strings(names)
	return names
}

// storePackages names the package that registers each dialect's store, for
// the error that tells an application which import it is missing.
var storePackages = map[db.Dialect]string{
	db.Postgres: "lemmego.org/providers/session/postgresstore",
	db.MySQL:    "lemmego.org/providers/session/mysqlstore",
	db.SQLite:   "lemmego.org/providers/session/sqlite3store",
}

type Provider struct {
	// Configure changes the session configuration after it is read from
	// SESSION_* and before it is validated:
	//
	//	&session.Provider{Configure: func(cfg *session.Config, c *app.ConfigContext) {
	//	    cfg.Cookie.SameSite = http.SameSiteStrictMode
	//	}}
	//
	// The result is published as *session.Config, which auth, the CSRF
	// middleware and tenancy read too.
	Configure func(cfg *session.Config, c *app.ConfigContext)

	sess      *session.Session
	redisPool *redis.Pool
}

// LoadConfig resolves the application's *session.Config in the configure
// phase.
func (s *Provider) LoadConfig(c *app.ConfigContext) {
	cfg := app.ResolveConfig(c, "session", session.ConfigFromEnv, s.Configure)
	cfg.Files = c.App().Path(cfg.Files)
}

func (s *Provider) Provide(a *app.ProviderContext) error {
	cfg, err := app.RequireConfig[session.Config](a, "session")
	if err != nil {
		return err
	}
	var sess *session.Session
	cookie := cfg.SessionCookie()
	sessionDriver := cfg.Driver

	switch sessionDriver {
	// The memory and file stores judge expiry by the application's clock,
	// so a test that travels past a session's lifetime finds it gone. The
	// Redis and database stores leave expiry to the server.
	case session.DriverMemory:
		store := session.NewMemoryStore(time.Minute)
		store.SetClock(a.Clock())
		sess = session.New(store, cookie)

	case session.DriverFile:
		store := session.NewFileSession(cfg.Files)
		store.SetClock(a.Clock())
		sess = session.New(store, cookie)

	case session.DriverRedis:
		address := cfg.Redis.Addr()
		password := cfg.Redis.Password
		database := cfg.Redis.DB

		pool := &redis.Pool{
			MaxIdle: 10,
			Dial: func() (redis.Conn, error) {
				opts := []redis.DialOption{redis.DialDatabase(database)}
				// The password was configured but never sent, so a session
				// against an authenticated Redis could not connect.
				if password != "" {
					opts = append(opts, redis.DialPassword(password))
				}
				conn, err := redis.Dial("tcp", address, opts...)
				if err != nil {
					return nil, fmt.Errorf("session: connecting to redis at %s: %w", address, err)
				}
				return conn, nil
			},
		}
		s.redisPool = pool
		sess = session.New(redisstore.New(pool), cookie)

	case session.DriverDatabase:
		// Borrowed, never owned: the connector that opened this pool closes
		// it at shutdown, so the store must not. None of the scs SQL stores
		// closes the handle it is given, which is what makes borrowing safe.
		conn, ok := db.Resolve(a)
		if !ok {
			// No connector: Needs starts this provider after one wherever
			// it is listed, so there is none in the providers. Said plainly,
			// because the alternative symptom is a signed-out application
			// with a healthy-looking boot.
			return fmt.Errorf("session: driver %q needs the application's SQL connection, "+
				"but none is registered — add a database connector to the providers",
				session.DriverDatabase)
		}

		// The dialect decides the store, so the configuration names the
		// capability and the connection supplies the product. Each store
		// writes its own SQL and expects its own column types, which is why
		// this cannot be one store with a dialect argument — and why the
		// `sessions` table is the application's to migrate, per dialect.
		//
		// NewWithCleanupInterval rather than New, so the sweep interval is
		// this package's decision and not a library default that could
		// change. Five minutes against a lifetime measured in hours leaves
		// an expired row for at most a sweep, and costs one indexed DELETE.
		const cleanupInterval = 5 * time.Minute
		dialect := conn.Dialect()
		store, ok := databaseStore(dialect)
		if !ok {
			// Refusing at boot names the real mistake; the alternative is a
			// store issuing another dialect's SQL and failing one request at
			// a time. A dialect with a store package names the import.
			if pkg, known := storePackages[dialect]; known {
				return fmt.Errorf("session: driver %q has no store registered for the connection %q (dialect %q): "+
					"import _ %q to register it", session.DriverDatabase, conn.Name(), dialect, pkg)
			}
			return fmt.Errorf("session: driver %q has no store for the registered connection %q (dialect %q): "+
				"stores exist for %q, %q and %q; registered: %v",
				session.DriverDatabase, conn.Name(), dialect, db.Postgres, db.MySQL, db.SQLite, registeredDatabaseDialects())
		}
		sess = session.New(store(conn.SQLDB(), cleanupInterval), cookie)

	default:
		return fmt.Errorf("session: unsupported driver %q (supported: %s, %s, %s, %s)",
			sessionDriver, session.DriverMemory, session.DriverFile, session.DriverRedis,
			session.DriverDatabase)
	}

	sess.Lifetime = cfg.Lifetime
	s.sess = sess
	return a.Register(sess)
}

// Shutdown stops store maintenance before the connector closes any borrowed pool.
func (s *Provider) Shutdown(context.Context) error {
	if s.sess != nil {
		if store, ok := s.sess.Store.(interface{ StopCleanup() }); ok {
			store.StopCleanup()
		}
		s.sess = nil
	}
	if s.redisPool != nil {
		pool := s.redisPool
		s.redisPool = nil
		return pool.Close()
	}
	return nil
}

func Get(a app.App) *session.Session {
	return app.Get[*session.Session](a)
	// return a.Service(reflect.TypeOf(&session.Session{})).(*session.Session)
}

// Needs orders the session provider after the database connector, whose
// connection SESSION_DRIVER=database stores sessions on. It is optional
// because every other driver does without one; the database driver with no
// connection still refuses to boot, saying so.
func (p *Provider) Needs() []app.Key {
	return []app.Key{app.KeyOf[db.Connection]().Optional()}
}

// Provides declares the session store this provider registers.
func (p *Provider) Provides() []app.Key {
	return []app.Key{app.KeyOf[*session.Session]()}
}
