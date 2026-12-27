package auth_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	_ "github.com/glebarez/go-sqlite"
	_ "github.com/go-sql-driver/mysql"
	_ "github.com/jackc/pgx/v5/stdlib"

	"lemmego.org/auth"
	"lemmego.org/db"
	"lemmego.org/migration"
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

// The default store deletes the tokens that have expired — before now and
// at it — and keeps the rest, a bounded batch per statement until none is
// left, on every database, with the expires_at index the upgrade notes
// tell an existing table to add (migration.Alter) in place.
func TestTheSQLRememberStorePrunesExpiredTokensOnEveryDatabase(t *testing.T) {
	servers := []struct {
		name, driver, dsn string
		dialect           db.Dialect
	}{
		{"sqlite", "sqlite", filepath.Join(t.TempDir(), "prune.db"), db.SQLite},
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
			tx, err := pool.Begin()
			if err != nil {
				t.Fatal(err)
			}
			index := migration.AlterFor(string(server.dialect), "remember_tokens", func(t *migration.Table) { t.Index("expires_at") })
			if err := index.Apply(tx); err != nil {
				t.Fatalf("adding the expires_at index: %v", err)
			}
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}

			ctx := context.Background()
			store := auth.NewSQLRememberStore(connection{pool, server.dialect})
			now := time.Date(2027, 1, 25, 10, 30, 0, 0, time.UTC)
			// 1,500 expired an hour ago, more than one batch.
			const stale = 1500
			insert, err := pool.Begin()
			if err != nil {
				t.Fatal(err)
			}
			statement := "INSERT INTO remember_tokens (selector, token_hash, user_id, fingerprint, expires_at) VALUES (?, 'h', '1', 'f', ?)"
			if server.dialect == db.Postgres {
				statement = "INSERT INTO remember_tokens (selector, token_hash, user_id, fingerprint, expires_at) VALUES ($1, 'h', '1', 'f', $2)"
			}
			for i := range stale {
				if _, err := insert.Exec(statement, fmt.Sprintf("stale-%016d", i), now.Add(-time.Hour).Unix()); err != nil {
					t.Fatal(err)
				}
			}
			if err := insert.Commit(); err != nil {
				t.Fatal(err)
			}
			for _, token := range []auth.RememberToken{
				{Selector: "expires-now-aaaaaaaa", Hash: "h", UserID: "7", Fingerprint: "f", ExpiresAt: now},
				{Selector: "expires-soon-bbbbbbb", Hash: "h", UserID: "7", Fingerprint: "f", ExpiresAt: now.Add(time.Second)},
				{Selector: "expires-later-cccccc", Hash: "h", UserID: "8", Fingerprint: "f", ExpiresAt: now.Add(30 * 24 * time.Hour)},
			} {
				if err := store.Save(ctx, token); err != nil {
					t.Fatalf("Save: %v", err)
				}
			}

			pruner, ok := store.(auth.RememberPruner)
			if !ok {
				t.Fatal("the SQL store does not implement RememberPruner")
			}
			n, err := pruner.PruneExpired(ctx, now)
			if err != nil {
				t.Fatal(err)
			}
			if n != stale+1 {
				t.Errorf("PruneExpired deleted %d tokens, want %d (the stale ones and the one expiring now)", n, stale+1)
			}
			var left int
			if err := pool.QueryRow("SELECT COUNT(*) FROM remember_tokens").Scan(&left); err != nil {
				t.Fatal(err)
			}
			if left != 2 {
				t.Errorf("%d tokens left, want 2", left)
			}
			for selector, want := range map[string]bool{"expires-now-aaaaaaaa": false, "expires-soon-bbbbbbb": true, "expires-later-cccccc": true} {
				_, err := store.Find(ctx, selector)
				if found := err == nil; found != want {
					t.Errorf("%s found = %v (%v); want %v", selector, found, err, want)
				}
			}
			if n, err := pruner.PruneExpired(ctx, now); err != nil || n != 0 {
				t.Errorf("a second prune deleted %d (%v), want 0", n, err)
			}

			// The upgrade notes' down migration.
			down, err := pool.Begin()
			if err != nil {
				t.Fatal(err)
			}
			drop := migration.AlterFor(string(server.dialect), "remember_tokens", func(t *migration.Table) { t.DropIndex("remember_tokens_expires_at_index") })
			if err := drop.Apply(down); err != nil {
				t.Fatalf("dropping the expires_at index: %v", err)
			}
			if err := down.Commit(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
