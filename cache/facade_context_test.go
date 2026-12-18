package cache_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"lemmego.org/app"
	"lemmego.org/cache"
	_ "lemmego.org/cache/drivers"
)

// bootShared boots an application with its own memory cache, as one of
// several in the process — which is what each apptest.App is.
func bootShared(t *testing.T, providers ...app.Provider) app.AppEngine {
	t.Helper()
	a := app.Configure(app.WithSharedProcess(), app.WithEnv(map[string]string{"CACHE_DRIVER": "memory"}))
	a.WithProviders(providers)
	if err := a.Boot(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Shutdown(context.Background()) })
	return a
}

// Two applications in one process each read and write their own cache
// through the package functions, by the application on the context — and
// one that shares its process does not replace the process-wide cache.
func TestThePackageFunctionsUseTheCacheOfTheContextsApplication(t *testing.T) {
	previous := cache.Global()
	cache.SetGlobal(nil)
	t.Cleanup(func() { cache.SetGlobal(previous) })

	one := bootShared(t, &cache.Provider{})
	two := bootShared(t, &cache.Provider{})
	ctxOne := app.ContextWithApp(context.Background(), one)
	ctxTwo := app.ContextWithApp(context.Background(), two)

	if err := cache.Put(ctxOne, "who", "one", time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := cache.Put(ctxTwo, "who", "two", time.Minute); err != nil {
		t.Fatal(err)
	}
	for ctx, want := range map[context.Context]string{ctxOne: "one", ctxTwo: "two"} {
		if got, _, err := cache.Get[string](ctx, "who"); err != nil || got != want {
			t.Errorf("Get = %q, %v; want %q, each application's own", got, err, want)
		}
	}

	if err := cache.Tags(ctxOne, "t").Put(ctxOne, "tagged", 1, time.Minute); err != nil {
		t.Fatal(err)
	}
	if found, _ := cache.Has(ctxTwo, "tagged"); found {
		t.Error("a tagged write through one application's context reached the other's cache")
	}
	for _, ctx := range []context.Context{ctxOne, ctxTwo} {
		if held, err := cache.NewLock(ctx, "job", time.Minute).Acquire(ctx); err != nil || !held {
			t.Errorf("each application's lock is its own; Acquire = %v, %v", held, err)
		}
	}

	ownCache, _ := app.Lookup[*cache.Cache](one)
	if cache.Global() != ownCache {
		t.Error("the first application sharing the process did not fill the empty process-wide slot")
	}

	// An application with no cache never borrows another's, even though the
	// process-wide one is installed.
	bare := bootShared(t)
	if err := cache.Put(app.ContextWithApp(context.Background(), bare), "who", "bare", time.Minute); !errors.Is(err, cache.ErrNotInitialized) {
		t.Errorf("Put through an application with no cache = %v, want ErrNotInitialized", err)
	}
	if got, _, _ := cache.Get[string](context.Background(), "who"); got != "one" {
		t.Errorf("a context with no application read %q, want the process-wide cache's %q", got, "one")
	}
}
