package cache_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"lemmego.org/cache"
	"lemmego.org/cache/store/memory"
)

var errInjected = errors.New("injected store failure")

// faultyStore fails the named operations and otherwise defers to a memory
// store, so every error a tagged store can receive from its inner store can be
// produced on demand.
type faultyStore struct {
	inner *memory.Store
	fail  map[string]bool
	// loseVersionRace makes Add of a tag version report that another writer got
	// there first, after storing that writer's version.
	loseVersionRace bool
}

func newFaultyStore(t *testing.T, fail ...string) *faultyStore {
	t.Helper()
	inner := memory.New(memory.Config{Prefix: "faulty:"})
	t.Cleanup(func() { _ = inner.Close() })
	s := &faultyStore{inner: inner, fail: map[string]bool{}}
	for _, name := range fail {
		s.fail[name] = true
	}
	return s
}

func (s *faultyStore) failing(op string) error {
	if s.fail[op] {
		return errInjected
	}
	return nil
}

func (s *faultyStore) Get(ctx context.Context, key string) ([]byte, error) {
	if err := s.failing("Get"); err != nil {
		return nil, err
	}
	return s.inner.Get(ctx, key)
}

func (s *faultyStore) GetMany(ctx context.Context, keys []string) (map[string][]byte, error) {
	if err := s.failing("GetMany"); err != nil {
		return nil, err
	}
	if s.fail["GetManyData"] && !strings.HasPrefix(keys[0], "tag:") {
		return nil, errInjected
	}
	return s.inner.GetMany(ctx, keys)
}

func (s *faultyStore) Put(ctx context.Context, key string, value []byte, ttl time.Duration) error {
	if err := s.failing("Put"); err != nil {
		return err
	}
	return s.inner.Put(ctx, key, value, ttl)
}

func (s *faultyStore) PutMany(ctx context.Context, values map[string][]byte, ttl time.Duration) error {
	if err := s.failing("PutMany"); err != nil {
		return err
	}
	return s.inner.PutMany(ctx, values, ttl)
}

func (s *faultyStore) Add(ctx context.Context, key string, value []byte, ttl time.Duration) (bool, error) {
	version := strings.HasPrefix(key, "tag:")
	if version && s.fail["AddVersion"] || !version && s.fail["Add"] {
		return false, errInjected
	}
	if version && s.loseVersionRace {
		if err := s.inner.Put(ctx, key, []byte("other-writer"), cache.Forever); err != nil {
			return false, err
		}
		return false, nil
	}
	return s.inner.Add(ctx, key, value, ttl)
}

func (s *faultyStore) Increment(ctx context.Context, key string, delta int64) (int64, error) {
	if err := s.failing("Increment"); err != nil {
		return 0, err
	}
	return s.inner.Increment(ctx, key, delta)
}

func (s *faultyStore) Decrement(ctx context.Context, key string, delta int64) (int64, error) {
	return s.Increment(ctx, key, -delta)
}

func (s *faultyStore) Forget(ctx context.Context, key string) (bool, error) {
	if err := s.failing("Forget"); err != nil {
		return false, err
	}
	return s.inner.Forget(ctx, key)
}

func (s *faultyStore) Flush(ctx context.Context) error { return s.inner.Flush(ctx) }
func (s *faultyStore) Prefix() string                  { return s.inner.Prefix() }

func (s *faultyStore) AddTagEntries(ctx context.Context, tag string, keys ...string) error {
	if err := s.failing("AddTagEntries"); err != nil {
		return err
	}
	return s.inner.AddTagEntries(ctx, tag, keys...)
}

func (s *faultyStore) TagEntries(ctx context.Context, tag string) ([]string, error) {
	if err := s.failing("TagEntries"); err != nil {
		return nil, err
	}
	return s.inner.TagEntries(ctx, tag)
}

func (s *faultyStore) ForgetTagEntries(ctx context.Context, tag string) error {
	if err := s.failing("ForgetTagEntries"); err != nil {
		return err
	}
	return s.inner.ForgetTagEntries(ctx, tag)
}

// unindexed hides the memory store's tag index, which is the position of a
// store such as the file store.
type unindexed struct{ cache.Store }

func taggedStore(store cache.Store, tags ...string) cache.Store {
	return cache.New(store).Tags(tags...).Store()
}

func TestTaggedStoreBatchOperationsUseCallerKeys(t *testing.T) {
	ctx := context.Background()
	store := taggedStore(newFaultyStore(t), "posts")

	if err := store.PutMany(ctx, map[string][]byte{"a": []byte("1"), "b": []byte("2")}, time.Minute); err != nil {
		t.Fatal(err)
	}
	found, err := store.GetMany(ctx, []string{"a", "b", "missing"})
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != 2 || string(found["a"]) != "1" || string(found["b"]) != "2" {
		t.Fatalf("GetMany() = %q; want a and b under the caller's keys", found)
	}
	if store.Prefix() != "faulty:" {
		t.Fatalf("Prefix() = %q; want the inner store's prefix", store.Prefix())
	}
}

func TestTaggedStoreCountersAndForgetStayInsideTheNamespace(t *testing.T) {
	ctx := context.Background()
	inner := newFaultyStore(t)
	store := taggedStore(inner, "stats")

	if got, err := store.Increment(ctx, "hits", 5); err != nil || got != 5 {
		t.Fatalf("Increment() = %d, %v", got, err)
	}
	if got, err := store.Decrement(ctx, "hits", 2); err != nil || got != 3 {
		t.Fatalf("Decrement() = %d, %v", got, err)
	}
	if _, err := inner.Get(ctx, "hits"); !errors.Is(err, cache.ErrMiss) {
		t.Fatalf("tagged counter leaked into the untagged key space: %v", err)
	}
	if forgotten, err := store.Forget(ctx, "hits"); err != nil || !forgotten {
		t.Fatalf("Forget() = %t, %v", forgotten, err)
	}
	if forgotten, err := store.Forget(ctx, "hits"); err != nil || forgotten {
		t.Fatalf("second Forget() = %t, %v", forgotten, err)
	}
}

func TestTaggedStoreRefusesForeverWithoutATagIndex(t *testing.T) {
	ctx := context.Background()
	store := taggedStore(unindexed{newFaultyStore(t)}, "posts")

	if err := store.Put(ctx, "a", []byte("1"), cache.Forever); !errors.Is(err, cache.ErrTagsRequireTTL) {
		t.Errorf("Put(forever) = %v; want ErrTagsRequireTTL", err)
	}
	if err := store.PutMany(ctx, map[string][]byte{"a": []byte("1")}, cache.Forever); !errors.Is(err, cache.ErrTagsRequireTTL) {
		t.Errorf("PutMany(forever) = %v; want ErrTagsRequireTTL", err)
	}
	if _, err := store.Add(ctx, "a", []byte("1"), cache.Forever); !errors.Is(err, cache.ErrTagsRequireTTL) {
		t.Errorf("Add(forever) = %v; want ErrTagsRequireTTL", err)
	}
	if added, err := store.Add(ctx, "a", []byte("1"), time.Minute); err != nil || !added {
		t.Fatalf("Add(ttl) without an index = %t, %v", added, err)
	}
}

func TestIndexedTagFlushDeletesForeverEntries(t *testing.T) {
	ctx := context.Background()
	inner := newFaultyStore(t)
	store := taggedStore(inner, "posts")

	if err := store.PutMany(ctx, map[string][]byte{"a": []byte("1")}, cache.Forever); err != nil {
		t.Fatal(err)
	}
	if added, err := store.Add(ctx, "b", []byte("2"), cache.Forever); err != nil || !added {
		t.Fatalf("Add() = %t, %v", added, err)
	}
	if added, err := store.Add(ctx, "b", []byte("3"), cache.Forever); err != nil || added {
		t.Fatalf("Add() of a present key = %t, %v", added, err)
	}
	entries, err := inner.TagEntries(ctx, "posts")
	if err != nil || len(entries) != 2 {
		t.Fatalf("tag index = %q, %v; want both entries recorded", entries, err)
	}

	if err := store.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	for _, key := range entries {
		if _, err := inner.Get(ctx, key); !errors.Is(err, cache.ErrMiss) {
			t.Errorf("flushed entry %q is still stored: %v", key, err)
		}
	}
	if remaining, err := inner.TagEntries(ctx, "posts"); err != nil || len(remaining) != 0 {
		t.Fatalf("tag index after flush = %q, %v", remaining, err)
	}
}

func TestTaggingATaggedCacheUnionsTheTags(t *testing.T) {
	ctx := context.Background()
	c := cache.New(newFaultyStore(t))

	if err := c.Tags("b").Tags("a", "b").Put(ctx, "k", "v", time.Minute); err != nil {
		t.Fatal(err)
	}
	got, found, err := c.Tags("a", "b").GetAs[string](ctx, "k")
	if err != nil || !found || got != "v" {
		t.Fatalf("GetAs() through the unioned tags = %q, %t, %v", got, found, err)
	}
}

func TestConcurrentTagVersionMintingConverges(t *testing.T) {
	ctx := context.Background()
	inner := newFaultyStore(t)
	inner.loseVersionRace = true
	store := taggedStore(inner, "posts")

	if err := store.Put(ctx, "a", []byte("1"), time.Minute); err != nil {
		t.Fatal(err)
	}
	inner.loseVersionRace = false
	value, err := taggedStore(inner, "posts").Get(ctx, "a")
	if err != nil || string(value) != "1" {
		t.Fatalf("Get() after losing the version race = %q, %v; want the winner's namespace", value, err)
	}

	inner.loseVersionRace = true
	inner.fail["Get"] = true
	if _, err := taggedStore(inner, "fresh").Get(ctx, "a"); err == nil || !strings.Contains(err.Error(), `reading the version of tag "fresh"`) {
		t.Fatalf("Get() when the winning version cannot be read = %v", err)
	}
}

func TestTaggedStorePropagatesInnerStoreFailures(t *testing.T) {
	ctx := context.Background()
	ops := map[string]func(cache.Store) error{
		"Get": func(s cache.Store) error { _, err := s.Get(ctx, "k"); return err },
		"GetMany": func(s cache.Store) error {
			_, err := s.GetMany(ctx, []string{"k"})
			return err
		},
		"Put": func(s cache.Store) error { return s.Put(ctx, "k", []byte("v"), time.Minute) },
		"PutMany": func(s cache.Store) error {
			return s.PutMany(ctx, map[string][]byte{"k": []byte("v")}, time.Minute)
		},
		"Add": func(s cache.Store) error {
			_, err := s.Add(ctx, "k", []byte("v"), time.Minute)
			return err
		},
		"Increment": func(s cache.Store) error { _, err := s.Increment(ctx, "k", 1); return err },
		"Forget":    func(s cache.Store) error { _, err := s.Forget(ctx, "k"); return err },
		"Flush":     func(s cache.Store) error { return s.Flush(ctx) },
	}
	for _, test := range []struct {
		fault string
		ops   []string
	}{
		// Reading or minting a tag version fails, so no namespace exists.
		{fault: "GetMany", ops: []string{"Get", "GetMany", "Put", "PutMany", "Add", "Increment", "Forget"}},
		{fault: "AddVersion", ops: []string{"Get", "GetMany", "Put", "PutMany", "Add", "Increment", "Forget"}},
		// The namespace resolves, then the operation itself fails.
		{fault: "GetManyData", ops: []string{"GetMany"}},
		{fault: "Put", ops: []string{"Put", "Flush"}},
		{fault: "PutMany", ops: []string{"PutMany"}},
		{fault: "Add", ops: []string{"Add"}},
		{fault: "AddTagEntries", ops: []string{"Put", "PutMany", "Add"}},
		{fault: "TagEntries", ops: []string{"Flush"}},
		{fault: "ForgetTagEntries", ops: []string{"Flush"}},
	} {
		for _, op := range test.ops {
			t.Run(test.fault+"/"+op, func(t *testing.T) {
				inner := newFaultyStore(t, test.fault)
				if err := ops[op](taggedStore(inner, "posts")); !errors.Is(err, errInjected) {
					t.Fatalf("%s with failing %s = %v; want the injected failure", op, test.fault, err)
				}
			})
		}
	}

	t.Run("Forget/Flush", func(t *testing.T) {
		inner := newFaultyStore(t)
		store := taggedStore(inner, "posts")
		if err := store.Put(ctx, "k", []byte("v"), cache.Forever); err != nil {
			t.Fatal(err)
		}
		inner.fail["Forget"] = true
		if err := store.Flush(ctx); !errors.Is(err, errInjected) {
			t.Fatalf("Flush when an indexed entry cannot be removed = %v", err)
		}
	})
}
