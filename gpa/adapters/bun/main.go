// Package gpabun provides a Bun adapter for the Go Persistence API (GPA)
//
// Import it by name, gpabun "lemmego.org/gpa/adapters/bun", since its name is not
// its path's last element: goimports leaves a named import alone, and
// beside an unnamed one it adds a second.
package gpabun

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"time"

	_ "github.com/glebarez/go-sqlite"
	"github.com/go-sql-driver/mysql"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect"
	"github.com/uptrace/bun/dialect/mysqldialect"
	"github.com/uptrace/bun/dialect/pgdialect"
	"github.com/uptrace/bun/dialect/sqlitedialect"
	"github.com/uptrace/bun/extra/bundebug"
	"github.com/uptrace/bun/schema"
	"lemmego.org/db/dbserver"
	"lemmego.org/gpa"
)

// =====================================
// Provider Implementation
// =====================================

// Provider implements gpa.Provider and gpa.SQLProvider using Bun
type Provider struct {
	db     *bun.DB
	config gpa.Config
}

// Repository creates a type-safe repository from this provider instance.
func (p *Provider) Repository[T any]() gpa.SQLRepository[T] {
	return NewRepository[T](p)
}

// NewProvider creates a new Bun provider instance
func NewProvider(config gpa.Config) (*Provider, error) {
	provider := &Provider{config: config}

	// Initialize database connection
	var sqlDB *sql.DB
	var err error

	switch strings.ToLower(config.Driver) {
	case "postgres", "postgresql":
		sqlDB, err = createPostgresConnection(config)
	case "mysql", "mariadb":
		sqlDB, err = createMySQLConnection(config)
	case "sqlite", "sqlite3":
		sqlDB, err = createSQLiteConnection(config)
	default:
		return nil, fmt.Errorf("unsupported driver: %s", config.Driver)
	}

	if err != nil {
		return nil, fmt.Errorf("failed to connect to database: %w", err)
	}

	// A MariaDB server opened as mysql, or a MySQL one as mariadb, is
	// refused here rather than on the queries the two spell differently.
	if err := dbserver.Verify(context.Background(), sqlDB, config.Driver); err != nil {
		_ = sqlDB.Close()
		return nil, fmt.Errorf("gpabun: %w", err)
	}

	// Configure connection pool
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

	// Create Bun database instance
	var bunDB *bun.DB
	switch strings.ToLower(config.Driver) {
	case "postgres", "postgresql":
		bunDB = bun.NewDB(sqlDB, pgdialect.New())
	case "mysql":
		bunDB = bun.NewDB(sqlDB, mysqldialect.New(mysqldialect.WithTimeLocation(mysqlTimeLocation(config))))
	case "mariadb":
		bunDB = bun.NewDB(sqlDB, mariadbDialect{mysqldialect.New(mysqldialect.WithTimeLocation(mysqlTimeLocation(config)))})
	case "sqlite", "sqlite3":
		bunDB = bun.NewDB(sqlDB, sqlitedialect.New())
	}

	// Configure Bun options
	if options, ok := config.Options["bun"]; ok {
		if bunOpts, ok := options.(map[string]interface{}); ok {
			// Add query hook for logging if enabled
			if logLevel, ok := bunOpts["log_level"].(string); ok && logLevel != "silent" {
				bunDB.AddQueryHook(bundebug.NewQueryHook(
					bundebug.WithVerbose(logLevel == "debug"),
				))
			}
		}
	}

	provider.db = bunDB
	return provider, nil
}

// Configure applies configuration changes
func (p *Provider) Configure(config gpa.Config) error {
	p.config = config
	return nil
}

// Health checks the database connection health
func (p *Provider) Health() error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	sqlDB := p.db.DB
	return sqlDB.PingContext(ctx)
}

// Close closes the database connection
func (p *Provider) Close() error {
	return p.db.Close()
}

// SupportedFeatures returns the list of supported features
func (p *Provider) SupportedFeatures() []gpa.Feature {
	return []gpa.Feature{
		gpa.FeatureTransactions,
		gpa.FeatureJSONQueries,
		gpa.FeatureIndexing,
		gpa.FeatureAggregation,
		gpa.FeatureFullTextSearch,
		gpa.FeatureSubQueries,
		gpa.FeatureJoins,
	}
}

// ProviderInfo returns information about this provider
func (p *Provider) ProviderInfo() gpa.ProviderInfo {
	return gpa.ProviderInfo{
		Name:         "Bun",
		Version:      "1.0.0",
		DatabaseType: gpa.DatabaseTypeSQL,
		Features:     p.SupportedFeatures(),
	}
}

// NewRepository returns a type-safe repository for any entity type T
// This enables the unified provider API: userRepo := gpabun.NewRepository[User](provider)
func NewRepository[T any](p *Provider) gpa.SQLRepository[T] {
	return &Repository[T]{
		db:       p.db,
		provider: p,
	}
}

// GetRepository returns a type-safe repository for a provider instance.
// It also accepts a registry instance name, or no argument for the default
// registered provider.
//
//	userRepo := gpabun.GetRepository[User](provider)   // explicit provider
//	userRepo := gpabun.GetRepository[User]()            // default
//	userRepo := gpabun.GetRepository[User]("primary")   // named
func GetRepository[T any](source ...interface{}) gpa.SQLRepository[T] {
	provider := repositoryProvider(source...)
	return &Repository[T]{
		db:       provider.db,
		provider: provider,
	}
}

// GetRepositoryByName returns a repository for a named registry instance.
func GetRepositoryByName[T any](instanceName ...string) gpa.SQLRepository[T] {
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
		panic("gpabun: expected a provider, one instance name, or no argument")
	}

	switch value := source[0].(type) {
	case *Provider:
		return value
	case string:
		return gpa.MustGet[*Provider](value)
	default:
		panic("gpabun: expected a *Provider or registry instance name")
	}
}

func instanceNameToSource(instanceName ...string) interface{} {
	if len(instanceName) == 1 {
		return instanceName[0]
	}
	panic("gpabun: expected at most one registry instance name")
}

// =====================================
// SQLProvider Implementation
// =====================================

// Bun returns the *bun.DB the provider works through, for code that needs
// Bun itself: a factory persister, a query GPA does not express.
func (p *Provider) Bun() *bun.DB { return p.db }

// DB returns the underlying database/sql.DB instance
func (p *Provider) DB() interface{} {
	return p.db.DB
}

// BeginTx starts a transaction with specific isolation level
func (p *Provider) BeginTx(ctx context.Context, opts *gpa.TxOptions) (interface{}, error) {
	if opts == nil {
		return p.db.BeginTx(ctx, nil)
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

	return p.db.BeginTx(ctx, sqlOpts)
}

// Migrate runs database migrations
func (p *Provider) Migrate(models ...interface{}) error {
	// Bun doesn't have built-in migration like GORM
	// This would need to be implemented with a migration framework
	return nil
}

// RawQuery executes raw SQL and returns results
func (p *Provider) RawQuery(ctx context.Context, query string, args ...interface{}) (interface{}, error) {
	rows, err := p.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	// Convert rows to map slice
	columns, err := rows.Columns()
	if err != nil {
		return nil, err
	}

	var results []map[string]interface{}
	for rows.Next() {
		values := make([]interface{}, len(columns))
		valuePtrs := make([]interface{}, len(columns))
		for i := range values {
			valuePtrs[i] = &values[i]
		}

		if err := rows.Scan(valuePtrs...); err != nil {
			return nil, err
		}

		row := make(map[string]interface{})
		for i, col := range columns {
			row[col] = values[i]
		}
		results = append(results, row)
	}

	return results, rows.Err()
}

// RawExec executes raw SQL without returning results
func (p *Provider) RawExec(ctx context.Context, query string, args ...interface{}) (gpa.Result, error) {
	result, err := p.db.ExecContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	return &Result{result: result}, nil
}

// Repository implements gpa.Repository[T] using Bun
type Repository[T any] struct {
	db       bun.IDB
	provider *Provider
}

// Create inserts a new entity
func (r *Repository[T]) Create(ctx context.Context, entity *T) error {
	// Execute before create hook
	if hook, ok := any(entity).(gpa.BeforeCreateHook); ok {
		if err := hook.BeforeCreate(ctx); err != nil {
			return gpa.GPAError{
				Type:    gpa.ErrorTypeValidation,
				Message: "before create hook failed",
				Cause:   err,
			}
		}
	}

	_, err := r.db.NewInsert().Model(entity).Exec(ctx)
	if err != nil {
		return convertBunError(err)
	}

	// Execute after create hook
	if hook, ok := any(entity).(gpa.AfterCreateHook); ok {
		if err := hook.AfterCreate(ctx); err != nil {
			// Log error but don't fail the operation
			// log.Printf("after create hook failed: %v", err)
		}
	}

	return nil
}

// CreateBatch inserts multiple entities
func (r *Repository[T]) CreateBatch(ctx context.Context, entities []*T) error {
	if len(entities) == 0 {
		return nil
	}

	// Execute before create hooks for all entities
	for _, entity := range entities {
		if hook, ok := any(entity).(gpa.BeforeCreateHook); ok {
			if err := hook.BeforeCreate(ctx); err != nil {
				return gpa.GPAError{
					Type:    gpa.ErrorTypeValidation,
					Message: "before create hook failed",
					Cause:   err,
				}
			}
		}
	}

	_, err := r.db.NewInsert().Model(&entities).Exec(ctx)
	if err != nil {
		return convertBunError(err)
	}

	// Execute after create hooks for all entities
	for _, entity := range entities {
		if hook, ok := any(entity).(gpa.AfterCreateHook); ok {
			if err := hook.AfterCreate(ctx); err != nil {
				// Log error but don't fail the operation
				// log.Printf("after create hook failed: %v", err)
			}
		}
	}

	return nil
}

// FindByID retrieves a single entity by ID
func (r *Repository[T]) FindByID(ctx context.Context, id interface{}) (*T, error) {
	var entity T
	err := r.db.NewSelect().Model(&entity).Where("id = ?", id).Scan(ctx)
	if err != nil {
		return nil, convertBunError(err)
	}

	// Execute after find hook
	if hook, ok := any(&entity).(gpa.AfterFindHook); ok {
		if err := hook.AfterFind(ctx); err != nil {
			// Log error but don't fail the operation
			// log.Printf("after find hook failed: %v", err)
		}
	}

	return &entity, nil
}

// FindAll retrieves all entities
func (r *Repository[T]) FindAll(ctx context.Context, opts ...gpa.QueryOption) ([]*T, error) {
	var entities []*T
	query, shareMode := applyQueryOptions(r.db.NewSelect().Model(&entities), inTransaction(r.db), opts...)
	var err error
	if shareMode {
		err = scanInShareMode(ctx, query, &entities)
	} else {
		err = query.Scan(ctx)
	}
	if err != nil {
		return nil, convertBunError(err)
	}
	return entities, nil
}

// Update modifies an existing entity
func (r *Repository[T]) Update(ctx context.Context, entity *T) error {
	// Execute before update hook
	if hook, ok := any(entity).(gpa.BeforeUpdateHook); ok {
		if err := hook.BeforeUpdate(ctx); err != nil {
			return gpa.GPAError{
				Type:    gpa.ErrorTypeValidation,
				Message: "before update hook failed",
				Cause:   err,
			}
		}
	}

	result, err := r.db.NewUpdate().Model(entity).WherePK().Exec(ctx)
	if err != nil {
		return convertBunError(err)
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return convertBunError(err)
	}
	if rows == 0 {
		return gpa.NewError(gpa.ErrorTypeNotFound, "entity not found")
	}

	// Execute after update hook
	if hook, ok := any(entity).(gpa.AfterUpdateHook); ok {
		if err := hook.AfterUpdate(ctx); err != nil {
			// Log error but don't fail the operation
			// log.Printf("after update hook failed: %v", err)
		}
	}

	return nil
}

// UpdatePartial modifies specific fields of an entity
func (r *Repository[T]) UpdatePartial(ctx context.Context, id interface{}, updates map[string]interface{}) error {
	var entity T
	query := r.db.NewUpdate().Model(&entity).Where("id = ?", id)
	for field, value := range updates {
		query = query.Set("? = ?", bun.Ident(field), value)
	}
	result, err := query.Exec(ctx)
	if err != nil {
		return convertBunError(err)
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return convertBunError(err)
	}
	if rows == 0 {
		return gpa.NewError(gpa.ErrorTypeNotFound, "entity not found")
	}
	return nil
}

// Delete removes an entity by ID
func (r *Repository[T]) Delete(ctx context.Context, id interface{}) error {
	var entity T

	// First, fetch the entity to run hooks on it
	err := r.db.NewSelect().Model(&entity).Where("id = ?", id).Scan(ctx)
	if err != nil {
		return convertBunError(err)
	}

	// Execute before delete hook
	if hook, ok := any(&entity).(gpa.BeforeDeleteHook); ok {
		if err := hook.BeforeDelete(ctx); err != nil {
			return gpa.GPAError{
				Type:    gpa.ErrorTypeValidation,
				Message: "before delete hook failed",
				Cause:   err,
			}
		}
	}

	_, err = r.db.NewDelete().Model(&entity).Where("id = ?", id).Exec(ctx)
	if err != nil {
		return convertBunError(err)
	}

	// Execute after delete hook
	if hook, ok := any(&entity).(gpa.AfterDeleteHook); ok {
		if err := hook.AfterDelete(ctx); err != nil {
			// Log error but don't fail the operation
			// log.Printf("after delete hook failed: %v", err)
		}
	}

	return nil
}

// DeleteByCondition removes entities matching the condition
func (r *Repository[T]) DeleteByCondition(ctx context.Context, condition gpa.Condition) error {
	var entity T
	_, err := r.db.NewDelete().Model(&entity).Where(condition.String(), condition.Value()).Exec(ctx)
	return convertBunError(err)
}

// applyQueryOptions adds opts to query. shareMode reports a shared lock on
// MariaDB, which the query does not carry: see scanInShareMode.
func applyQueryOptions(query *bun.SelectQuery, inTx bool, opts ...gpa.QueryOption) (_ *bun.SelectQuery, shareMode bool) {
	parsed := &gpa.Query{}
	for _, opt := range opts {
		opt.Apply(parsed)
	}

	for _, condition := range parsed.Conditions {
		query = query.Where(condition.String(), condition.Value())
	}
	for _, order := range parsed.Orders {
		query = query.OrderExpr(order.Field + " " + string(order.Direction))
	}
	if parsed.Limit != nil {
		query = query.Limit(int64(*parsed.Limit))
	}
	if parsed.Offset != nil {
		query = query.Offset(int64(*parsed.Offset))
	}
	return applyLock(query, parsed.Lock, inTx)
}

// mariadbDialect is Bun's MySQL dialect for a MariaDB server: the same SQL,
// marked so that a shared lock is written MariaDB's way.
type mariadbDialect struct{ *mysqldialect.Dialect }

// isMariaDB reports whether query runs on a provider opened as mariadb.
func isMariaDB(query *bun.SelectQuery) bool {
	_, ok := query.Dialect().(mariadbDialect)
	return ok
}

// scanInShareMode runs query with MariaDB's shared lock, LOCK IN SHARE MODE.
// MariaDB has no FOR SHARE, and Bun writes every lock as FOR followed by
// SelectQuery.For's text, so the clause cannot be added through it: the
// query is rendered — Bun inlines its arguments — and run with the clause
// after it, on the query's own connection or transaction.
func scanInShareMode[T any](ctx context.Context, query *bun.SelectQuery, dest *[]*T) error {
	text, err := query.AppendQuery(query.DB().QueryGen(), nil)
	if err != nil {
		return err
	}
	return query.NewRaw("? LOCK IN SHARE MODE", bun.Safe(string(text))).Scan(ctx, dest)
}

// applyLock adds the query's row lock. It used to be ignored, so a read
// asked to lock its rows ran unlocked and said nothing. SQLite has no row
// locks, and outside a transaction the lock would end with the statement, so
// both are refused rather than run unlocked.
func applyLock(query *bun.SelectQuery, lock gpa.LockType, inTx bool) (*bun.SelectQuery, bool) {
	var clause string
	switch lock {
	case "", gpa.LockNone:
		return query, false
	case gpa.LockForUpdate, gpa.LockExclusive:
		clause = "UPDATE"
	case gpa.LockUpdateNoWait:
		clause = "UPDATE NOWAIT"
	case gpa.LockForShare, gpa.LockShared:
		clause = "SHARE"
	default:
		return query.Err(gpa.NewError(gpa.ErrorTypeUnsupported, "gpabun: lock type "+string(lock)+" is not one GPA defines")), false
	}
	if query.Dialect().Name() == dialect.SQLite {
		return query.Err(gpa.NewError(gpa.ErrorTypeUnsupported, "gpabun: SQLite has no row locks")), false
	}
	if !inTx {
		return query.Err(gpa.NewError(gpa.ErrorTypeTransaction, "gpabun: a locking read must run inside a transaction")), false
	}
	if clause == "SHARE" && isMariaDB(query) {
		return query, true
	}
	return query.For(clause), false
}

// inTransaction reports whether a repository's handle is a transaction.
func inTransaction(db bun.IDB) bool {
	switch db.(type) {
	case bun.Tx, *bun.Tx:
		return true
	}
	return false
}

// Query retrieves entities based on query options
func (r *Repository[T]) Query(ctx context.Context, opts ...gpa.QueryOption) ([]*T, error) {
	return r.FindAll(ctx, opts...)
}

// QueryOne retrieves a single entity based on query options
func (r *Repository[T]) QueryOne(ctx context.Context, opts ...gpa.QueryOption) (*T, error) {
	entities, err := r.FindAll(ctx, opts...)
	if err != nil {
		return nil, err
	}
	if len(entities) == 0 {
		return nil, gpa.GPAError{
			Type:    gpa.ErrorTypeNotFound,
			Message: "entity not found",
		}
	}
	return entities[0], nil
}

// Count returns the number of entities matching the query options
func (r *Repository[T]) Count(ctx context.Context, opts ...gpa.QueryOption) (int64, error) {
	var entity T
	query := r.db.NewSelect().Model(&entity)
	// Bun counts without a locking clause, so shareMode changes nothing.
	query, _ = applyQueryOptions(query, inTransaction(r.db), opts...)
	count, err := query.Count(ctx)
	return int64(count), convertBunError(err)
}

// Exists checks if any entities match the query options
func (r *Repository[T]) Exists(ctx context.Context, opts ...gpa.QueryOption) (bool, error) {
	count, err := r.Count(ctx, opts...)
	return count > 0, err
}

// Transaction executes a function within a transaction
func (r *Repository[T]) Transaction(ctx context.Context, fn gpa.TransactionFunc[T]) error {
	return r.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		txRepo := &Transaction[T]{
			Repository: &Repository[T]{
				db:       tx,
				provider: r.provider,
			},
		}
		return fn(txRepo)
	})
}

// RawQuery executes a raw query and returns results
func (r *Repository[T]) RawQuery(ctx context.Context, query string, args []interface{}) ([]*T, error) {
	var entities []*T
	err := r.db.NewRaw(query, args...).Scan(ctx, &entities)
	return entities, convertBunError(err)
}

// RawExec executes a raw command
func (r *Repository[T]) RawExec(ctx context.Context, query string, args []interface{}) (gpa.Result, error) {
	result, err := r.db.NewRaw(query, args...).Exec(ctx)
	if err != nil {
		return nil, convertBunError(err)
	}
	return &Result{result: result}, nil
}

// GetEntityInfo returns metadata about the entity
func (r *Repository[T]) GetEntityInfo() (*gpa.EntityInfo, error) {
	var entity T
	entityType := reflect.TypeOf(entity)
	return &gpa.EntityInfo{
		Name:      entityType.Name(),
		TableName: entityType.Name(),
		Fields:    []gpa.FieldInfo{},
	}, nil
}

// FindBySQL executes a raw SQL SELECT query and returns typed results
func (r *Repository[T]) FindBySQL(ctx context.Context, sql string, args []interface{}) ([]*T, error) {
	var entities []*T
	err := r.db.NewRaw(sql, args...).Scan(ctx, &entities)
	return entities, convertBunError(err)
}

// ExecSQL executes a raw SQL command that doesn't return entities
func (r *Repository[T]) ExecSQL(ctx context.Context, sql string, args ...interface{}) (gpa.Result, error) {
	result, err := r.db.NewRaw(sql, args...).Exec(ctx)
	if err != nil {
		return nil, convertBunError(err)
	}
	return &Result{result: result}, nil
}

// FindWithRelations retrieves entities with their related entities preloaded
func (r *Repository[T]) FindWithRelations(ctx context.Context, relations []string, opts ...gpa.QueryOption) ([]*T, error) {
	var entities []*T
	query := r.db.NewSelect().Model(&entities)
	for _, rel := range relations {
		query = query.Relation(rel)
	}
	err := query.Scan(ctx)
	return entities, convertBunError(err)
}

// FindByIDWithRelations retrieves a single entity by ID with relations preloaded
func (r *Repository[T]) FindByIDWithRelations(ctx context.Context, id interface{}, relations []string) (*T, error) {
	var entity T
	query := r.db.NewSelect().Model(&entity).Where("id = ?", id)
	for _, rel := range relations {
		query = query.Relation(rel)
	}
	err := query.Scan(ctx)
	if err != nil {
		return nil, convertBunError(err)
	}
	return &entity, nil
}

// CreateTable creates a new table based on the entity structure
func (r *Repository[T]) CreateTable(ctx context.Context) error {
	var entity T
	_, err := r.db.NewCreateTable().Model(&entity).Exec(ctx)
	return convertBunError(err)
}

// DropTable removes the table for entity type T
func (r *Repository[T]) DropTable(ctx context.Context) error {
	var entity T
	_, err := r.db.NewDropTable().Model(&entity).Exec(ctx)
	return convertBunError(err)
}

// CreateIndex creates a database index on the specified fields
func (r *Repository[T]) CreateIndex(ctx context.Context, fields []string, unique bool) error {
	var entity T
	identity := reflect.TypeOf(entity).PkgPath() + ":" + reflect.TypeOf(entity).Name() + ":" + strings.Join(fields, "\x00")
	sum := sha256.Sum256([]byte(identity))
	indexName := fmt.Sprintf("idx_%s_%x", strings.ToLower(reflect.TypeOf(entity).Name()), sum[:6])
	query := r.db.NewCreateIndex().Model(&entity).IndexExpr("?", schema.Ident(indexName))
	if unique {
		query = query.Unique()
	}
	for _, field := range fields {
		query = query.Column(field)
	}
	_, err := query.Exec(ctx)
	return convertBunError(err)
}

// DropIndex removes a database index
func (r *Repository[T]) DropIndex(ctx context.Context, indexName string) error {
	var entity T
	_, err := r.db.NewDropIndex().Model(&entity).Index(indexName).Exec(ctx)
	return convertBunError(err)
}

// Close closes the repository
func (r *Repository[T]) Close() error {
	return nil
}

// Transaction implements gpa.Transaction[T]
type Transaction[T any] struct {
	*Repository[T]
}

// Commit commits the transaction
func (t *Transaction[T]) Commit() error {
	return nil
}

// Rollback rolls back the transaction
func (t *Transaction[T]) Rollback() error {
	return nil
}

// SetSavepoint creates a savepoint
func (t *Transaction[T]) SetSavepoint(name string) error {
	return nil
}

// RollbackToSavepoint rolls back to a savepoint
func (t *Transaction[T]) RollbackToSavepoint(name string) error {
	return nil
}

// Result implements gpa.Result
type Result struct {
	result sql.Result
}

// LastInsertId returns the last insert ID
func (r *Result) LastInsertId() (int64, error) {
	return r.result.LastInsertId()
}

// RowsAffected returns the number of affected rows
func (r *Result) RowsAffected() (int64, error) {
	return r.result.RowsAffected()
}

// =====================================
// Connection Helpers
// =====================================

// createPostgresConnection creates a PostgreSQL connection, through pgx.
func createPostgresConnection(config gpa.Config) (*sql.DB, error) {
	if config.ConnectionURL != "" {
		return sql.Open("pgx", config.ConnectionURL)
	}

	return sql.Open("pgx", buildPostgresDSN(config))
}

// buildPostgresDSN is the connection URL built from the configuration's
// fields.
func buildPostgresDSN(config gpa.Config) string {
	query := url.Values{"sslmode": {"disable"}}
	if config.SSL.Enabled {
		query.Set("sslmode", config.SSL.Mode)
	}
	return postgresURL(config, query)
}

// createMySQLConnection creates a MySQL connection
func createMySQLConnection(config gpa.Config) (*sql.DB, error) {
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

// createSQLiteConnection creates a SQLite connection
func createSQLiteConnection(config gpa.Config) (*sql.DB, error) {
	// Validate database path for file-based SQLite
	if config.Database != ":memory:" && config.Database != "" {
		// Check if the directory exists for file-based databases
		if dir := filepath.Dir(config.Database); dir != "." && dir != "/" {
			if _, err := os.Stat(dir); os.IsNotExist(err) {
				return nil, fmt.Errorf("database directory does not exist: %s", dir)
			}
		}
	}

	return sql.Open("sqlite", config.Database)
}

// =====================================
// Error Conversion
// =====================================

// convertBunError converts Bun errors to GPA errors
func convertBunError(err error) error {
	if err == nil {
		return nil
	}
	// Already a GPA error, such as a refused lock: keep its type.
	var gpaErr gpa.GPAError
	if errors.As(err, &gpaErr) {
		return gpaErr
	}

	switch {
	case err == sql.ErrNoRows:
		return gpa.GPAError{
			Type:    gpa.ErrorTypeNotFound,
			Message: "record not found",
			Cause:   err,
		}
	case strings.Contains(err.Error(), "duplicate") || strings.Contains(err.Error(), "unique"):
		return gpa.GPAError{
			Type:    gpa.ErrorTypeDuplicate,
			Message: "duplicate key violation",
			Cause:   err,
		}
	case strings.Contains(err.Error(), "foreign key") || strings.Contains(err.Error(), "constraint"):
		return gpa.GPAError{
			Type:    gpa.ErrorTypeConstraint,
			Message: "constraint violation",
			Cause:   err,
		}
	case strings.Contains(err.Error(), "timeout"):
		return gpa.GPAError{
			Type:    gpa.ErrorTypeTimeout,
			Message: "operation timeout",
			Cause:   err,
		}
	case strings.Contains(err.Error(), "connection"):
		return gpa.GPAError{
			Type:    gpa.ErrorTypeConnection,
			Message: "connection error",
			Cause:   err,
		}
	default:
		return gpa.GPAError{
			Type:    gpa.ErrorTypeConnection,
			Message: "database operation failed",
			Cause:   err,
		}
	}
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
