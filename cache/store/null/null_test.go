package null

import (
	"context"
	"errors"
	"testing"
	"time"

	"lemmego.org/cache"
)

func TestStoreDiscardsValuesAndNeverReportsPresence(t *testing.T) {
	store := New("tenant:")
	ctx := context.Background()

	if got := store.Prefix(); got != "tenant:" {
		t.Fatalf("Prefix() = %q", got)
	}
	if _, err := store.Get(ctx, "key"); !errors.Is(err, cache.ErrMiss) {
		t.Fatalf("Get() error = %v, want ErrMiss", err)
	}
	if got, err := store.GetMany(ctx, []string{"key"}); err != nil || len(got) != 0 {
		t.Fatalf("GetMany() = %#v, %v", got, err)
	}
	if err := store.Put(ctx, "key", []byte("value"), time.Minute); err != nil {
		t.Fatalf("Put() = %v", err)
	}
	if err := store.PutMany(ctx, map[string][]byte{"key": []byte("value")}, time.Minute); err != nil {
		t.Fatalf("PutMany() = %v", err)
	}
	if added, err := store.Add(ctx, "key", []byte("value"), time.Minute); err != nil || !added {
		t.Fatalf("Add() = %v, %v", added, err)
	}
	if got, err := store.Increment(ctx, "counter", 4); err != nil || got != 4 {
		t.Fatalf("Increment() = %d, %v", got, err)
	}
	if got, err := store.Decrement(ctx, "counter", 3); err != nil || got != -3 {
		t.Fatalf("Decrement() = %d, %v", got, err)
	}
	if forgotten, err := store.Forget(ctx, "key"); err != nil || forgotten {
		t.Fatalf("Forget() = %v, %v", forgotten, err)
	}
	if err := store.Flush(ctx); err != nil {
		t.Fatalf("Flush() = %v", err)
	}
}
