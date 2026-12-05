package fsys

import (
	"bytes"
	"errors"
	"io"
	"mime/multipart"
	"os"
	"path/filepath"
	"testing"
)

func TestMemoryStorageOperationsAndErrors(t *testing.T) {
	storage := NewMemoryStorage()
	if storage.Driver() != DRIVER_MEMORY {
		t.Fatalf("driver = %q", storage.Driver())
	}
	if exists, err := storage.Exists("docs/a.txt"); err != nil || exists {
		t.Fatalf("missing file exists = %v, %v", exists, err)
	}
	if _, err := storage.Read("missing"); !os.IsNotExist(err) {
		t.Fatalf("missing read error = %v", err)
	}
	if err := storage.Write("docs/a.txt", []byte("original")); err != nil {
		t.Fatal(err)
	}
	if exists, err := storage.Exists("docs/a.txt"); err != nil || !exists {
		t.Fatalf("existing file = %v, %v", exists, err)
	}
	reader, err := storage.Read("docs/a.txt")
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(reader)
	reader.Close()
	if err != nil || string(body) != "original" {
		t.Fatalf("read body = %q, err = %v", body, err)
	}
	if err := storage.Copy("missing", "copy"); !os.IsNotExist(err) {
		t.Fatalf("missing copy error = %v", err)
	}
	if err := storage.Copy("docs/a.txt", "docs/copy.txt"); err != nil {
		t.Fatal(err)
	}
	if err := storage.Rename("missing", "renamed"); !os.IsNotExist(err) {
		t.Fatalf("missing rename error = %v", err)
	}
	if err := storage.Rename("docs/copy.txt", "docs/renamed.txt"); err != nil {
		t.Fatal(err)
	}
	if got, err := storage.GetUrl("docs/renamed.txt"); err != nil || got != "mem://docs/renamed.txt" {
		t.Fatalf("memory URL = %q, %v", got, err)
	}
	if _, err := storage.GetUrl("missing"); !os.IsNotExist(err) {
		t.Fatalf("missing URL error = %v", err)
	}
	if err := storage.CreateDirectory("docs/"); err != nil {
		t.Fatal(err)
	}
	if err := storage.CreateDirectory("docs"); err == nil {
		t.Fatal("memory storage accepted a directory without a trailing slash")
	}
	if _, err := storage.Open("docs/a.txt"); err == nil {
		t.Fatal("memory storage unexpectedly returned an os.File")
	}
	if err := storage.Delete("missing"); !os.IsNotExist(err) {
		t.Fatalf("missing delete error = %v", err)
	}
	if err := storage.Delete("docs/a.txt"); err != nil {
		t.Fatal(err)
	}
}

func TestMemoryStorageUploadStoresMultipartFile(t *testing.T) {
	source, err := os.CreateTemp(t.TempDir(), "upload-*")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := source.WriteString("memory upload"); err != nil {
		t.Fatal(err)
	}
	if _, err := source.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	defer source.Close()

	storage := NewMemoryStorage()
	if file, err := storage.Upload(source, &multipart.FileHeader{Filename: "a.txt"}, "documents"); err != nil || file != nil {
		t.Fatalf("memory upload = %v, %v", file, err)
	}
	reader, err := storage.Read(filepath.Join("documents", "a.txt"))
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(reader)
	reader.Close()
	if err != nil || string(body) != "memory upload" {
		t.Fatalf("uploaded content = %q, err = %v", body, err)
	}
}

func TestLocalStorageRenameCopyOpenURLAndDelete(t *testing.T) {
	root := t.TempDir()
	storage := NewLocalStorage(root)
	if err := storage.Write("nested/source.txt", []byte("source")); err != nil {
		t.Fatal(err)
	}
	if err := storage.Copy("nested/source.txt", "copied/file.txt"); err != nil {
		t.Fatal(err)
	}
	opened, err := storage.Open("copied/file.txt")
	if err != nil {
		t.Fatal(err)
	}
	openedBody, err := io.ReadAll(opened)
	opened.Close()
	if err != nil || string(openedBody) != "source" {
		t.Fatalf("opened body = %q, err = %v", openedBody, err)
	}
	url, err := storage.GetUrl("copied/file.txt")
	if err != nil || url != filepath.Join(root, "copied/file.txt") {
		t.Fatalf("local URL = %q, err = %v", url, err)
	}
	if err := storage.Rename("copied/file.txt", "copied/renamed.txt"); err != nil {
		t.Fatal(err)
	}
	if err := storage.Delete("copied/renamed.txt"); err != nil {
		t.Fatal(err)
	}
	if _, err := storage.Open("../outside"); err == nil {
		t.Fatal("open accepted a traversal path")
	}
	if err := storage.Copy("../outside", "safe.txt"); err == nil {
		t.Fatal("copy accepted a traversal source")
	}
}

func TestLocalStorageUploadReturnsReadableFile(t *testing.T) {
	storage := NewLocalStorage(filepath.Join(t.TempDir(), "new-root"))
	source, err := os.CreateTemp(t.TempDir(), "upload-*")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := source.WriteString("local upload"); err != nil {
		t.Fatal(err)
	}
	if _, err := source.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	defer source.Close()

	stored, err := storage.Upload(source, &multipart.FileHeader{Filename: "a.txt"}, "avatars")
	if err != nil {
		t.Fatal(err)
	}
	defer stored.Close()
	body, err := io.ReadAll(stored)
	if err != nil || !bytes.Equal(body, []byte("local upload")) {
		t.Fatalf("returned upload file body = %q, err = %v", body, err)
	}
	if exists, err := storage.Exists("avatars/a.txt"); err != nil || !exists {
		t.Fatalf("uploaded path exists = %v, %v", exists, err)
	}
	if _, err := storage.GetUrl("../outside"); err == nil {
		t.Fatal("URL accepted a traversal path")
	}
	if _, err := storage.Read("missing"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing read error = %v", err)
	}
}
