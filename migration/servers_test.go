package migration

import (
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-sql-driver/mysql"
)

// server is a real database a migration is applied to.
type server struct {
	name    string // sqlite, postgres, mysql, mariadb
	dialect string // what Init is given
	db      *sql.DB
}

// eachServer runs fn against SQLite and every server the environment names —
// MIGRATION_POSTGRES_DSN, ORM_MYSQL_DSN and ORM_MARIADB_DSN, as CI sets them —
// each in a database of its own, created for the test and dropped after it,
// so a migrator's schema_migrations never meets another package's running in
// parallel. The package's migrator is swapped for an empty one per server.
func eachServer(t *testing.T, fn func(t *testing.T, s server)) {
	t.Helper()
	t.Run("sqlite", func(t *testing.T) {
		db, err := sql.Open(DriverSQLite, filepath.Join(t.TempDir(), "servers.db"))
		if err != nil {
			t.Fatal(err)
		}
		// One connection, so the foreign_keys pragma holds for every
		// statement the test runs.
		db.SetMaxOpenConns(1)
		t.Cleanup(func() { db.Close() })
		if _, err := db.Exec(`PRAGMA foreign_keys = ON`); err != nil {
			t.Fatal(err)
		}
		withEmptyMigrator(t)
		fn(t, server{name: "sqlite", dialect: DriverSQLite, db: db})
	})
	if dsn := os.Getenv("MIGRATION_POSTGRES_DSN"); dsn != "" {
		t.Run("postgres", func(t *testing.T) {
			withEmptyMigrator(t)
			fn(t, server{name: "postgres", dialect: DriverPostgres, db: scratchPostgres(t, dsn)})
		})
	}
	for _, s := range []struct{ name, env string }{{"mysql", "ORM_MYSQL_DSN"}, {"mariadb", "ORM_MARIADB_DSN"}} {
		if dsn := os.Getenv(s.env); dsn != "" {
			t.Run(s.name, func(t *testing.T) {
				withEmptyMigrator(t)
				fn(t, server{name: s.name, dialect: s.name, db: scratchMySQL(t, dsn)})
			})
		}
	}
}

func withEmptyMigrator(t *testing.T) *Migrator {
	t.Helper()
	m := &Migrator{Versions: []string{}, Migrations: map[string]*Migration{}}
	old := migrator
	migrator = m
	t.Cleanup(func() { migrator = old })
	return m
}

const scratchDatabase = "lemmego_migration_servers"

func scratchPostgres(t *testing.T, dsn string) *sql.DB {
	t.Helper()
	admin := openPool(t, "pgx", dsn)
	_, _ = admin.Exec(`DROP DATABASE IF EXISTS ` + scratchDatabase)
	if _, err := admin.Exec(`CREATE DATABASE ` + scratchDatabase); err != nil {
		t.Fatalf("creating the scratch database: %v", err)
	}
	u, err := url.Parse(dsn)
	if err != nil || u.Scheme == "" {
		t.Fatalf("MIGRATION_POSTGRES_DSN must be a URL to name a scratch database: %q", dsn)
	}
	u.Path = "/" + scratchDatabase
	db, err := sql.Open("pgx", u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		db.Close()
		_, _ = admin.Exec(`DROP DATABASE IF EXISTS ` + scratchDatabase + ` WITH (FORCE)`)
	})
	return db
}

func scratchMySQL(t *testing.T, dsn string) *sql.DB {
	t.Helper()
	admin := openPool(t, "mysql", dsn)
	_, _ = admin.Exec(`DROP DATABASE IF EXISTS ` + scratchDatabase)
	if _, err := admin.Exec(`CREATE DATABASE ` + scratchDatabase); err != nil {
		t.Fatalf("creating the scratch database: %v", err)
	}
	cfg, err := mysql.ParseDSN(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.DBName = scratchDatabase
	db, err := sql.Open("mysql", cfg.FormatDSN())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		db.Close()
		_, _ = admin.Exec(`DROP DATABASE IF EXISTS ` + scratchDatabase)
	})
	return db
}

func openPool(t *testing.T, driver, dsn string) *sql.DB {
	t.Helper()
	db, err := sql.Open(driver, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := db.Ping(); err != nil {
		t.Fatalf("connecting to %s: %v", driver, err)
	}
	return db
}

// up initialises the migrator against s and applies everything registered.
func (s server) up(t *testing.T) {
	t.Helper()
	m, err := Init(s.db, s.dialect)
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	if err := m.Up(-1); err != nil {
		t.Fatalf("%s refused the migration: %v", s.name, err)
	}
}

// down reverts the latest batch.
func (s server) down(t *testing.T) {
	t.Helper()
	m, err := Init(s.db, s.dialect)
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	if err := m.Down(0); err != nil {
		t.Fatalf("%s refused the rollback: %v", s.name, err)
	}
}

// exec runs a statement written with ? placeholders, rebound for Postgres.
func (s server) exec(query string, args ...any) error {
	if s.name == "postgres" {
		for i := 1; strings.Contains(query, "?"); i++ {
			query = strings.Replace(query, "?", fmt.Sprintf("$%d", i), 1)
		}
	}
	_, err := s.db.Exec(query, args...)
	return err
}

// tableExists asks the database itself.
func (s server) tableExists(t *testing.T, table string) bool {
	t.Helper()
	var query string
	switch s.name {
	case "sqlite":
		query = `SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?`
	case "postgres":
		query = `SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = current_schema() AND table_name = $1`
	default:
		query = `SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = DATABASE() AND table_name = ?`
	}
	var n int
	if err := s.db.QueryRow(query, table).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n == 1
}
