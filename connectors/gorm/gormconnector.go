package gormconnector

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/glebarez/sqlite"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/driver/sqlserver"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"gorm.io/gorm/schema"
	"lemmego.org/app"
	"lemmego.org/config"
	"lemmego.org/db"
	"lemmego.org/gpa"
	"lemmego.org/gpa/adapters/gorm"
)

type Provider struct {
	gpaProvider gpa.Provider
	UseGPA      bool
	config      gpa.Config
	gormConfig  *gorm.Config
	appConfig   config.Configuration
	sqlDB       *sql.DB
	connName    string
	dialect     db.Dialect
}

func (g *Provider) WithGPAConfig(config gpa.Config) *Provider {
	g.config = config
	return g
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

// Name reports which sql.connections key this connection was built from.
func (g *Provider) Name() string { return g.connName }

func (g *Provider) Provide(a *app.ProviderContext) error {
	g.appConfig = a.Config()
	dbConfig, connName := sqlConfig(a.Config())
	if g.config.Host != "" {
		dbConfig = g.config
	}

	if g.UseGPA {
		provider, err := gpagorm.NewProvider(dbConfig)
		if err != nil {
			return err
		}
		g.sqlDB = provider.DB().(*sql.DB)
		if err := a.Register(provider); err != nil {
			return err
		}
		gpa.RegisterDefault(provider)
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
	}

	g.connName = connName
	g.dialect, _ = db.ParseDialect(dbConfig.Driver)

	// Outside the branch above on purpose. The two arms register mutually
	// exclusive products — a *gpagorm.Provider or a *gorm.DB — so before the
	// seam existed there was no type a framework package could ask for that
	// was present in both modes.
	_, err := db.Register(a, g)
	return err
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

// sqlConfig reads the sql block of cfg, the application's configuration.
// It also returns the connection name it resolved, which the seam
// reports so a package reading connection-scoped configuration knows which
// block to read.
func sqlConfig(cfg config.Configuration, connName ...string) (gpa.Config, string) {
	name := "default"
	if len(connName) > 0 && connName[0] != "" {
		name = connName[0]
	}

	defaultConnection, _ := cfg.Get(fmt.Sprintf("sql.%s", name)).(string)
	if defaultConnection == "" {
		panic(fmt.Sprintf("%s: sql.%s is not configured", "gormconnector", name))
	}

	connection, ok := cfg.Get(fmt.Sprintf("sql.connections.%s", defaultConnection)).(config.M)
	if !ok {
		panic(fmt.Sprintf("%s: sql.connections.%s is not configured", "gormconnector", defaultConnection))
	}

	driver := connection.String("driver")
	database := connection.String("database")

	if database == "" || driver == "" {
		panic(fmt.Sprintf("%s: sql.connections.%s needs a driver and a database", "gormconnector", defaultConnection))
	}

	dbConfig := gpa.Config{
		Driver:   driver,
		Database: database,
	}

	// sqlite3 is an accepted alias — SupportedDrivers lists it — so it must
	// skip the host and port lookup the same way sqlite does.
	if driver != "sqlite" && driver != "sqlite3" {
		// Read through the connection map rather than asserting each key.
		// options in particular is optional and is not written by the
		// scaffold at all, so asserting it made every mysql or postgres
		// project panic at boot.
		dbConfig.Host = connection.String("host")
		dbConfig.Port = connection.Int("port")
		dbConfig.Username = connection.String("user")
		dbConfig.Password = connection.String("password")
		if options, ok := connection["options"].(config.M); ok {
			dbConfig.Options = options
		}
	}

	return dbConfig, defaultConnection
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
		config.Host, config.Port, config.Username, config.Password, config.Database)

	if config.SSL.Enabled {
		dsn += " sslmode=" + config.SSL.Mode
		if config.SSL.CertFile != "" {
			dsn += " sslcert=" + config.SSL.CertFile
		}
		if config.SSL.KeyFile != "" {
			dsn += " sslkey=" + config.SSL.KeyFile
		}
		if config.SSL.CAFile != "" {
			dsn += " sslrootcert=" + config.SSL.CAFile
		}
	} else {
		dsn += " sslmode=disable"
	}

	return dsn
}

// buildMySQLDSN builds a MySQL DSN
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
