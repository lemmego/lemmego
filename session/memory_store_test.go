package session_test

import (
	"testing"
	"time"

	"lemmego.org/session"
)

// A session reads back until it expires, and is gone once deleted.
func TestMemoryStoreKeepsASessionUntilItExpires(t *testing.T) {
	store := session.NewMemoryStore(0)
	if err := store.Commit("live", []byte("ada"), time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := store.Commit("stale", []byte("lin"), time.Now().Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	if data, found, _ := store.Find("live"); !found || string(data) != "ada" {
		t.Fatalf("Find(live) = %q, %v", data, found)
	}
	if _, found, _ := store.Find("stale"); found {
		t.Fatal("an expired session was found")
	}
	if all, _ := store.All(); len(all) != 1 || string(all["live"]) != "ada" {
		t.Fatalf("All = %v, want only the live session", all)
	}
	_ = store.Delete("live")
	if _, found, _ := store.Find("live"); found {
		t.Fatal("a deleted session was found")
	}
}

// Stopping the cleanup straight after creating the store is what a test's
// shutdown does; scs's memstore raced there. Run it under -race.
func TestMemoryStoreStopsItsCleanupAtOnce(t *testing.T) {
	for range 100 {
		store := session.NewMemoryStore(time.Millisecond)
		store.StopCleanup()
		store.StopCleanup()
	}
}
