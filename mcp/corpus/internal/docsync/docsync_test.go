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

// docsSite is a checkout with one page, as ResolveDocsDir accepts it.
func docsSite(t *testing.T) (root, docs string) {
	t.Helper()
	root = t.TempDir()
	docs = filepath.Join(root, "content", "docs")
	if err := os.MkdirAll(docs, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(docs, "intro.md"), []byte("intro"), 0o644); err != nil {
		t.Fatal(err)
	}
	return root, docs
}

func env(values map[string]string) func(string) string {
	return func(name string) string { return values[name] }
}

// LEMMEGO_DOCS_SITE set is the only place looked, and a checkout there is
// found ahead of any fallback.
func TestLocateUsesTheVariable(t *testing.T) {
	root, docs := docsSite(t)
	_, other := docsSite(t)
	dir, reason, err := Locate(env(map[string]string{SiteEnv: root}), []string{filepath.Dir(filepath.Dir(other))})
	if err != nil || dir != docs || reason != "" {
		t.Fatalf("Locate = %q, %q, %v; want %q", dir, reason, err, docs)
	}
}

// Set to something that is not a checkout, it is an error — never a skip,
// which would compare nothing and pass.
func TestLocateFailsOnAVariableThatNamesNoCheckout(t *testing.T) {
	_, fallback := docsSite(t)
	for name, site := range map[string]string{
		"missing":     filepath.Join(t.TempDir(), "nope"),
		"no markdown": t.TempDir(),
	} {
		t.Run(name, func(t *testing.T) {
			dir, _, err := Locate(env(map[string]string{SiteEnv: site}), []string{fallback})
			if err == nil || dir != "" {
				t.Fatalf("Locate = %q, %v; want an error", dir, err)
			}
			if !strings.Contains(err.Error(), SiteEnv+"="+site) {
				t.Fatalf("the error %q does not name %s and its value", err, SiteEnv)
			}
		})
	}
}

// Unset, the fallbacks are tried in order; none found is a reason to skip
// that names every path tried and the variable.
func TestLocateFallsBackWhenTheVariableIsUnset(t *testing.T) {
	_, docs := docsSite(t)
	missing := filepath.Join(t.TempDir(), "lemmego.github.io")
	dir, _, err := Locate(env(nil), []string{missing, docs})
	if err != nil || dir != docs {
		t.Fatalf("Locate = %q, %v; want the second fallback %q", dir, err, docs)
	}

	other := filepath.Join(t.TempDir(), "elsewhere")
	dir, reason, err := Locate(env(nil), []string{missing, other})
	if err != nil || dir != "" {
		t.Fatalf("Locate = %q, %v; want nothing found and no error", dir, err)
	}
	for _, want := range []string{missing, other, SiteEnv} {
		if !strings.Contains(reason, want) {
			t.Errorf("the skip reason %q does not name %s", reason, want)
		}
	}
}
