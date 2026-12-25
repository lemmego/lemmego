package cache_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"lemmego.org/app"
	"lemmego.org/cache"
	_ "lemmego.org/cache/drivers"
)

// The memory and file stores expire entries by the application's clock, so a
// test travels past a TTL instead of sleeping through it.
func TestEntriesExpireByTheApplicationsClock(t *testing.T) {
	for _, driver := range []string{"memory", "file"} {
		t.Run(driver, func(t *testing.T) {
			a := app.Configure(app.WithSharedProcess(), app.WithEnv(map[string]string{
				"CACHE_DRIVER": driver, "CACHE_FILE_PATH": filepath.Join(t.TempDir(), "cache"),
			}))
			a.WithProviders([]app.Provider{&cache.Provider{}})
			if err := a.Boot(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = a.Shutdown(context.Background()) })
			ctx := app.ContextWithApp(context.Background(), a)

			a.Clock().Freeze(time.Date(2040, 1, 1, 9, 0, 0, 0, time.UTC))
			if err := cache.Put(ctx, "greeting", "hello", time.Hour); err != nil {
				t.Fatal(err)
			}
			a.Clock().Travel(59 * time.Minute)
			if _, ok, err := cache.Get[string](ctx, "greeting"); err != nil || !ok {
				t.Fatalf("an entry with a minute left missed (%v)", err)
			}
			a.Clock().Travel(2 * time.Minute)
			if v, ok, _ := cache.Get[string](ctx, "greeting"); ok {
				t.Fatalf("an entry past its hour was still served: %q", v)
			}
		})
	}
}
