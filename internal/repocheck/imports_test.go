package repocheck

import (
	"bytes"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// A package whose name is not the last element of its import path —
// lemmego.org/connectors/orm is package ormconnector — must be imported with
// its name, everywhere the repository writes such an import: its Go code, the
// scaffold and generator templates a project is made from, and its
// documentation. goimports treats an unnamed import as providing the path's
// last element, so in an application that also imports lemmego.org/orm it adds
// a second, named import beside the unnamed one, and the file stops
// compiling. A named import it leaves alone.
func TestPackagesWhoseNameDiffersFromTheirPathAreImportedByName(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	files, err := gitFiles(root)
	if err != nil {
		files, err = walkFiles(root)
		if err != nil {
			t.Fatal(err)
		}
	}

	named := namedPackages(t, root, files)
	if named["lemmego.org/connectors/orm"] != "ormconnector" {
		t.Fatalf("found no package named differently from its path (%v); the scan is broken", named)
	}
	var paths []string
	for importPath := range named {
		paths = append(paths, regexp.QuoteMeta(importPath))
	}
	sort.Strings(paths)
	// An import line with no name: optional "import", then the quoted path
	// first on the line, in Go source, a template or a Markdown example.
	unnamed := regexp.MustCompile(`(?m)^[ \t]*(?:import[ \t]+)?"(` + strings.Join(paths, "|") + `)"[ \t]*(?://.*)?$`)

	for _, rel := range files {
		switch path.Ext(rel) {
		case ".go", ".tpl", ".txt", ".md", ".tmpl":
		default:
			continue
		}
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			continue
		}
		for _, match := range unnamed.FindAllSubmatchIndex(data, -1) {
			line := bytes.Count(data[:match[0]], []byte("\n")) + 1
			importPath := string(data[match[2]:match[3]])
			t.Errorf("%s:%d imports %s without its name; write %s %q", rel, line, importPath, named[importPath], importPath)
		}
	}
}

// namedPackages maps each package's import path to its name, for the
// packages whose name is not their directory's.
var packageClause = regexp.MustCompile(`(?m)^package ([a-z0-9_]+)`)

func namedPackages(t *testing.T, root string, files []string) map[string]string {
	t.Helper()
	named := map[string]string{}
	for _, rel := range files {
		dir := path.Dir(rel)
		if !strings.HasSuffix(rel, ".go") || strings.HasSuffix(rel, "_test.go") || dir == "." ||
			strings.Contains(rel, "testdata/") || strings.HasPrefix(rel, "cli/_scaffold/") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			continue
		}
		match := packageClause.FindSubmatch(data)
		if match == nil || string(match[1]) == "main" || string(match[1]) == path.Base(dir) {
			continue
		}
		named["lemmego.org/"+dir] = string(match[1])
	}
	return named
}
