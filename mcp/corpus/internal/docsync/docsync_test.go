package docsync

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResolveDocsDirAcceptsKnownRoots(t *testing.T) {
	root := t.TempDir()
	docs := filepath.Join(root, "content", "docs")
	if err := os.MkdirAll(filepath.Join(docs, "guide"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(docs, "guide", "intro.md"), []byte("intro"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(docs, "overview.md"), []byte("overview"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, input := range []string{root, docs} {
		got, err := ResolveDocsDir(input)
		if err != nil || got != docs {
			t.Errorf("ResolveDocsDir(%q) = %q, %v; want %q", input, got, err, docs)
		}
	}
	if _, err := ResolveDocsDir(t.TempDir()); err == nil {
		t.Error("ResolveDocsDir accepted a directory without markdown pages")
	}
}

func TestPagesReadsNestedMarkdownOnly(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "guide"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "guide", "start.md"), []byte("start"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "guide", "image.png"), []byte("ignored"), 0o644); err != nil {
		t.Fatal(err)
	}
	pages, err := Pages(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(pages) != 1 || string(pages["guide/start.md"]) != "start" {
		t.Fatalf("Pages = %#v", pages)
	}
	if _, err := Pages(filepath.Join(root, "missing")); err == nil {
		t.Error("Pages accepted a missing directory")
	}
}

func TestSyncReplacesSnapshotAndWritesProvenance(t *testing.T) {
	source := t.TempDir()
	if err := os.MkdirAll(filepath.Join(source, "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "nested", "page.md"), []byte("current"), 0o644); err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(t.TempDir(), "snapshot")
	if err := os.MkdirAll(destination, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(destination, "stale.md"), []byte("stale"), 0o644); err != nil {
		t.Fatal(err)
	}
	count, err := Sync(source, destination)
	if err != nil || count != 1 {
		t.Fatalf("Sync = %d, %v; want one page", count, err)
	}
	if _, err := os.Stat(filepath.Join(destination, "stale.md")); !os.IsNotExist(err) {
		t.Fatalf("stale page still exists, stat error = %v", err)
	}
	if body, err := os.ReadFile(filepath.Join(destination, "nested", "page.md")); err != nil || string(body) != "current" {
		t.Fatalf("copied page = %q, %v", body, err)
	}
	if _, err := Sync(t.TempDir(), filepath.Join(t.TempDir(), "empty")); err == nil {
		t.Error("Sync accepted a source without markdown pages")
	}

	provenance := filepath.Join(t.TempDir(), "provenance.yml")
	if err := WriteProvenance(provenance, source, count); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(provenance)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), "pages: 1\n") || !strings.Contains(string(body), "commit: unknown\n") || !strings.Contains(string(body), "taken: ") {
		t.Fatalf("provenance = %q", body)
	}
}
