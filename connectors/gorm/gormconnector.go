// Package gormconnector wires GORM into the application lifecycle: it opens the
// connection and publishes it to the service container.
//
// Import it by name, gormconnector "lemmego.org/connectors/gorm", since its name is not
// its path's last element: goimports leaves a named import alone, and
// beside an unnamed one it adds a second.
package gormconnector

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/driver/sqlserver"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"gorm.io/gorm/schema"
	"lemmego.org/app"
	"lemmego.org/db"
	"lemmego.org/db/dbserver"
	"lemmego.org/factory"
	"lemmego.org/gpa"
	gpagorm "lemmego.org/gpa/adapters/gorm"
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

	gormConfig *gorm.Config
	sqlDB      *sql.DB
	gormDB     *gorm.DB
	connName   string
	dialect    db.Dialect
}

func (g *Provider) WithGORMConfig(config *gorm.Config) *Provider {
	g.gormConfig = config
	return g
}

func (g *Provider) AddCommands() []app.Command {
	return []app.Command{
		genGormModelCmd,
		genGormRepoCmd,
	}
}

// SQLDB returns the underlying connection. It is half of db.Connection, and
// is spelled the same way in every connector so the seam has one name.
func (g *Provider) SQLDB() *sql.DB {
	return g.sqlDB
}

// Dialect reports the SQL flavour of the open connection.
func (g *Provider) Dialect() db.Dialect { return g.dialect }

// Name reports which db.Config connection this connection was built from.
func (g *Provider) Name() string { return g.connName }

// LoadConfig resolves the application's *db.Config from DB_* and the
// Configure hook, in the configure phase.
func (g *Provider) LoadConfig(c *app.ConfigContext) {
	cfg := app.ResolveConfig(c, "db", db.ConfigFromEnv, g.Configure)
	if g.Connection != "" {
		if _, ok := cfg.Connections[g.Connection]; !ok {
			c.Problem("db", fmt.Errorf("gormconnector: Provider.Connection names %q, which is not a configured connection", g.Connection))
		}
	}
}

func (g *Provider) Provide(a *app.ProviderContext) error {
	conn, connName, err := db.ConnectionFor(a, g.Connection)
	if err != nil {
		return err
	}
	dbConfig := conn.GPA()

	if g.UseGPA {
		provider, err := gpagorm.NewProvider(dbConfig)
		if err != nil {
			return err
		}
		g.sqlDB = provider.DB().(*sql.DB)
		if err := a.Register(provider); err != nil {
			return err
		}
		g.gormDB = provider.Gorm()
		// The process-wide default gpa.MustGet finds; an application that
		// shares its process (apptest) only fills an empty slot, and its own
		// code reaches its provider through its container. See
		// app.WithSharedProcess.
		if !app.SharesProcess(a) {
			gpa.RegisterDefault(provider)
		} else {
			gpa.RegisterDefaultIfAbsent(provider)
		}
		g.gpaProvider = provider
	} else {
		gormDB, err := NewGormConnection(dbConfig)
		if err != nil {
			return err
		}
		sqlDB, err := gormDB.DB()
		if err != nil {
			return err
		}
		g.sqlDB = sqlDB
		if err := a.Register(gormDB); err != nil {
			return err
		}
		g.gormDB = gormDB
	}

	// Once, at boot: a MariaDB server opened as mysql, or a MySQL one as
	// mariadb, would boot and then fail on the particular queries whose SQL
	// the two spell differently. See dbserver. The GPA provider has asked
	// already, when it opened.
	if g.gpaProvider == nil {
		if err := dbserver.Verify(context.Background(), g.sqlDB, dbConfig.Driver); err != nil {
			return fmt.Errorf("gormconnector: connection %q: %w", connName, err)
		}
	}

	g.connName = connName
	g.dialect, _ = db.ParseDialect(dbConfig.Driver)

	// GORM stamps CreatedAt and UpdatedAt from the application's clock, in
	// UTC, so a test that freezes it knows the stamp.
	clk := a.Clock()
	g.gormDB.Config.NowFunc = func() time.Time { return clk.Now().UTC() }

	// Outside the branch above on purpose. The two arms register mutually
	// exclusive products — a *gpagorm.Provider or a *gorm.DB — so before the
	// seam existed there was no type a framework package could ask for that
	// was present in both modes.
	if _, err = db.Register(a, g); err != nil {
		return err
	}
	// Test factories save through GORM: see FactoryPersister.
	_, err = factory.Register(a, FactoryPersister{DB: g.gormDB})
	return err
}

// FactoryPersister saves the values lemmego.org/factory makes with GORM's
// Create, which runs GORM's own hooks and writes a generated key back, and
// runs the model's BeforeCreate(ctx) and AfterCreate(ctx) hooks around it as
// a repository does (gpa.BeforeCreateHook, gpa.AfterCreateHook). The
// provider registers one for its connection, so apptest's a.Create works
// with no setup.
type FactoryPersister struct{ DB *gorm.DB }

// Persist inserts value, a pointer to a model.
func (p FactoryPersister) Persist(ctx context.Context, value any) error {
	if hook, ok := value.(gpa.BeforeCreateHook); ok {
		if err := hook.BeforeCreate(ctx); err != nil {
			return err
		}
	}
	if err := p.DB.WithContext(ctx).Create(value).Error; err != nil {
		return err
	}
	if hook, ok := value.(gpa.AfterCreateHook); ok {
		return hook.AfterCreate(ctx)
	}
	return nil
}

func (g *Provider) Shutdown(ctx context.Context) error {
	if g.gpaProvider != nil {
		gpa.Registry().Unregister("default", g.gpaProvider)
		g.gpaProvider = nil
	}
	if g.sqlDB != nil {
		return g.sqlDB.Close()
	}
	return nil
}

func NewGormConnection(config gpa.Config) (*gorm.DB, error) {
	gormConfig := &gorm.Config{
		Logger: logger.Default.LogMode(logger.Info),
		NamingStrategy: schema.NamingStrategy{
			SingularTable: false,
		},
		// The clock GORM stamps CreatedAt and UpdatedAt with. Its default is
		// local time, which a timestamp column without a zone stores as its
		// wall clock and hands back as UTC — off by the zone offset of
		// whichever machine wrote it.
		NowFunc: func() time.Time { return time.Now().UTC() },
	}

	if options, ok := config.Options["gorm"]; ok {
		if gormOpts, ok := options.(map[string]any); ok {
			if logLevel, ok := gormOpts["log_level"].(string); ok {
				switch logLevel {
				case "silent":
					gormConfig.Logger = logger.Default.LogMode(logger.Silent)
				case "error":
					gormConfig.Logger = logger.Default.LogMode(logger.Error)
				case "warn":
					gormConfig.Logger = logger.Default.LogMode(logger.Warn)
				case "info":
					gormConfig.Logger = logger.Default.LogMode(logger.Info)
				}
			}

			if singularTable, ok := gormOpts["singular_table"].(bool); ok {
				gormConfig.NamingStrategy = schema.NamingStrategy{
					SingularTable: singularTable,
				}
			}
		}
	}

	var dialector gorm.Dialector

	switch strings.ToLower(config.Driver) {
	case "postgres", "postgresql":
		dialector = postgres.Open(buildPostgresDSN(config))
	case "mysql":
		dialector = mysql.Open(buildMySQLDSN(config))
	case "mariadb":
		// LOCK IN SHARE MODE for a shared lock: MariaDB has no FOR SHARE.
		dialector = mysql.New(mysql.Config{DSN: buildMySQLDSN(config), DontSupportForShareClause: true})
	case "sqlite", "sqlite3":
		dialector = sqlite.Open(config.Database)
	case "sqlserver", "mssql":
		dialector = sqlserver.Open(buildSQLServerDSN(config))
	default:
		return nil, fmt.Errorf("unsupported driver: %s", config.Driver)
	}

	db, err := gorm.Open(dialector, gormConfig)
	if err != nil {
		return nil, fmt.Errorf("failed to connect to database: %w", err)
	}

	sqlDB, err := db.DB()
	if err != nil {
		return nil, fmt.Errorf("failed to get underlying sql.DB: %w", err)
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

	return db, nil
}

// =====================================
// Helper Functions
// =====================================

// buildPostgresDSN builds a PostgreSQL DSN
func buildPostgresDSN(config gpa.Config) string {
	if config.ConnectionURL != "" {
		return config.ConnectionURL
	}

	dsn := fmt.Sprintf("host=%s port=%d user=%s password=%s dbname=%s",
		pgValue(config.Host), config.Port, pgValue(config.Username),
		pgValue(config.Password), pgValue(config.Database))

	if config.SSL.Enabled {
		dsn += " sslmode=" + pgValue(config.SSL.Mode)
		if config.SSL.CertFile != "" {
			dsn += " sslcert=" + pgValue(config.SSL.CertFile)
		}
		if config.SSL.KeyFile != "" {
			dsn += " sslkey=" + pgValue(config.SSL.KeyFile)
		}
		if config.SSL.CAFile != "" {
			dsn += " sslrootcert=" + pgValue(config.SSL.CAFile)
		}
	} else {
		dsn += " sslmode=disable"
	}

	return dsn
}

// pgValue writes one value of a libpq keyword=value connection string.
// Empty, or holding a space, a quote or a backslash, it is single-quoted with
// quotes and backslashes escaped; otherwise it is written as it is. Unquoted,
// an empty password let the next keyword be read as its value —
// "password= dbname=app" named no database, and the connection went to the
// one named after the user.
func pgValue(value string) string {
	if value != "" && !strings.ContainsAny(value, " \t\n\r'\\") {
		return value
	}
	return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(value) + "'"
}

// buildMySQLDSN builds a MySQL DSN
func buildMySQLDSN(config gpa.Config) string {
	if config.ConnectionURL != "" {
		return config.ConnectionURL
	}

	// loc=UTC: a DATETIME holds no zone, so the driver writes a time.Time as
	// its wall clock in this location and reads one back as being in it.
	// Local made the stored value depend on the zone of whichever machine
	// wrote it, and disagreed with the lemmego ORM's connector and with
	// apptest's scratch databases, which both use UTC.
	dsn := fmt.Sprintf("%s:%s@tcp(%s:%d)/%s?charset=utf8mb4&parseTime=True&loc=UTC",
		config.Username, config.Password, config.Host, config.Port, config.Database)

	if config.SSL.Enabled {
		dsn += "&tls=" + config.SSL.Mode
	}

	return dsn
}

// buildSQLServerDSN builds a SQL Server DSN
func buildSQLServerDSN(config gpa.Config) string {
	if config.ConnectionURL != "" {
		return config.ConnectionURL
	}

	return fmt.Sprintf("sqlserver://%s:%s@%s:%d?database=%s",
		config.Username, config.Password, config.Host, config.Port, config.Database)
}

// SupportedDrivers returns the list of supported database drivers
func SupportedDrivers() []string {
	return []string{"postgres", "postgresql", "mysql", "sqlite", "sqlite3", "sqlserver", "mssql"}
}

func Get(a app.App) *gpagorm.Provider {
	return app.Get[*gpagorm.Provider](a)
}

// Provides declares what the connector registers, so a provider needing the
// connection starts after it wherever either is listed.
func (g *Provider) Provides() []app.Key {
	return []app.Key{app.KeyOf[db.Connection](), app.KeyOf[*gorm.DB]()}
}
