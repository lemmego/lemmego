package session

import (
	"context"
	"database/sql"
	"fmt"
	"sync"
	"time"

	"github.com/alexedwards/scs/redisstore"
	"github.com/alexedwards/scs/v2"
	"github.com/gomodule/redigo/redis"
	"lemmego.org/app"
	"lemmego.org/db"
	"lemmego.org/session"
	"lemmego.org/session/sqlstore"
)

// DatabaseStore builds the session store for one SQL dialect over the
// application's pool. cleanupInterval is how often it sweeps expired rows.
//
// Deprecated: SESSION_DRIVER=database uses lemmego.org/session/sqlstore on
// every dialect, so no store needs registering; set Provider.Store for a store
// of your own. RegisterDatabaseStore is removed in v0.9.0.
type DatabaseStore func(pool *sql.DB, cleanupInterval time.Duration) scs.Store

var (
	databaseStoresMu sync.RWMutex
	databaseStores   = map[db.Dialect]DatabaseStore{}
)

// RegisterDatabaseStore replaces the store SESSION_DRIVER=database uses for
// one dialect.
//
// Deprecated: the database driver keeps sessions with
// lemmego.org/session/sqlstore on SQLite, MySQL, MariaDB and PostgreSQL alike,
// and Provider.Store takes a store of your own. A store registered here is
// still used for its dialect until v0.9.0, when this is removed.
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

	// Store keeps the sessions instead of the store SESSION_DRIVER names —
	// any scs.Store, such as one over a cache the application already runs.
	// The rest of the configuration (lifetime, cookie) still applies.
	Store scs.Store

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

	switch {
	case s.Store != nil:
		sess = session.New(s.Store, cookie)

	// The memory, file and database stores judge expiry by the
	// application's clock, so a test that travels past a session's lifetime
	// finds it gone. The Redis store leaves expiry to the server.
	case sessionDriver == session.DriverMemory:
		store := session.NewMemoryStore(time.Minute)
		store.SetClock(a.Clock())
		sess = session.New(store, cookie)

	case sessionDriver == session.DriverFile:
		store := session.NewFileSession(cfg.Files)
		store.SetClock(a.Clock())
		sess = session.New(store, cookie)

	case sessionDriver == session.DriverRedis:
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

	case sessionDriver == session.DriverDatabase:
		// Borrowed, never owned: the connector that opened this pool closes
		// it at shutdown, so the store must not, and Shutdown stops its sweep
		// first.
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

		// One store for every dialect, writing the dialect's SQL against
		// the sessions table its migration creates; expiry is judged by the
		// application's clock. A store registered for the dialect (the
		// deprecated RegisterDatabaseStore) is used instead until v0.9.0.
		dialect := conn.Dialect()
		if register, ok := databaseStore(dialect); ok {
			sess = session.New(register(conn.SQLDB(), sqlstore.DefaultCleanupInterval), cookie)
			break
		}
		store, err := sqlstore.New(conn)
		if err != nil {
			return fmt.Errorf("session: driver %q on the connection %q: %w", session.DriverDatabase, conn.Name(), err)
		}
		store.SetClock(a.Clock())
		sess = session.New(store, cookie)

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
