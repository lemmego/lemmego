package config

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// removedAPI matches a call to the package-level configuration this package
// no longer has: config.Set, config.Get, config.GetAll and config.GetInstance.
// A method on an instance — a.Config().Get, cfg.Set — is preceded by a dot or
// an identifier and does not match.
var removedAPI = regexp.MustCompile(`(^|[^.\w])config\.(Set|Get|GetAll|GetInstance)\(`)

// Go code calling the removed functions does not compile, so the compiler
// guards the module's packages. It does not guard what is not compiled here:
// the scaffold's templates, the configuration stubs a provider publishes as
// string constants, the README files, the agent skills and the documentation
// snapshot. Each of those is something a person copies into a project, where
// the old call would fail to build — so they are checked by text.
func TestNothingInTheModuleUsesTheRemovedGlobalConfiguration(t *testing.T) {
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("expected the module root above config/: %v", err)
	}

	// The upgrade notes show the old calls on purpose, as the "before".
	allowed := map[string]bool{
		filepath.Join("mcp", "corpus", "docs", "appendix", "upgrading.md"): true,
	}

	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "node_modules", "testdata":
				return filepath.SkipDir
			}
			return nil
		}
		switch filepath.Ext(path) {
		case ".go", ".tpl", ".md":
		default:
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		if allowed[rel] {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for i, line := range strings.Split(string(data), "\n") {
			if removedAPI.MatchString(line) {
				t.Errorf("%s:%d uses the removed package-level configuration: %s",
					rel, i+1, strings.TrimSpace(line))
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
