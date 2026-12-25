package fsys

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var ctx = context.Background()

// Stat resolves the path as every other method does, so it cannot describe a
// file outside the disk's root; and a directory is no file.
func TestLocalStatRefusesAPathOutsideTheRootAndADirectory(t *testing.T) {
	parent := t.TempDir()
	if err := os.WriteFile(filepath.Join(parent, "outside.txt"), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	storage := NewLocalStorage(filepath.Join(parent, "root"))
	if info, err := storage.Stat(ctx, "../outside.txt"); err == nil {
		t.Fatalf("Stat() reached outside the root: %+v", info)
	}
	if err := storage.Write(ctx, "dir/file.txt", strings.NewReader("x")); err != nil {
		t.Fatal(err)
	}
	if _, err := storage.Stat(ctx, "dir"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Stat() of a directory = %v, want os.ErrNotExist", err)
	}
}

// A local write lands under its own name only once it is complete, readable by
// whatever serves the disk, and leaves no temporary file behind.
func TestLocalWriteIsAtomicAndReadable(t *testing.T) {
	root := t.TempDir()
	storage := NewLocalStorage(root)
	if err := storage.Write(ctx, "a/b.txt", strings.NewReader("done")); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(root, "a", "b.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o644 {
		t.Errorf("stored with mode %o, want 644", perm)
	}
	entries, err := os.ReadDir(filepath.Join(root, "a"))
	if err != nil || len(entries) != 1 {
		t.Fatalf("directory holds %v (%v), want only b.txt", entries, err)
	}
}

// A local disk's URL is its BaseURL and the escaped path, and a disk nothing
// serves says so instead of answering with a filesystem path.
func TestLocalURL(t *testing.T) {
	storage := NewLocalStorage(t.TempDir())
	if _, err := storage.URL(ctx, "avatars/1.png"); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("URL() of an unserved disk = %v, want ErrUnsupported", err)
	}
	storage.BaseURL = "https://example.com/storage/"
	got, err := storage.URL(ctx, "avatars/a b#1.png")
	if err != nil || got != "https://example.com/storage/avatars/a%20b%231.png" {
		t.Fatalf("URL() = %q, %v", got, err)
	}
	storage.URLDirs = []string{"avatars"}
	if _, err := storage.URL(ctx, "private/contract.pdf"); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("URL() outside the served directories = %v, want ErrUnsupported", err)
	}
	if _, err := storage.URL(ctx, "avatars/1.png"); err != nil {
		t.Fatalf("URL() inside the served directories = %v", err)
	}
}

// The local driver reads its URL from the disk's settings.
func TestTheLocalDriverReadsItsURLSettings(t *testing.T) {
	driver, err := Open(DRIVER_LOCAL, Settings{"path": t.TempDir(), "url": "https://example.com/storage", "url_dirs": "avatars, covers"})
	if err != nil {
		t.Fatal(err)
	}
	local := driver.(*LocalStorage)
	if local.BaseURL != "https://example.com/storage" || len(local.URLDirs) != 2 || local.URLDirs[1] != "covers" {
		t.Fatalf("local driver = %+v", local)
	}
}
