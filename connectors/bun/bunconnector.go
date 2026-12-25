// Package bunconnector wires Bun into the application lifecycle: it opens the
// connection and publishes it to the service container.
//
// Import it by name, bunconnector "lemmego.org/connectors/bun", since its name is not
// its path's last element: goimports leaves a named import alone, and
// beside an unnamed one it adds a second.
package bunconnector

import (
	"context"
	"database/sql"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/mysqldialect"
	"github.com/uptrace/bun/dialect/pgdialect"
	"github.com/uptrace/bun/dialect/sqlitedialect"
	"github.com/uptrace/bun/driver/pgdriver"
	"lemmego.org/app"
	"lemmego.org/db"
	"lemmego.org/db/dbserver"
	"lemmego.org/factory"
	"lemmego.org/gpa"
	gpabun "lemmego.org/gpa/adapters/bun"
)

type Provider struct {
	gpaProvider gpa.Provider
	UseGPA      bool

	// Connection selects a connection from db.Config.Connections by name.
	// Empty means db.Config.Default, which is DB_CONNECTION.
	Connection string

	// Configure changes the database configuration after it is read from
	// DB_* and before it is validated. The result is published as
	// *db.Config, which the queue, apptest and every other connector read.
	Configure func(cfg *db.Config, c *app.ConfigContext)

	sqlDB    *sql.DB
	bunDB    *bun.DB
	connName string
	dialect  db.Dialect
}

func (b *Provider) AddCommands() []app.Command {
	return []app.Command{
		genBunModelCmd,
		genBunRepoCmd,
	}
}

// SQLDB returns the underlying connection. It is half of db.Connection, and
// is spelled the same way in every connector so the seam has one name.
func (b *Provider) SQLDB() *sql.DB {
	return b.sqlDB
}

// Dialect reports the SQL flavour of the open connection.
func (b *Provider) Dialect() db.Dialect { return b.dialect }

// Name reports which db.Config connection this connection was built from.
func (b *Provider) Name() string { return b.connName }

// LoadConfig resolves the application's *db.Config from DB_* and the
// Configure hook, in the configure phase.
func (b *Provider) LoadConfig(c *app.ConfigContext) {
	cfg := app.ResolveConfig(c, "db", db.ConfigFromEnv, b.Configure)
	if b.Connection != "" {
		if _, ok := cfg.Connections[b.Connection]; !ok {
			c.Problem("db", fmt.Errorf("bunconnector: Provider.Connection names %q, which is not a configured connection", b.Connection))
		}
	}
}

func (b *Provider) Provide(a *app.ProviderContext) error {
	conn, connName, err := db.ConnectionFor(a, b.Connection)
	if err != nil {
		return err
	}
	dbConfig := conn.GPA()

	if b.UseGPA {
		provider, err := gpabun.NewProvider(dbConfig)
		if err != nil {
			return err
		}
		b.sqlDB = provider.DB().(*sql.DB)
		if err := a.Register(provider); err != nil {
			return err
		}
		b.bunDB = provider.Bun()
		// The process-wide default gpa.MustGet finds; an application that
		// shares its process (apptest) only fills an empty slot, and its own
		// code reaches its provider through its container. See
		// app.WithSharedProcess.
		if !app.SharesProcess(a) {
			gpa.RegisterDefault(provider)
		} else {
			gpa.RegisterDefaultIfAbsent(provider)
		}
		b.gpaProvider = provider
	} else {
		bunDB, err := NewBunConnection(dbConfig)
		if err != nil {
			return err
		}
		b.sqlDB = bunDB.DB
		if err := a.Register(bunDB); err != nil {
			return err
		}
		b.bunDB = bunDB
	}

	// Once, at boot: a MariaDB server opened as mysql, or a MySQL one as
	// mariadb, would boot and then fail on the particular queries whose SQL
	// the two spell differently. See dbserver. The GPA provider has asked
	// already, when it opened.
	if b.gpaProvider == nil {
		if err := dbserver.Verify(context.Background(), b.sqlDB, dbConfig.Driver); err != nil {
			return fmt.Errorf("bunconnector: connection %q: %w", connName, err)
		}
	}

	b.connName = connName
	b.dialect, _ = db.ParseDialect(dbConfig.Driver)

	// Outside the branch above on purpose. The two arms register mutually
	// exclusive products — a *gpabun.Provider or a *bun.DB — so before the
	// seam existed there was no type a framework package could ask for that
	// was present in both modes.
	if _, err = db.Register(a, b); err != nil {
		return err
	}
	// Test factories save through Bun: see FactoryPersister.
	_, err = factory.Register(a, FactoryPersister{DB: b.bunDB})
	return err
}

// FactoryPersister saves the values lemmego.org/factory makes with Bun's
// insert, which writes a generated key back, running the model's
// BeforeCreate(ctx) and AfterCreate(ctx) hooks around it as a repository
// does (gpa.BeforeCreateHook, gpa.AfterCreateHook). The provider registers
// one for its connection, so apptest's a.Create works with no setup.
type FactoryPersister struct{ DB *bun.DB }

// Persist inserts value, a pointer to a model.
func (p FactoryPersister) Persist(ctx context.Context, value any) error {
	if hook, ok := value.(gpa.BeforeCreateHook); ok {
		if err := hook.BeforeCreate(ctx); err != nil {
			return err
		}
	}
	if _, err := p.DB.NewInsert().Model(value).Exec(ctx); err != nil {
		return err
	}
	if hook, ok := value.(gpa.AfterCreateHook); ok {
		return hook.AfterCreate(ctx)
	}
	return nil
}

func (b *Provider) Shutdown(ctx context.Context) error {
	if b.gpaProvider != nil {
		gpa.Registry().Unregister("default", b.gpaProvider)
		b.gpaProvider = nil
	}
	if b.sqlDB != nil {
		return b.sqlDB.Close()
	}
	return nil
}

func NewBunConnection(config gpa.Config) (*bun.DB, error) {
	var sqlDB *sql.DB
	var err error

	switch strings.ToLower(config.Driver) {
	case "postgres", "postgresql":
		sqlDB = sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(buildPostgresDSN(config))))
	case "mysql", "mariadb":
		sqlDB, err = openMySQL(config)
	case "sqlite", "sqlite3":
		sqlDB, err = openSQLite(config)
	default:
		return nil, fmt.Errorf("unsupported driver: %s", config.Driver)
	}

	if err != nil {
		return nil, fmt.Errorf("failed to connect to database: %w", err)
	}

	if config.MaxOpenConns > 0 {
		sqlDB.SetMaxOpenConns(config.MaxOpenConns)
	}
	if config.MaxIdleConns > 0 {
		sqlDB.SetMaxIdleConns(config.MaxIdleConns)
	}
	if config.ConnMaxLifetime > 0 {
		sqlDB.SetConnMaxLifetime(config.ConnMaxLifetime)
	}
	if config.ConnMaxIdleTime > 0 {
		sqlDB.SetConnMaxIdleTime(config.ConnMaxIdleTime)
	}

	var bunDB *bun.DB
	switch strings.ToLower(config.Driver) {
	case "postgres", "postgresql":
		bunDB = bun.NewDB(sqlDB, pgdialect.New())
	case "mysql", "mariadb":
		bunDB = bun.NewDB(sqlDB, mysqldialect.New(mysqldialect.WithTimeLocation(mysqlTimeLocation(config))))
	case "sqlite", "sqlite3":
		bunDB = bun.NewDB(sqlDB, sqlitedialect.New())
	}

	return bunDB, nil
}

func openMySQL(config gpa.Config) (*sql.DB, error) {
	if config.ConnectionURL != "" {
		return sql.Open("mysql", config.ConnectionURL)
	}
	mysqlConfig := mysql.Config{
		User:   config.Username,
		Passwd: config.Password,
		Net:    "tcp",
		Addr:   fmt.Sprintf("%s:%d", config.Host, config.Port),
		DBName: config.Database,
	}
	return sql.Open("mysql", mysqlConfig.FormatDSN())
}

func openSQLite(config gpa.Config) (*sql.DB, error) {
	if config.ConnectionURL != "" {
		return sql.Open("sqlite", config.ConnectionURL)
	}
	return sql.Open("sqlite", config.Database)
}

// =====================================
// Helper Functions
// =====================================

func buildPostgresDSN(config gpa.Config) string {
	if config.ConnectionURL != "" {
		return config.ConnectionURL
	}

	query := url.Values{"sslmode": {"disable"}}
	if config.SSL.Enabled {
		query.Set("sslmode", config.SSL.Mode)
		if config.SSL.CertFile != "" {
			query.Set("sslcert", config.SSL.CertFile)
		}
		if config.SSL.KeyFile != "" {
			query.Set("sslkey", config.SSL.KeyFile)
		}
		if config.SSL.CAFile != "" {
			query.Set("sslrootcert", config.SSL.CAFile)
		}
	}
	return postgresURL(config, query)
}

func buildMySQLDSN(config gpa.Config) string {
	if config.ConnectionURL != "" {
		return config.ConnectionURL
	}

	dsn := fmt.Sprintf("%s:%s@tcp(%s:%d)/%s?charset=utf8mb4&parseTime=True&loc=Local",
		config.Username, config.Password, config.Host, config.Port, config.Database)

	if config.SSL.Enabled {
		dsn += "&tls=" + config.SSL.Mode
	}

	return dsn
}

func SupportedDrivers() []string {
	return []string{"postgres", "postgresql", "mysql", "sqlite", "sqlite3"}
}

func Get(a app.App) *gpabun.Provider {
	return app.Get[*gpabun.Provider](a)
}

// mysqlTimeLocation is the zone the MySQL driver reads a DATETIME in: the
// connection URL's loc, or UTC, the driver's default and what the connection
// built from the configuration's fields uses. Bun's MySQL dialect writes a
// time.Time into its SQL as the wall clock the value carries, so without
// this a local time was stored as the local wall clock and read back as
// though it were UTC, off by the zone offset of the machine that wrote it.
func mysqlTimeLocation(config gpa.Config) string {
	if config.ConnectionURL == "" {
		return "UTC"
	}
	if cfg, err := mysql.ParseDSN(config.ConnectionURL); err == nil && cfg.Loc != nil {
		if _, err := time.LoadLocation(cfg.Loc.String()); err == nil {
			return cfg.Loc.String()
		}
	}
	return "UTC"
}

// postgresURL builds a postgres:// URL with every part escaped, so a
// password holding @, /, # or % reaches the server as written rather than
// being read as the end of the user info or the start of a path.
func postgresURL(config gpa.Config, query url.Values) string {
	u := &url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(config.Username, config.Password),
		Host:     net.JoinHostPort(config.Host, strconv.Itoa(config.Port)),
		Path:     "/" + config.Database,
		RawQuery: query.Encode(),
	}
	return u.String()
}

// Provides declares what the connector registers, so a provider needing the
// connection starts after it wherever either is listed.
func (b *Provider) Provides() []app.Key {
	return []app.Key{app.KeyOf[db.Connection](), app.KeyOf[*bun.DB]()}
}
