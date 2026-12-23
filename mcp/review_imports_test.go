package mcp

import (
	"context"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// review-code reports an import of a framework package whose name is not
// its path's last element when the import does not give that name, and
// leaves a named one alone, anywhere in the project.
func TestReviewCodeFlagsAnUnnamedImportOfARenamedPackage(t *testing.T) {
	root := t.TempDir()
	write := func(rel, source string) {
		t.Helper()
		path := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(source), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("internal/repos/post_repo.go", "package repos\n\nimport (\n\t\"lemmego.org/connectors/orm\"\n\t\"lemmego.org/orm\"\n)\n")
	write("cmd/app/main.go", "package main\n\nimport gpaorm \"lemmego.org/gpa/adapters/orm\"\n\nvar _ = gpaorm.X\n")
	write("internal/plugins/db.go", "package plugins\n\nimport ormconnector \"lemmego.org/connectors/orm\"\n")
	write("node_modules/x/y.go", "package y\n\nimport \"lemmego.org/connectors/orm\"\n")

	_, out, err := (&Server{}).reviewCode(context.Background(), nil, reviewCodeInput{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	var found []reviewCodeFinding
	for _, finding := range out.Findings {
		if finding.Rule == "import-name" {
			found = append(found, finding)
		}
	}
	if len(found) != 1 || found[0].Path != "internal/repos/post_repo.go" || found[0].Line != 4 ||
		!strings.Contains(found[0].Message, `ormconnector "lemmego.org/connectors/orm"`) {
		t.Fatalf("import-name findings = %+v", found)
	}
}

// namedImports is every framework package whose name is not its path's last
// element, read from the source beside this package.
func TestNamedImportsListsEveryRenamedPackage(t *testing.T) {
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	clause := regexp.MustCompile(`(?m)^package ([a-z0-9_]+)`)
	found := map[string]string{}
	err = filepath.WalkDir(root, func(file string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, file)
		rel = filepath.ToSlash(rel)
		if entry.IsDir() {
			if strings.HasPrefix(entry.Name(), ".") && rel != "." || entry.Name() == "testdata" ||
				entry.Name() == "node_modules" || rel == "cli/_scaffold" {
				return filepath.SkipDir
			}
			return nil
		}
		dir := path.Dir(rel)
		if !strings.HasSuffix(rel, ".go") || strings.HasSuffix(rel, "_test.go") || dir == "." {
			return nil
		}
		data, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		if match := clause.FindSubmatch(data); match != nil && string(match[1]) != "main" && string(match[1]) != path.Base(dir) {
			found["lemmego.org/"+dir] = string(match[1])
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(found) == 0 {
		t.Fatal("found no renamed package; the scan is broken")
	}
	for importPath, name := range found {
		if namedImports[importPath] != name {
			t.Errorf("namedImports[%q] = %q, want %q", importPath, namedImports[importPath], name)
		}
	}
	for importPath := range namedImports {
		if _, ok := found[importPath]; !ok {
			t.Errorf("namedImports lists %s, which is not a renamed package", importPath)
		}
	}
}
