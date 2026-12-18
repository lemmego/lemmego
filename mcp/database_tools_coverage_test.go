package mcp

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	_ "github.com/glebarez/go-sqlite"
	"lemmego.org/app"
	"lemmego.org/db"
)

type coverageSQLConnection struct{ pool *sql.DB }

func (c coverageSQLConnection) SQLDB() *sql.DB    { return c.pool }
func (coverageSQLConnection) Dialect() db.Dialect { return db.SQLite }
func (coverageSQLConnection) Name() string        { return "sqlite" }

// dbConfigLoader resolves *db.Config from DB_* as a connector does, and
// registers the connection it wraps.
type dbConfigLoader struct{ app.ProviderFunc }

func (dbConfigLoader) LoadConfig(c *app.ConfigContext) {
	app.ResolveConfig(c, "db", db.ConfigFromEnv, nil)
}

func newMCPDatabaseServer(t *testing.T, maxRows int) *Server {
	t.Helper()
	pool, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pool.Close() })
	pool.SetMaxOpenConns(1)

	engine := app.Configure(
		app.WithEnv(map[string]string{"DB_CONNECTION": "sqlite", "DB_URL": "file:local.db?password=super-secret"}),
		app.WithProviders([]app.Provider{dbConfigLoader{app.ProviderFunc(func(p *app.ProviderContext) error {
			_, err := db.Register(p, coverageSQLConnection{pool: pool})
			return err
		})}}),
	)
	if err := engine.Boot(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = engine.Shutdown(context.Background()) })

	for _, statement := range []string{
		`CREATE TABLE users (id INTEGER PRIMARY KEY, name TEXT NOT NULL DEFAULT 'guest')`,
		`INSERT INTO users (name) VALUES ('Ada'), ('Lin')`,
		`CREATE TABLE schema_migrations (version TEXT NOT NULL)`,
		`INSERT INTO schema_migrations (version) VALUES ('20261201090000'), ('20261130090000')`,
	} {
		if _, err := pool.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	return New(engine, WithMaxRows(maxRows))
}

func TestDatabaseConnectionSchemaQueryAndMigrationToolsAgainstSQLite(t *testing.T) {
	server := newMCPDatabaseServer(t, 1)

	_, connection, err := server.databaseConnections(context.Background(), nil, emptyInput{})
	if err != nil {
		t.Fatal(err)
	}
	if !connection.Registered || connection.Dialect != string(db.SQLite) || connection.Default != "sqlite" ||
		!strings.Contains(connection.DSN, "local.db") || strings.Contains(connection.DSN, "super-secret") {
		t.Fatalf("connection output exposed or omitted connection details: %#v", connection)
	}

	_, tables, err := server.databaseSchema(context.Background(), nil, dbSchemaInput{})
	if err != nil {
		t.Fatal(err)
	}
	if len(tables.Tables) != 2 || tables.Tables[0].Name != "schema_migrations" || tables.Tables[1].Name != "users" {
		t.Fatalf("tables = %#v", tables.Tables)
	}

	_, users, err := server.databaseSchema(context.Background(), nil, dbSchemaInput{Table: "users"})
	if err != nil {
		t.Fatal(err)
	}
	if len(users.Tables) != 1 || len(users.Tables[0].Columns) != 2 || users.Tables[0].Columns[1].Default != "'guest'" {
		t.Fatalf("users schema = %#v", users)
	}

	_, missing, err := server.databaseSchema(context.Background(), nil, dbSchemaInput{Table: "missing"})
	if err != nil || missing.Tables != nil {
		t.Fatalf("missing table result = %#v, err = %v", missing, err)
	}

	_, query, err := server.databaseQuery(context.Background(), nil, dbQueryInput{SQL: "SELECT id, name FROM users ORDER BY id"})
	if err != nil {
		t.Fatal(err)
	}
	if query.RowCount != 1 || !query.Truncated || query.Rows[0][1] != "Ada" {
		t.Fatalf("bounded query = %#v", query)
	}

	_, bytesResult, err := server.databaseQuery(context.Background(), nil, dbQueryInput{SQL: "SELECT X'6869' AS payload"})
	if err != nil {
		t.Fatal(err)
	}
	if bytesResult.Rows[0][0] != "hi" {
		t.Fatalf("byte result = %#v, want text", bytesResult.Rows)
	}

	_, denied, err := server.databaseQuery(context.Background(), nil, dbQueryInput{SQL: "DELETE FROM users"})
	if err != nil || denied.Rows != nil {
		t.Fatalf("read-only refusal = %#v, err = %v", denied, err)
	}
	_, invalid, err := server.databaseQuery(context.Background(), nil, dbQueryInput{SQL: "SELECT FROM"})
	if err != nil || invalid.Rows != nil {
		t.Fatalf("SQL error result = %#v, err = %v", invalid, err)
	}
	_, blank, err := server.databaseQuery(context.Background(), nil, dbQueryInput{SQL: "  "})
	if err != nil || blank.Rows != nil {
		t.Fatalf("blank query result = %#v, err = %v", blank, err)
	}

	_, migrations, err := server.migrationStatus(context.Background(), nil, emptyInput{})
	if err != nil {
		t.Fatal(err)
	}
	if migrations.Count != 2 || migrations.Applied[0] != "20261201090000" {
		t.Fatalf("migration status = %#v", migrations)
	}
}
