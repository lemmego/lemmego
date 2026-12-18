package apptest

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lemmego.org/app"
	"lemmego.org/cache"
	_ "lemmego.org/cache/store/file"
	_ "lemmego.org/cache/store/memory"
)

// The leak this file exists to prevent.
//
// Isolating by prefix alone is not enough: the file store gives each prefix a
// subtree under CACHE_FILE_PATH, which defaults to
// storage/framework/cache — inside the project. One directory per App, kept
// forever. A real application reached 15,244 of them, 80,691 files and 315MB,
// over eight days of test runs.
//
// The assertion is deliberately about where the bytes landed rather than about
// the configuration: a test that only checked the config key would pass
// against a store that ignored it.
func TestAFileCacheWritesInsideTheTestsOwnDirectory(t *testing.T) {
	a := New(t, WithProviders(&cache.Provider{}), WithEnv(map[string]string{
		"CACHE_DRIVER":    "file",
		"CACHE_PREFIX":    "unset_by_the_test:",
		"CACHE_FILE_PATH": "",
	}))

	c := cache.FromApp(a.App())
	if err := c.Put(context.Background(), "who", "ada", time.Minute); err != nil {
		t.Fatalf("writing to the cache: %v", err)
	}

	// Nowhere near the project, checked first and unconditionally, because
	// this is the assertion that describes the bug. The default path is
	// relative and New has already chdir'd to the project root, so a store
	// that never saw the override writes right here — and a test that bailed
	// out earlier on a missing CacheDir would report something true but
	// uninformative instead.
	if _, err := os.Stat(filepath.Join("storage", "framework", "cache")); err == nil {
		t.Error("the cache wrote into storage/framework/cache, which is the leak this prevents")
	} else if !os.IsNotExist(err) {
		t.Fatalf("checking the project cache directory: %v", err)
	}

	dir := a.CacheDir()
	if dir == "" {
		t.Fatal("no cache directory was set aside for this App")
	}
	if got := countFiles(t, dir); got == 0 {
		t.Errorf("the cache wrote nothing under %s, so the entry went somewhere else", dir)
	}
}

// The directory has to be one the testing package owns, or nothing removes it.
// Asserted by location rather than by deleting and re-checking, because
// t.TempDir's own cleanup runs after this test returns.
func TestTheCacheDirectoryIsTheTestsTempDir(t *testing.T) {
	a := New(t, WithProviders(&cache.Provider{}), WithEnv(map[string]string{"CACHE_DRIVER": "file"}))

	dir := a.CacheDir()
	if dir == "" {
		t.Fatal("no cache directory was set aside for this App")
	}
	if !filepath.IsAbs(dir) {
		t.Errorf("cache directory %q is relative, so it resolves against whatever the working directory is", dir)
	}
	if !strings.HasPrefix(dir, os.TempDir()) {
		t.Errorf("cache directory %q is not under %q, so the testing package will not remove it", dir, os.TempDir())
	}
	if _, err := os.Stat(dir); err != nil {
		t.Errorf("cache directory %q does not exist: %v", dir, err)
	}

	// In the configuration the App's application resolved, which is the one
	// its cache provider built the store from.
	cfg := app.Get[*cache.Config](a.App())
	if cfg.File.Path != dir {
		t.Errorf("File.Path = %q, want %q", cfg.File.Path, dir)
	}
	if cfg.Prefix != a.CachePrefix() || !strings.HasPrefix(cfg.Prefix, "apptest_") {
		t.Errorf("Prefix = %q, want this App's own %q", cfg.Prefix, a.CachePrefix())
	}
}

// Two Apps must not share a directory, or one test's flush empties another's
// cache.
func TestEachAppGetsItsOwnCacheDirectory(t *testing.T) {
	first := New(t, WithProviders(&cache.Provider{}), WithEnv(map[string]string{"CACHE_DRIVER": "file"})).CacheDir()
	second := New(t, WithProviders(&cache.Provider{}), WithEnv(map[string]string{"CACHE_DRIVER": "file"})).CacheDir()

	if first == "" || second == "" {
		t.Fatal("an App got no cache directory")
	}
	if first == second {
		t.Errorf("both Apps were given %q", first)
	}
}

// WithSharedCache means "leave my cache alone", and that has to include where
// it lives — a test using it is deliberately looking at what another process
// wrote.
func TestWithSharedCacheLeavesTheDirectoryAlone(t *testing.T) {
	a := New(t, WithSharedCache(), WithProviders(&cache.Provider{}), WithEnv(map[string]string{
		"CACHE_DRIVER":    "memory",
		"CACHE_PREFIX":    "chosen_by_the_project:",
		"CACHE_FILE_PATH": "chosen/by/the/project",
	}))

	if got := a.CacheDir(); got != "" {
		t.Errorf("CacheDir() = %q, want empty under WithSharedCache", got)
	}
	cfg := app.Get[*cache.Config](a.App())
	// The project's own directory, resolved against the project root as
	// every project-relative path is — not a directory of the harness's.
	if want := a.App().Config().Path("chosen/by/the/project"); cfg.File.Path != want {
		t.Errorf("the configured path became %q, so WithSharedCache rewrote it anyway", cfg.File.Path)
	}
	if cfg.Prefix != "chosen_by_the_project:" {
		t.Errorf("the configured prefix became %q", cfg.Prefix)
	}
}

// An App with no cache provider has nothing to isolate, and the override
// that would isolate it is not a problem for being unused.
func TestNoCacheProviderMeansNoCacheDirectory(t *testing.T) {
	a := New(t)

	if got := a.CacheDir(); got != "" {
		t.Errorf("CacheDir() = %q, want empty with no cache provider", got)
	}
}

func countFiles(t *testing.T, dir string) int {
	t.Helper()
	count := 0
	err := filepath.Walk(dir, func(_ string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if !info.IsDir() {
			count++
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walking %s: %v", dir, err)
	}
	return count
}
