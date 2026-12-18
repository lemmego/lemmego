package bunconnector

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/go-sql-driver/mysql"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/mysqldialect"
	"github.com/uptrace/bun/dialect/pgdialect"
	"github.com/uptrace/bun/dialect/sqlitedialect"
	"github.com/uptrace/bun/driver/pgdriver"
	"lemmego.org/app"
	"lemmego.org/config"
	"lemmego.org/db"
	"lemmego.org/gpa"
	"lemmego.org/gpa/adapters/bun"
)

type Provider struct {
	gpaProvider gpa.Provider
	UseGPA      bool
	config      gpa.Config
	appConfig   config.Configuration
	sqlDB       *sql.DB
	connName    string
	dialect     db.Dialect
}

func (b *Provider) WithGPAConfig(config gpa.Config) *Provider {
	b.config = config
	return b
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

// Name reports which sql.connections key this connection was built from.
func (b *Provider) Name() string { return b.connName }

func (b *Provider) Provide(a *app.ProviderContext) error {
	b.appConfig = a.Config()
	dbConfig, connName := sqlConfig(a.Config())
	if b.config.Host != "" {
		dbConfig = b.config
	}

	if b.UseGPA {
		provider, err := gpabun.NewProvider(dbConfig)
		if err != nil {
			return err
		}
		b.sqlDB = provider.DB().(*sql.DB)
		if err := a.Register(provider); err != nil {
			return err
		}
		gpa.RegisterDefault(provider)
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
	}

	b.connName = connName
	b.dialect, _ = db.ParseDialect(dbConfig.Driver)

	// Outside the branch above on purpose. The two arms register mutually
	// exclusive products — a *gpabun.Provider or a *bun.DB — so before the
	// seam existed there was no type a framework package could ask for that
	// was present in both modes.
	_, err := db.Register(a, b)
	return err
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
	case "mysql":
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
	case "mysql":
		bunDB = bun.NewDB(sqlDB, mysqldialect.New())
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
		panic(fmt.Sprintf("%s: sql.%s is not configured", "bunconnector", name))
	}

	connection, ok := cfg.Get(fmt.Sprintf("sql.connections.%s", defaultConnection)).(config.M)
	if !ok {
		panic(fmt.Sprintf("%s: sql.connections.%s is not configured", "bunconnector", defaultConnection))
	}

	driver := connection.String("driver")
	database := connection.String("database")

	if database == "" || driver == "" {
		panic(fmt.Sprintf("%s: sql.connections.%s needs a driver and a database", "bunconnector", defaultConnection))
	}

	dbConfig := gpa.Config{
		Driver:   driver,
		Database: database,
	}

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

func buildPostgresDSN(config gpa.Config) string {
	if config.ConnectionURL != "" {
		return config.ConnectionURL
	}

	dsn := fmt.Sprintf("postgres://%s:%s@%s:%d/%s?sslmode=disable",
		config.Username, config.Password, config.Host, config.Port, config.Database)

	if config.SSL.Enabled {
		dsn = strings.Replace(dsn, "sslmode=disable", "sslmode="+config.SSL.Mode, 1)
		if config.SSL.CertFile != "" {
			dsn += "&sslcert=" + config.SSL.CertFile
		}
		if config.SSL.KeyFile != "" {
			dsn += "&sslkey=" + config.SSL.KeyFile
		}
		if config.SSL.CAFile != "" {
			dsn += "&sslrootcert=" + config.SSL.CAFile
		}
	}

	return dsn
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
