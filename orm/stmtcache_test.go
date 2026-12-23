package orm

import (
	"context"
	"database/sql"
	"strings"
	"sync"
	"testing"

	"lemmego.org/db/stmtcache"
)

func TestTheStatementCacheIsOnByDefaultAndCanBeTurnedOff(t *testing.T) {
	sqlDB, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sqlDB.Close() })

	if cache := Open(sqlDB, SQLite()).StatementCache(); cache == nil || cache.Size() != stmtcache.DefaultSize {
		t.Fatalf("default handle's cache = %v, want one of size %d", cache, stmtcache.DefaultSize)
	}
	if cache := Open(sqlDB, SQLite(), WithStatementCache(5)).StatementCache(); cache == nil || cache.Size() != 5 {
		t.Fatalf("WithStatementCache(5) gave %v", cache)
	}
	for _, size := range []int{0, -1} {
		if cache := Open(sqlDB, SQLite(), WithStatementCache(size)).StatementCache(); cache != nil {
			t.Fatalf("WithStatementCache(%d) left a cache on", size)
		}
	}
}

// Every read in a handle's life goes through the cache, so the reads must
// actually land there — otherwise the rest of this suite proves nothing about
// it.
func TestRepeatedReadsAreServedFromPreparedStatements(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	user := &User{Email: "cached@example.com", CreatedAt: 1}
	if _, err := db.Model[User]().Create(ctx, user); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		found, err := db.Model[User]().Find(ctx, user.ID)
		if err != nil {
			t.Fatal(err)
		}
		if found.Email != "cached@example.com" {
			t.Fatalf("found %#v", found)
		}
	}
	if n := db.StatementCache().Len(); n != 1 {
		t.Fatalf("the cache holds %d statements after three identical reads, want 1", n)
	}

	// The same read in a transaction runs on the statement too, and sees the
	// transaction's own uncommitted row.
	if err := db.Transaction(ctx, func(tx *Tx) error {
		if _, err := tx.Exec(ctx, "UPDATE users SET email_address = ? WHERE id = ?", "in-tx@example.com", user.ID); err != nil {
			return err
		}
		found, err := tx.Model[User]().Find(ctx, user.ID)
		if err != nil {
			return err
		}
		if found.Email != "in-tx@example.com" {
			t.Errorf("the transaction read %q, not its own write", found.Email)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// The statement logger sits outside the cache, so it is told about every
// query as the caller issued it — prepared or not.
func TestTheLoggerSeesEveryCachedQuery(t *testing.T) {
	var mu sync.Mutex
	var events []QueryEvent
	sqlDB, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { sqlDB.Close() })
	if _, err := sqlDB.Exec(schema); err != nil {
		t.Fatal(err)
	}
	db := Open(sqlDB, SQLite(), WithLogger(func(_ context.Context, event QueryEvent) {
		mu.Lock()
		defer mu.Unlock()
		events = append(events, event)
	}))
	ctx := context.Background()
	if _, err := db.Exec(ctx, "INSERT INTO users (email_address, created_at) VALUES ('a@b.c', 1)"); err != nil {
		t.Fatal(err)
	}

	for range 4 {
		if _, err := db.Model[User]().Where(Eq("email_address", "a@b.c")).All(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if db.StatementCache().Len() != 1 {
		t.Fatal("the query was not cached; the test exercised nothing")
	}
	mu.Lock()
	defer mu.Unlock()
	var reads int
	for _, event := range events {
		if event.Operation == OpQuery && strings.Contains(event.SQL, `"email_address" = ?`) {
			reads++
			if len(event.Args) != 1 || event.Args[0] != "a@b.c" {
				t.Errorf("logged args %v", event.Args)
			}
		}
	}
	if reads != 4 {
		t.Fatalf("logged %d of 4 reads", reads)
	}
}

// Close releases the prepared statements along with the pool.
func TestCloseReleasesThePreparedStatements(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	for range 2 {
		if _, err := db.Model[User]().Where(Eq("id", 1)).All(ctx); err != nil {
			t.Fatal(err)
		}
	}
	cache := db.StatementCache()
	if cache.Len() != 1 {
		t.Fatal("nothing was cached; the test exercised nothing")
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if cache.Len() != 0 || cache.Enabled() {
		t.Fatalf("after Close the cache holds %d statements and enabled=%v", cache.Len(), cache.Enabled())
	}
}

// A conditional insert checks that its guard runs on the same executor as
// the insert, which the cache wraps.
func TestAGuardedInsertRunsInsideATransactionWithTheCacheOn(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	if db.StatementCache() == nil {
		t.Fatal("the cache is off")
	}
	if got := executorIdentity(db.executor()); got != executorIdentity(db.db) || got == 0 {
		t.Fatalf("the handle's executor is identified as %x, want the pool's %x", got, executorIdentity(db.db))
	}
	if err := db.Transaction(ctx, func(tx *Tx) error {
		if got := executorIdentity(tx.executor()); got != executorIdentity(tx.tx) || got == 0 {
			t.Errorf("the transaction's executor is identified as %x, want the transaction's %x", got, executorIdentity(tx.tx))
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
