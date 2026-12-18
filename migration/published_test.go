package migration

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// environmentDialect matches a migration reading the database it is for, or
// where migrations live, from the process environment.
var environmentDialect = regexp.MustCompile(`os\.(Getenv|LookupEnv)\("(DB_DRIVER|MIGRATIONS_DIR)"\)`)

// A migration a module publishes, or the scaffold generates, is run by a
// migrator that knows which database it is migrating: the dialect a test
// harness migrates a scratch database with is not the one the process
// environment names. A migration reading DB_DRIVER renders for the
// environment's database instead, and two run side by side render each
// other's DDL. They read the migrator's dialect (GetMigrator().Dialect(),
// RunningDialect) or take one, as CreateFor does.
//
// The framework's own readers — the schema builder's default outside a run,
// the migrate command, the generator — are not migrations and are skipped.
func TestNoPublishedMigrationReadsTheDialectFromTheEnvironment(t *testing.T) {
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("expected the module root above migration/: %v", err)
	}
	checked := 0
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
		if strings.HasPrefix(rel, "migration"+string(filepath.Separator)) || strings.HasSuffix(rel, "_test.go") {
			return nil
		}
		switch filepath.Ext(path) {
		case ".go", ".tpl":
		default:
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		text := string(data)
		// A file registering a migration, as source or as a published stub.
		if !strings.Contains(text, "AddMigration(") {
			return nil
		}
		checked++
		for i, line := range strings.Split(text, "\n") {
			if environmentDialect.MatchString(line) {
				t.Errorf("%s:%d: a published migration reads the environment for its database: %s",
					rel, i+1, strings.TrimSpace(line))
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if checked == 0 {
		t.Fatal("found no published migrations to check, so this test proves nothing")
	}
}
