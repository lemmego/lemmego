package sqlstore_test

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	_ "github.com/glebarez/go-sqlite"

	"lemmego.org/apikey"
	"lemmego.org/apikey/sqlstore"
	"lemmego.org/db"
)

func stores(t *testing.T) map[string]apikey.Store {
	t.Helper()
	pool, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "keys.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pool.Close() })
	for _, statement := range sqlstore.SchemaStatements(db.SQLite, "") {
		if _, err := pool.Exec(statement); err != nil {
			t.Fatalf("schema: %v", err)
		}
	}
	sqlStore, err := sqlstore.NewWithPool(pool, db.SQLite)
	if err != nil {
		t.Fatal(err)
	}
	return map[string]apikey.Store{"memory": apikey.NewMemoryStore(), "sqlite": sqlStore}
}

// Every store keeps the same promises: a key verifies by its plaintext and
// nothing else, stays scoped, revokes, and remembers its last use.
func TestTheStoreContract(t *testing.T) {
	for name, store := range stores(t) {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			plaintext, key, err := apikey.New("fsk", "acme", "Zapier", []string{"read"})
			if err != nil {
				t.Fatal(err)
			}
			if err := store.Create(ctx, &key); err != nil || key.ID == 0 {
				t.Fatalf("create: id %d, %v", key.ID, err)
			}
			other, otherKey, _ := apikey.New("fsk", "globex", "Theirs", []string{"read", "write"})
			_ = store.Create(ctx, &otherKey)

			got, err := apikey.Verify(ctx, store, plaintext)
			if err != nil || got.Name != "Zapier" || !got.Can("read") || got.Can("write") {
				t.Fatalf("verify = %+v, %v", got, err)
			}
			if _, err := apikey.Verify(ctx, store, plaintext[:len(plaintext)-1]+"x"); !errors.Is(err, apikey.ErrNotFound) {
				t.Errorf("a key with the right lookup and wrong secret: %v, want ErrNotFound", err)
			}
			if _, err := apikey.Verify(ctx, store, "not-a-key"); !errors.Is(err, apikey.ErrMalformed) {
				t.Errorf("a malformed key: %v, want ErrMalformed", err)
			}
			if keys, _ := store.List(ctx, "acme"); len(keys) != 1 || keys[0].Hash == "" || keys[0].Lookup != key.Lookup {
				t.Errorf("acme's keys = %+v", keys)
			}

			used := time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)
			_ = store.Touch(ctx, key.ID, used)
			if got, _ := store.Find(ctx, key.Lookup); got.LastUsedAt == nil || !got.LastUsedAt.Equal(used) {
				t.Errorf("last used = %v, want %v", got.LastUsedAt, used)
			}

			if err := store.Revoke(ctx, "globex", key.ID, time.Now()); !errors.Is(err, apikey.ErrNotFound) {
				t.Errorf("another scope revoking acme's key: %v, want ErrNotFound", err)
			}
			if err := store.Revoke(ctx, "acme", key.ID, time.Now()); err != nil {
				t.Fatal(err)
			}
			if err := store.Revoke(ctx, "acme", key.ID, time.Now()); err != nil {
				t.Errorf("revoking a revoked key again: %v, want nil", err)
			}
			if _, err := apikey.Verify(ctx, store, plaintext); !errors.Is(err, apikey.ErrRevoked) {
				t.Errorf("a revoked key: %v, want ErrRevoked", err)
			}
			if _, err := apikey.Verify(ctx, store, other); err != nil {
				t.Errorf("another scope's key stopped working: %v", err)
			}
		})
	}
}
