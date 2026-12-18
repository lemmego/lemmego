package session

import (
	"context"
	"fmt"
	"time"

	"github.com/alexedwards/scs/mysqlstore"
	"github.com/alexedwards/scs/postgresstore"
	"github.com/alexedwards/scs/redisstore"
	"github.com/alexedwards/scs/sqlite3store"
	"github.com/gomodule/redigo/redis"
	"lemmego.org/app"
	"lemmego.org/db"
	"lemmego.org/session"
)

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
	cfg, ok := app.Lookup[*session.Config](a)
	if !ok || cfg == nil {
		return fmt.Errorf("session: no *session.Config was resolved; register the provider with the application's providers so its LoadConfig runs")
	}
	var sess *session.Session
	cookie := cfg.SessionCookie()
	sessionDriver := cfg.Driver

	switch sessionDriver {
	case session.DriverMemory:
		sess = session.New(session.NewMemoryStore(time.Minute), cookie)

	case session.DriverFile:
		sess = session.New(session.NewFileSession(cfg.Files), cookie)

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
			// Ordering, almost always: this provider has to be listed after
			// the connector that registers the connection, because Provide
			// runs in LoadProviders order and nothing has published a pool
			// yet. Said plainly, because the alternative symptom is a
			// signed-out application with a healthy-looking boot.
			return fmt.Errorf("session: driver %q needs the application's SQL connection, "+
				"but none is registered — list this provider after the database connector in LoadProviders",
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
		switch dialect := conn.Dialect(); dialect {
		case db.Postgres:
			sess = session.New(postgresstore.NewWithCleanupInterval(conn.SQLDB(), cleanupInterval), cookie)
		case db.MySQL:
			sess = session.New(mysqlstore.NewWithCleanupInterval(conn.SQLDB(), cleanupInterval), cookie)
		case db.SQLite:
			sess = session.New(sqlite3store.NewWithCleanupInterval(conn.SQLDB(), cleanupInterval), cookie)
		default:
			// SQLServer and DialectUnknown land here. Refusing at boot names
			// the real mistake; the alternative is a store issuing another
			// dialect's SQL and failing one request at a time.
			return fmt.Errorf("session: driver %q has no store for the registered connection %q (dialect %q): "+
				"supported dialects are %q, %q and %q",
				session.DriverDatabase, conn.Name(), dialect, db.Postgres, db.MySQL, db.SQLite)
		}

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
