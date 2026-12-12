package fsys

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestLocalStorageSizeIsTheFileSize(t *testing.T) {
	storage := NewLocalStorage(t.TempDir())
	if err := storage.Write("notes/a.txt", []byte("twelve bytes")); err != nil {
		t.Fatal(err)
	}
	size, err := storage.Size("notes/a.txt")
	if err != nil || size != 12 {
		t.Fatalf("Size() = %d, %v; want 12", size, err)
	}
	if _, err := storage.Size("notes/missing.txt"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Size() of a missing file = %v, want os.ErrNotExist", err)
	}
}

// Size resolves the path as every other method does, so it cannot stat a
// file outside the disk's root.
func TestLocalStorageSizeRefusesAPathOutsideTheRoot(t *testing.T) {
	parent := t.TempDir()
	if err := os.WriteFile(filepath.Join(parent, "outside.txt"), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	storage := NewLocalStorage(filepath.Join(parent, "root"))
	if size, err := storage.Size("../outside.txt"); err == nil {
		t.Fatalf("Size() reached outside the root and read %d bytes", size)
	}
}

func TestMemoryStorageSizeIsTheContentLength(t *testing.T) {
	storage := NewMemoryStorage()
	if err := storage.Write("a.txt", []byte("seven b")); err != nil {
		t.Fatal(err)
	}
	size, err := storage.Size("a.txt")
	if err != nil || size != 7 {
		t.Fatalf("Size() = %d, %v; want 7", size, err)
	}
	if _, err := storage.Size("missing.txt"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Size() of a missing file = %v, want os.ErrNotExist", err)
	}
}
