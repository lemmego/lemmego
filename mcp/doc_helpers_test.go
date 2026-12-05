package mcp

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestDocumentationRootDiscoveryAcceptsNamedLayouts(t *testing.T) {
	site := t.TempDir()
	contentDocs := filepath.Join(site, "content", "docs")
	if err := os.MkdirAll(contentDocs, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(contentDocs, "one.md"), []byte("page"), 0o600); err != nil {
		t.Fatal(err)
	}
	docs := t.TempDir()
	if err := os.WriteFile(filepath.Join(docs, "two.md"), []byte("page"), 0o600); err != nil {
		t.Fatal(err)
	}
	empty := t.TempDir()
	if err := os.Mkdir(filepath.Join(empty, "nested"), 0o755); err != nil {
		t.Fatal(err)
	}

	server := &Server{docsRoots: []string{site, docs, site, empty}}
	got := server.docsContentDirs()
	if !reflect.DeepEqual(got, []string{contentDocs, docs}) {
		t.Fatalf("content directories = %#v", got)
	}
	if !holdsMarkdown(contentDocs) || holdsMarkdown(filepath.Join(empty, "nested")) || holdsMarkdown(filepath.Join(empty, "missing")) {
		t.Fatal("markdown root detection did not distinguish populated, empty, and missing directories")
	}
	if roots := server.docsRootFS(); len(roots) != 2 {
		t.Fatalf("named docs filesystems = %d", len(roots))
	}
	if roots := (&Server{}).docsRootFS(); len(roots) != 1 {
		t.Fatalf("snapshot filesystems = %d", len(roots))
	}
}

func TestDocumentationTextHelpersHandleHeadersSectionsAndTruncation(t *testing.T) {
	title, rest := splitFrontMatter("---\ntitle: 'Readable title'\n---\nBody")
	if title != "Readable title" || rest != "Body" {
		t.Fatalf("front matter = %q, %q", title, rest)
	}
	if title, rest := splitFrontMatter("---\ntitle: missing end"); title != "" || rest != "---\ntitle: missing end" {
		t.Fatalf("unterminated front matter = %q, %q", title, rest)
	}

	clean := stripShortcodes("before {{< callout type=warning >}}keep{{< /callout >}} after")
	if strings.Contains(clean, "callout") || !strings.Contains(clean, "keep") {
		t.Fatalf("shortcodes were not stripped correctly: %q", clean)
	}
	sections := splitSections("opening\n# First\nfirst body\n## Second\nsecond body")
	if len(sections) != 3 || sections[0].heading != "(top)" || sections[1].heading != "First" || sections[2].heading != "Second" {
		t.Fatalf("sections = %#v", sections)
	}
	if got := truncate("  abcdef  ", 3); got != "abc\n… (truncated)" {
		t.Fatalf("truncated text = %q", got)
	}
	if got := truncate("  short  ", 9); got != "short" {
		t.Fatalf("short text = %q", got)
	}
}

func TestModuleAPINormalizesShortNamesAndReportsGoDocErrors(t *testing.T) {
	if got := normaliseModulePath("api"); got != "lemmego.org/app" {
		t.Fatalf("legacy core module name = %q, want lemmego.org/app", got)
	}
	if got := normaliseModulePath("app"); got != "lemmego.org/app" {
		t.Fatalf("core module path = %q", got)
	}
	if got := normaliseModulePath(" cache "); got != "lemmego.org/cache" {
		t.Fatalf("short module path = %q", got)
	}
	if got := normaliseModulePath("lemmego/orm"); got != "lemmego.org/orm" {
		t.Fatalf("prefixed module path = %q", got)
	}
	if got := normaliseModulePath("example.org/custom"); got != "example.org/custom" {
		t.Fatalf("full module path = %q", got)
	}
	if got := normaliseModulePath(" "); got != "" {
		t.Fatalf("empty module path = %q", got)
	}

	result, _, err := (&Server{}).moduleAPI(context.Background(), nil, moduleAPIInput{Module: "not-a-module-that-exists"})
	if err != nil || result == nil || !result.IsError || !strings.Contains(toolText(result), "go doc") {
		t.Fatalf("unknown module result = %#v, err = %v", result, err)
	}
}
