// Package gpagorm provides a GORM adapter for the Go Persistence API (GPA)
package gpagorm

import (
	"context"
	"database/sql"
	"fmt"
	"github.com/glebarez/sqlite"
	"strings"
	"time"

	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/driver/sqlserver"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"gorm.io/gorm/schema"
	"lemmego.org/db/dbserver"
	"lemmego.org/gpa"
)

// =====================================
// Provider Implementation
// =====================================

// Provider implements gpa.Provider and gpa.SQLProvider using GORM
type Provider struct {
	db     *gorm.DB
	config gpa.Config
}

// Repository creates a type-safe repository from this provider instance.
func (p *Provider) Repository[T any]() gpa.MigratableRepository[T] {
	return NewRepository[T](p.db, p)
}

// NewProvider creates a new GORM provider instance
func NewProvider(config gpa.Config) (*Provider, error) {
	provider := &Provider{config: config}
	// Configure GORM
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

	// Apply custom configurations from options
	if options, ok := config.Options["gorm"]; ok {
		if gormOpts, ok := options.(map[string]interface{}); ok {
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

	// Initialize database connection
	var dialector gorm.Dialector

	switch strings.ToLower(config.Driver) {
	case "postgres", "postgresql":
		dialector = postgres.Open(buildPostgresDSN(config))
	case "mysql":
		dialector = mysql.Open(buildMySQLDSN(config))
	case "mariadb":
		// GORM's MySQL dialector writes LOCK IN SHARE MODE for a shared
		// lock when it is told the server has no FOR SHARE, which MariaDB
		// has not. It also guesses as much from a VERSION() that says
		// MariaDB; this does not depend on the guess.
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

	// Configure connection pool
	sqlDB, err := db.DB()
	if err != nil {
		return nil, fmt.Errorf("failed to get underlying sql.DB: %w", err)
	}

	// A MariaDB server opened as mysql, or a MySQL one as mariadb, is
	// refused here rather than on the queries the two spell differently.
	if err := dbserver.Verify(context.Background(), sqlDB, config.Driver); err != nil {
		_ = sqlDB.Close()
		return nil, fmt.Errorf("gpagorm: %w", err)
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

	provider.db = db
	return provider, nil
}

// Configure applies configuration to the provider
func (p *Provider) Configure(config gpa.Config) error {
	p.config = config
	return nil
}

// Health checks the database connection health
func (p *Provider) Health() error {
	sqlDB, err := p.db.DB()
	if err != nil {
		return fmt.Errorf("failed to get underlying sql.DB: %w", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	return sqlDB.PingContext(ctx)
}

// Close closes the database connection
func (p *Provider) Close() error {
	sqlDB, err := p.db.DB()
	if err != nil {
		return err
	}
	return sqlDB.Close()
}

// SupportedFeatures returns the list of supported features
func (p *Provider) SupportedFeatures() []gpa.Feature {
	return []gpa.Feature{
		gpa.FeatureTransactions,
		gpa.FeatureJSONQueries,
		gpa.FeatureIndexing,
		gpa.FeatureAggregation,
		gpa.FeatureMigration,
		gpa.FeatureRawSQL,
	}
}

// ProviderInfo returns information about this provider
func (p *Provider) ProviderInfo() gpa.ProviderInfo {
	return gpa.ProviderInfo{
		Name:         "GORM",
		Version:      "1.0.0",
		DatabaseType: gpa.DatabaseTypeSQL,
		Features:     p.SupportedFeatures(),
	}
}

// GetRepository returns a type-safe repository for a provider instance.
// It also accepts a registry instance name, or no argument for the default
// registered provider.
// Usage:
//
//	userRepo := gpagorm.GetRepository[User](provider)   // explicit provider
//	userRepo := gpagorm.GetRepository[User]()            // default
//	userRepo := gpagorm.GetRepository[User]("primary")   // named
func GetRepository[T any](source ...interface{}) gpa.MigratableRepository[T] {
	provider := repositoryProvider(source...)
	return NewRepository[T](provider.db, provider)
}

// GetRepositoryByName returns a repository for a named registry instance.
func GetRepositoryByName[T any](instanceName ...string) gpa.MigratableRepository[T] {
	if len(instanceName) == 0 {
		return GetRepository[T]()
	}
	return GetRepository[T](instanceNameToSource(instanceName...))
}

func repositoryProvider(source ...interface{}) *Provider {
	if len(source) == 0 {
		return gpa.MustGet[*Provider]()
	}
	if len(source) != 1 {
		panic("gpagorm: expected a provider, one instance name, or no argument")
	}

	switch value := source[0].(type) {
	case *Provider:
		return value
	case string:
		return gpa.MustGet[*Provider](value)
	default:
		panic("gpagorm: expected a *Provider or registry instance name")
	}
}

func instanceNameToSource(instanceName ...string) interface{} {
	if len(instanceName) == 1 {
		return instanceName[0]
	}
	panic("gpagorm: expected at most one registry instance name")
}

// =====================================
// SQLProvider Implementation
// =====================================

// Gorm returns the *gorm.DB the provider works through, for code that needs
// GORM itself: a factory persister, a query GPA does not express.
func (p *Provider) Gorm() *gorm.DB { return p.db }

// DB returns the underlying database/sql.DB instance
func (p *Provider) DB() interface{} {
	sqlDB, _ := p.db.DB()
	return sqlDB
}

// BeginTx starts a transaction with specific isolation level
func (p *Provider) BeginTx(ctx context.Context, opts *gpa.TxOptions) (interface{}, error) {
	if opts == nil {
		return p.db.WithContext(ctx).Begin(), nil
	}

	// Convert GPA isolation level to sql.IsolationLevel
	sqlOpts := &sql.TxOptions{
		ReadOnly: opts.ReadOnly,
	}

	switch opts.IsolationLevel {
	case gpa.IsolationReadUncommitted:
		sqlOpts.Isolation = sql.LevelReadUncommitted
	case gpa.IsolationReadCommitted:
		sqlOpts.Isolation = sql.LevelReadCommitted
	case gpa.IsolationRepeatableRead:
		sqlOpts.Isolation = sql.LevelRepeatableRead
	case gpa.IsolationSerializable:
		sqlOpts.Isolation = sql.LevelSerializable
	default:
		sqlOpts.Isolation = sql.LevelDefault
	}

	sqlDB, err := p.db.DB()
	if err != nil {
		return nil, err
	}

	return sqlDB.BeginTx(ctx, sqlOpts)
}

// Migrate runs database migrations
func (p *Provider) Migrate(models ...interface{}) error {
	return p.db.AutoMigrate(models...)
}

// RawQuery executes raw SQL and returns results
func (p *Provider) RawQuery(ctx context.Context, query string, args ...interface{}) (interface{}, error) {
	var results []map[string]interface{}
	err := p.db.WithContext(ctx).Raw(query, args...).Scan(&results).Error
	return results, err
}

// RawExec executes raw SQL without returning results
func (p *Provider) RawExec(ctx context.Context, query string, args ...interface{}) (gpa.Result, error) {
	result := p.db.WithContext(ctx).Exec(query, args...)
	if result.Error != nil {
		return nil, result.Error
	}
	return &SQLResult{
		rowsAffected: result.RowsAffected,
	}, nil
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
	return []string{"postgres", "postgresql", "mysql", "mariadb", "sqlite", "sqlite3", "sqlserver", "mssql"}
}
