package auth_test

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	_ "github.com/glebarez/go-sqlite"
	_ "github.com/go-sql-driver/mysql"
	_ "github.com/jackc/pgx/v5/stdlib"

	"lemmego.org/auth"
	"lemmego.org/db"
)

type connection struct {
	pool    *sql.DB
	dialect db.Dialect
}

func (c connection) SQLDB() *sql.DB      { return c.pool }
func (c connection) Dialect() db.Dialect { return c.dialect }
func (c connection) Name() string        { return string(c.dialect) }

// The default remember-me store keeps, finds and deletes tokens on every
// database, in the table RememberTokensTable creates there.
func TestTheSQLRememberStoreOnEveryDatabase(t *testing.T) {
	servers := []struct {
		name, driver, dsn string
		dialect           db.Dialect
	}{
		{"sqlite", "sqlite", filepath.Join(t.TempDir(), "remember.db"), db.SQLite},
		{"mysql", "mysql", os.Getenv("ORM_MYSQL_DSN"), db.MySQL},
		{"mariadb", "mysql", os.Getenv("ORM_MARIADB_DSN"), db.MySQL},
		{"postgres", "pgx", os.Getenv("ORM_POSTGRES_DSN"), db.Postgres},
	}
	for _, server := range servers {
		t.Run(server.name, func(t *testing.T) {
			if server.dsn == "" {
				t.Skipf("no DSN for %s", server.name)
			}
			pool, err := sql.Open(server.driver, server.dsn)
			if err != nil {
				t.Fatal(err)
			}
			defer pool.Close()
			_, _ = pool.Exec("DROP TABLE IF EXISTS remember_tokens")
			for _, statement := range auth.RememberTokensTable(server.dialect) {
				if _, err := pool.Exec(statement); err != nil {
					t.Fatalf("creating the table: %v", err)
				}
			}
			defer pool.Exec("DROP TABLE remember_tokens")

			ctx := context.Background()
			store := auth.NewSQLRememberStore(connection{pool, server.dialect})
			expires := time.Date(2027, 1, 25, 10, 30, 0, 0, time.UTC)
			for _, token := range []auth.RememberToken{
				{Selector: "selector-one-aaaaaaaa", Hash: "h1", UserID: "7", Fingerprint: "f1", ExpiresAt: expires},
				{Selector: "selector-two-bbbbbbbb", Hash: "h2", UserID: "7", Fingerprint: "f2", ExpiresAt: expires},
				{Selector: "selector-three-cccccc", Hash: "h3", UserID: "8", Fingerprint: "f3", ExpiresAt: expires},
			} {
				if err := store.Save(ctx, token); err != nil {
					t.Fatalf("Save: %v", err)
				}
			}
			got, err := store.Find(ctx, "selector-one-aaaaaaaa")
			if err != nil || got.Hash != "h1" || got.UserID != "7" || got.Fingerprint != "f1" || !got.ExpiresAt.Equal(expires) {
				t.Fatalf("Find = %+v, %v", got, err)
			}
			if _, err := store.Find(ctx, "SELECTOR-ONE-AAAAAAAA"); !errors.Is(err, auth.ErrRememberTokenNotFound) {
				t.Fatalf("Find of another case = %v; want not found (selectors compare exactly)", err)
			}
			if err := store.Delete(ctx, "selector-one-aaaaaaaa"); err != nil {
				t.Fatal(err)
			}
			if err := store.DeleteUser(ctx, "7"); err != nil {
				t.Fatal(err)
			}
			for selector, want := range map[string]bool{"selector-one-aaaaaaaa": false, "selector-two-bbbbbbbb": false, "selector-three-cccccc": true} {
				_, err := store.Find(ctx, selector)
				if found := err == nil; found != want {
					t.Errorf("%s found = %v (%v); want %v", selector, found, err, want)
				}
			}
		})
	}
}
