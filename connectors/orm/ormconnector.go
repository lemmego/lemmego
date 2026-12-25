// Package ormconnector wires the Lemmego ORM into the application lifecycle.
//
// It opens the connection, publishes *orm.DB to the service container, makes
// it the connection every context of the application carries — so
// orm.Model[T]() queries made with a request's, a job's or a command's
// context run on it — and optionally registers a GPA provider so code
// written against gpa.Repository[T] keeps working.
//
// Import it by name, ormconnector "lemmego.org/connectors/orm", since its name is not
// its path's last element: goimports leaves a named import alone, and
// beside an unnamed one it adds a second.
package ormconnector

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"

	"lemmego.org/app"
	"lemmego.org/db"
	"lemmego.org/db/dbdriver"
	"lemmego.org/db/dbserver"
	"lemmego.org/db/stmtcache"
	"lemmego.org/event"
	"lemmego.org/factory"
	"lemmego.org/gpa"
	gpaorm "lemmego.org/gpa/adapters/orm"
	"lemmego.org/migration"
	"lemmego.org/observe"
	"lemmego.org/orm"
)

// init tells events how to find a context's ambient transaction, so work
// that must wait for a commit — an event broadcast to browsers — can, with
// no import of the ORM in the event package.
func init() {
	event.SetTransactionResolver(func(ctx context.Context) (event.AfterCommitter, bool) {
		tx, ok := orm.TxFrom(ctx)
		if !ok {
			return nil, false
		}
		return tx, true
	})
}

// Provider connects the ORM during application bootstrap.
type Provider struct {
	gpaProvider gpa.Provider
	// UseGPA additionally registers a gpaorm provider, so repositories
	// resolved through gpa.MustGet keep working while code migrates over.
	UseGPA bool

	// Connection selects a connection from db.Config.Connections by name.
	// Empty means db.Config.Default, which is DB_CONNECTION.
	Connection string

	// Configure changes the database configuration after it is read from
	// DB_* and before it is validated — to add a second connection, say, or
	// to size the pool in code:
	//
	//	&ormconnector.Provider{Configure: func(cfg *db.Config, c *app.ConfigContext) {
	//	    cfg.Connections[cfg.Default] = withPool(cfg.Connections[cfg.Default])
	//	}}
	//
	// The result is published as *db.Config, which the queue, apptest and
	// every other connector read too.
	Configure func(cfg *db.Config, c *app.ConfigContext)

	// Options are passed to orm.Open, so an application can configure the
	// handle this provider builds.
	//
	// The one that matters today is orm.WithTenantEnter: a multi-tenant
	// application needs the database told which tenant a transaction is for
	// at the moment it opens, and the hook that does it has to be installed
	// on the handle. Without a way to pass it here, such an application
	// cannot use this provider at all — it has to open its own connection
	// and give up everything else the provider does.
	Options []orm.Option

	// Driver is the registered database/sql driver name to open, when it is
	// not the one the dialect is named after.
	//
	// For an instrumented driver — see ConnectWith. The dialect still comes
	// from configuration, so `lemmego migrate` and the ORM stay in step.
	Driver string

	// Observe opens the pool through observe.Wrap, so lemmego.org/observe
	// records every statement run on this connection — by the ORM, raw
	// SQL, and the queue, session store and anything else borrowing the
	// connection — with no driver of the application's own to register.
	// It wraps Driver when that is set, and the driver DB_DRIVER names
	// otherwise; a driver that is already wrapped is not wrapped twice.
	// What observe keeps, and whether it records at all, is still decided
	// by OBSERVE_ENABLED and the observe provider.
	Observe bool

	db       *orm.DB
	sqlDB    *sql.DB
	connName string
	dialect  db.Dialect
}

// LoadConfig resolves the application's *db.Config from DB_* and the
// Configure hook, in the configure phase.
func (p *Provider) LoadConfig(c *app.ConfigContext) {
	cfg := app.ResolveConfig(c, "db", db.ConfigFromEnv, p.Configure)
	if p.Connection != "" {
		if _, ok := cfg.Connections[p.Connection]; !ok {
			c.Problem("db", fmt.Errorf("ormconnector: Provider.Connection names %q, which is not a configured connection", p.Connection))
		}
	}
}

// Provide opens the connection and registers it with the application.
func (p *Provider) Provide(a *app.ProviderContext) error {
	settings, connName, err := db.ConnectionFor(a, p.Connection)
	if err != nil {
		return err
	}

	// The application's clock stamps CreatedAt, UpdatedAt and DeletedAt, so
	// a test that freezes it knows the stamp. First, so an Option of the
	// application's own has the last word.
	options := append([]orm.Option{orm.WithClock(a.Clock())}, p.Options...)
	open := p.Driver
	if p.Observe {
		if open, err = observedDriver(settings, open); err != nil {
			return err
		}
	}
	ormDB, err := ConnectWith(settings, open, options...)
	if err != nil {
		return err
	}
	// Once, at boot: a MariaDB server opened as mysql, or a MySQL one as
	// mariadb, would boot and then fail on the particular queries whose SQL
	// the two spell differently. See dbserver.
	if err := dbserver.Verify(context.Background(), ormDB.SQLDB(), settings.Driver); err != nil {
		_ = ormDB.Close()
		return fmt.Errorf("ormconnector: connection %q: %w", connName, err)
	}
	p.db = ormDB
	p.sqlDB = ormDB.SQLDB()
	p.connName = connName
	p.dialect, _ = db.ParseDialect(settings.Driver)

	if err := a.Register(ormDB); err != nil {
		return err
	}

	if p.UseGPA {
		provider := gpaorm.New(ormDB)
		if err := provider.Configure(settings.GPA()); err != nil {
			return err
		}
		if err := a.Register(provider); err != nil {
			return err
		}
		// The process-wide default gpa.MustGet finds; an application that
		// shares its process (apptest) only fills an empty slot, and its own
		// code reaches its provider through its container. See
		// app.WithSharedProcess.
		if !app.SharesProcess(a) {
			gpa.RegisterDefault(provider)
		} else {
			gpa.RegisterDefaultIfAbsent(provider)
		}
		p.gpaProvider = provider
	}

	// Publish the connection under the shared seam so framework packages
	// that need a table can find it without naming *orm.DB. This is outside
	// the UseGPA branch on purpose: the seam is about the pool, not about
	// which abstraction the application writes its own queries through.
	registered, err := db.Register(a, p)
	if err != nil || !registered {
		return err
	}
	// Test factories save with orm.Create: see FactoryPersister.
	if _, err := factory.Register(a, FactoryPersister{DB: ormDB}); err != nil {
		return err
	}
	// The connection that owns the seam is also every context's default:
	// a request's, a job's, a command's and apptest's carry it, so
	// orm.Model[T]() queries made with one run here. It costs a request
	// nothing — no middleware, no allocation. See orm.Model.
	return a.SetContextValue(orm.ContextEntry(ormDB))
}

// FactoryPersister saves the values lemmego.org/factory makes with
// orm.Create: in the transaction or on the connection the context carries —
// so a factory's rows join an orm.Transaction the test opened — and on DB
// when it carries none. The provider registers one for its connection, so
// apptest's a.Create works with no setup.
type FactoryPersister struct{ DB *orm.DB }

// Persist inserts value, a pointer to a model.
func (p FactoryPersister) Persist(ctx context.Context, value any) error {
	_, err := orm.Create(ctx, value)
	if errors.Is(err, orm.ErrNoConnection) && p.DB != nil {
		_, err = orm.Create(orm.WithConnection(ctx, p.DB), value)
	}
	return err
}

// AddCommands contributes the descriptor generator as a CLI command, so the
// framework gains `orm:fields` without the CLI module needing to depend on the
// ORM.
func (p *Provider) AddCommands() []app.Command {
	return []app.Command{genFieldsCmd}
}

// Shutdown closes the connection.
func (p *Provider) Shutdown(ctx context.Context) error {
	if p.gpaProvider != nil {
		gpa.Registry().Unregister("default", p.gpaProvider)
		p.gpaProvider = nil
	}
	if p.db != nil {
		// Through the handle, so its prepared statements are closed before
		// the pool they were prepared on.
		return p.db.Close()
	}
	if p.sqlDB != nil {
		return p.sqlDB.Close()
	}
	return nil
}

// DB returns the ORM handle, once Provide has run.
func (p *Provider) DB() *orm.DB { return p.db }

// SQLDB returns the underlying connection, which is what the migration module
// takes. It is also half of db.Connection.
func (p *Provider) SQLDB() *sql.DB { return p.sqlDB }

// Dialect reports the SQL flavour of the open connection, completing
// db.Connection along with Name.
func (p *Provider) Dialect() db.Dialect { return p.dialect }

// Name reports which db.Config connection this connection was built from.
func (p *Provider) Name() string { return p.connName }

// Connect opens a connection and wraps it in an ORM handle.
//
// The DSN is settings.DSN(), the builder `lemmego migrate` uses too, so the
// ORM and the migrator always resolve the same database from the same
// settings. The pool settings are applied to the *sql.DB.
func Connect(settings db.ConnectionConfig, options ...orm.Option) (*orm.DB, error) {
	return ConnectWith(settings, "", options...)
}

// ConnectWith opens the connection through a named database/sql driver,
// rather than the one the dialect is named after.
//
// For an instrumented driver. A wrapper is registered under a name of its own
// — sql.Register panics on a duplicate, so it cannot take "pgx" — and
// Connect opens the canonical name, so there was no way to reach one. The
// dialect still comes from the configured driver, which is what keeps
// `lemmego migrate` and the ORM generating the same SQL.
//
//	sql.Register("postgres-observed", observe.Wrap(stdlib.GetDefaultDriver()))
//	&ormconnector.Provider{Driver: "postgres-observed"}
//
// An empty name means the canonical one, so this is Connect. Postgres is
// opened through pgx whichever spelling of it is named: see dbdriver.
func ConnectWith(settings db.ConnectionConfig, open string, options ...orm.Option) (*orm.DB, error) {
	driver, err := driverName(settings.Driver)
	if err != nil {
		return nil, err
	}
	// From settings.Driver, not driver: see DialectFor on why normalising
	// first would lose the libSQL capability.
	dialect, err := DialectFor(settings.Driver)
	if err != nil {
		return nil, err
	}

	// The dialect is already decided, so the name below is only what
	// database/sql is asked to open.
	open = dbdriver.Name(strings.TrimSpace(open))
	if open == "" {
		open = registeredDriverFor(settings.Driver, driver)
	}
	if err := dbdriver.Registered(open); err != nil {
		return nil, fmt.Errorf("ormconnector: %w", err)
	}

	dsn, err := settings.DSN()
	if err != nil {
		return nil, fmt.Errorf("ormconnector: %w", err)
	}

	if driver == migration.DriverMySQL {
		dsn = ensureMySQLParams(dsn)
	}

	sqlDB, err := sql.Open(open, dsn)
	if err != nil {
		return nil, fmt.Errorf("ormconnector: cannot open %s: %w", open, err)
	}

	if settings.MaxOpenConns > 0 {
		sqlDB.SetMaxOpenConns(settings.MaxOpenConns)
	}
	if settings.MaxIdleConns > 0 {
		sqlDB.SetMaxIdleConns(settings.MaxIdleConns)
	}
	if settings.ConnMaxLifetime > 0 {
		sqlDB.SetConnMaxLifetime(settings.ConnMaxLifetime)
	}
	if settings.ConnMaxIdleTime > 0 {
		sqlDB.SetConnMaxIdleTime(settings.ConnMaxIdleTime)
	}

	// The statement cache from configuration comes first, so an Option the
	// application passes — orm.WithStatementCache included — has the last
	// word.
	options = append([]orm.Option{orm.WithStatementCache(statementCacheSize(settings, driver, dsn))}, options...)
	return orm.Open(sqlDB, dialect, options...), nil
}

// statementCacheSize is the size of the ORM's prepared-statement cache for
// settings, or zero to turn it off.
//
// A MySQL DSN asking for interpolateParams=true turns it off as well: that
// setting is a request to send no prepared statements at all, and the
// binary protocol a prepared statement answers in is not the text protocol
// interpolation reads, so values such as FLOAT columns could come back
// spelled differently.
//
// On Postgres it is always off, and DB_STATEMENT_CACHE and
// DB_STATEMENT_CACHE_SIZE do not apply — set on a Postgres connection, either
// fails config:check and boot rather than being ignored. pgx prepares and caches every
// parameterised statement on each connection by itself, so a second cache in
// front of it prepared each statement twice for no measurable gain — a
// one-row read took the same time either way, and the HTTP benchmark served
// slightly more requests without it — and broke the second cache's recovery
// from a schema change: pgx names a statement it is asked to prepare after
// its text, so the unprepared retry met the stale statement again.
func statementCacheSize(settings db.ConnectionConfig, driver, dsn string) int {
	if driver == migration.DriverPostgres || settings.DisableStatementCache {
		return 0
	}
	if driver == migration.DriverMySQL && mysqlInterpolates(dsn) {
		return 0
	}
	if settings.StatementCacheSize > 0 {
		return settings.StatementCacheSize
	}
	return stmtcache.DefaultSize
}

// mysqlInterpolates reports whether a go-sql-driver/mysql DSN sets
// interpolateParams=true.
func mysqlInterpolates(dsn string) bool {
	_, query, ok := strings.Cut(dsn, "?")
	if !ok {
		return false
	}
	for _, part := range strings.Split(query, "&") {
		key, value, _ := strings.Cut(part, "=")
		if strings.EqualFold(key, "interpolateParams") {
			enabled, err := strconv.ParseBool(value)
			return err == nil && enabled
		}
	}
	return false
}

// DialectFor maps a driver name onto an ORM dialect.
//
// It accepts both the canonical names the migration module uses and the
// aliases db.ParseDialect knows, because it is called with the driver as
// CONFIGURED rather than after normalisation. That distinction is
// load-bearing: driverName collapses every SQLite-family spelling onto
// "sqlite" so the ORM and `lemmego migrate` open the same database under the
// same name, and collapsing happens before a dialect is chosen — so a dialect
// picked from the normalised name can only ever be orm.SQLite().
//
// libSQL is the case that makes it matter. Its SQL is SQLite's, so it must
// normalise to "sqlite" for migration's DDL; but its driver refuses a
// read-only transaction, and orm.LibSQL() is sqliteDialect carrying exactly
// that one difference. Resolving it to orm.SQLite() would silently restore an
// option lemmego/tenancy passes on every read path and libSQL answers "read
// only transactions are not supported" to.
func DialectFor(driver string) (orm.Dialect, error) {
	switch strings.ToLower(strings.TrimSpace(driver)) {
	case DriverLibSQL:
		return orm.LibSQL(), nil
	case migration.DriverSQLite, "sqlite3":
		return orm.SQLite(), nil
	case migration.DriverMySQL:
		return orm.MySQL(), nil
	case "mariadb":
		// MySQL's SQL with MariaDB's row-locking clause: LOCK IN SHARE MODE
		// for a shared lock, and no FOR UPDATE OF.
		return orm.MariaDB(), nil
	case migration.DriverPostgres, "postgresql", "pgsql", "pgx":
		return orm.Postgres(), nil
	}
	return nil, fmt.Errorf("ormconnector: unsupported driver %q, want one of %s",
		driver, strings.Join(SupportedDrivers(), ", "))
}

// DriverLibSQL is the configured driver name for a libSQL server, and also the
// name github.com/tursodatabase/libsql-client-go registers with database/sql.
const DriverLibSQL = "libsql"

// driverName normalises the aliases people write in configuration.
// driverName normalises a configured driver onto the name the migration
// module uses, so the ORM and `lemmego migrate` always open the same database
// under the same driver name.
//
// The spellings live in db.ParseDialect, which is the one normaliser the
// framework shares. This function adds only what is specific to the ORM:
// rejecting a dialect that migration cannot target. TestDialectNamesMatch
// pins the two vocabularies together.
func driverName(driver string) (string, error) {
	if strings.TrimSpace(driver) == "" {
		return "", fmt.Errorf("ormconnector: no database driver configured")
	}
	switch dialect, known := db.ParseDialect(driver); {
	case !known, dialect == db.SQLServer:
		return "", fmt.Errorf("ormconnector: unsupported driver %q, want one of %s",
			driver, strings.Join(SupportedDrivers(), ", "))
	default:
		return string(dialect), nil
	}
}

// registeredDriverFor answers which name to hand database/sql.
//
// Normally the canonical dialect name, which is also what the driver packages
// register. libSQL is one exception: it normalises to "sqlite" for the
// dialect and for migration, but the driver registered with database/sql is
// "libsql", so opening "sqlite" would either fail or — worse, on a project
// that also imports a SQLite driver — open a local file and look like it
// worked.
//
// Postgres is the other: whatever its spelling, it is opened through pgx,
// which registers "pgx".
func registeredDriverFor(configured, canonical string) string {
	if strings.EqualFold(strings.TrimSpace(configured), DriverLibSQL) {
		return DriverLibSQL
	}
	return dbdriver.Name(canonical)
}

// SupportedDrivers lists the drivers the connector can open. It is deliberately
// the same set the migration module supports, plus libSQL, which migration
// targets as sqlite; SQL Server is absent from both.
func SupportedDrivers() []string {
	return []string{migration.DriverSQLite, migration.DriverMySQL, migration.DriverPostgres, DriverLibSQL}
}

// ensureMySQLParams adds the connection settings the MySQL driver needs to
// hand back usable timestamps.
//
// Without parseTime the driver returns DATETIME columns as []byte, and any
// model with a time.Time field fails to scan with "unsupported Scan, storing
// driver.Value type []uint8 into type *time.Time" — a confusing error a long
// way from its cause. loc=UTC matches the UTC the ORM stamps automatic
// timestamps in, so values round-trip unchanged.
//
// A setting the caller specified explicitly is always left alone.
func ensureMySQLParams(dsn string) string {
	base, query, hasQuery := strings.Cut(dsn, "?")
	if !hasQuery {
		base = dsn
	}

	existing := map[string]bool{}
	parts := []string{}
	for _, part := range strings.Split(query, "&") {
		if part == "" {
			continue
		}
		key, _, _ := strings.Cut(part, "=")
		existing[strings.ToLower(key)] = true
		parts = append(parts, part)
	}

	if !existing["parsetime"] {
		parts = append(parts, "parseTime=true")
	}
	if !existing["loc"] {
		parts = append(parts, "loc=UTC")
	}
	return base + "?" + strings.Join(parts, "&")
}

// Get returns the ORM handle from the service container.
func Get(a app.App) *orm.DB { return app.Get[*orm.DB](a) }

// Provides declares what the connector registers, so a provider needing the
// connection starts after it wherever either is listed.
func (p *Provider) Provides() []app.Key {
	return []app.Key{app.KeyOf[db.Connection](), app.KeyOf[*orm.DB]()}
}

// observedMu guards registering observed drivers, which database/sql allows
// once per name.
var observedMu sync.Mutex

// observedDriver registers, once per process, the driver the connection
// would open wrapped by observe.Wrap, and returns the name it is registered
// under.
func observedDriver(settings db.ConnectionConfig, open string) (string, error) {
	base := dbdriver.Name(strings.TrimSpace(open))
	if base == "" {
		driver, err := driverName(settings.Driver)
		if err != nil {
			return "", err
		}
		base = registeredDriverFor(settings.Driver, driver)
	}
	if err := dbdriver.Registered(base); err != nil {
		return "", fmt.Errorf("ormconnector: %w", err)
	}
	name := "lemmego-observed-" + base

	observedMu.Lock()
	defer observedMu.Unlock()
	if slices.Contains(sql.Drivers(), name) {
		return name, nil
	}
	// sql.Open does not connect: it finds the registered driver, which is
	// all that is wanted from it.
	probe, err := sql.Open(base, "")
	if err != nil {
		return "", fmt.Errorf("ormconnector: Observe: %w", err)
	}
	wrapped := observe.Wrap(probe.Driver())
	_ = probe.Close()
	sql.Register(name, wrapped)
	return name, nil
}
