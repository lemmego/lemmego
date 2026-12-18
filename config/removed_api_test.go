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

// removedConfigAPI matches the string-keyed configuration v0.4.0 replaced with
// typed configurations: config.Configuration, config.M, config.New,
// config.NewContext, config.FromContext and config.MustEnv; app.WithConfig and
// apptest.WithConfig, which took a config.M; the scaffold's configs.All; and
// AppConfig, which is Config now.
var removedConfigAPI = regexp.MustCompile(
	`(^|[^.\w])(config\.(Configuration|M|New|NewContext|FromContext|MustEnv)\b|(app|apptest)\.WithConfig\(|configs\.All\(\))|\.AppConfig\(\)`)

// The compiler guards the module's own packages against the removed
// configuration API, but not what it does not compile: the scaffold's Go
// files and templates under cli/_scaffold, which a project is generated
// from, and code kept in strings and comments, which a person copies into
// one. Those are checked by text.
//
// Documentation is not checked here: the README files, skills and the mcp
// corpus describe the removed API until they are rewritten for v0.4.0.
func TestNothingInTheModuleUsesTheRemovedConfigurationAPI(t *testing.T) {
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	self := filepath.Join("config", "removed_api_test.go")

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
		rel, _ := filepath.Rel(root, path)
		if rel == self || !scannedAsCode(rel) {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for i, line := range strings.Split(string(data), "\n") {
			if removedConfigAPI.MatchString(line) {
				t.Errorf("%s:%d uses the removed configuration API: %s",
					rel, i+1, strings.TrimSpace(line))
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// scannedAsCode reports whether the file at rel is Go source: the module's
// own, or the scaffold's Go files and templates a project is generated from.
func scannedAsCode(rel string) bool {
	switch filepath.Ext(rel) {
	case ".go":
		return true
	case ".tpl":
		return strings.HasPrefix(rel, filepath.Join("cli", "_scaffold")+string(filepath.Separator))
	}
	return false
}
