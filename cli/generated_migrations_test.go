package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Every migration a generated project starts with is registered with
// migration.Add under its file's name — the version written once — and the
// ones whose DDL differs per database choose it when they run, so a project
// developed on SQLite and deployed on Postgres or MySQL migrates with the same
// files.
func TestGeneratedMigrationsAreRegisteredWithAdd(t *testing.T) {
	configs := append(moduleCombinations(), sessionCombinations()...)
	seen := map[string]bool{}
	for _, cfg := range configs {
		t.Run(cfg.Name, func(t *testing.T) {
			root := scaffoldContractProject(t, cfg)
			dir := filepath.Join(root, "internal", "migrations")
			files, err := filepath.Glob(filepath.Join(dir, "*.go"))
			if err != nil {
				t.Fatal(err)
			}
			for _, path := range files {
				base := filepath.Base(path)
				if base == "migrations.go" || strings.HasSuffix(base, "_test.go") {
					continue
				}
				data, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				source := string(data)
				name := strings.TrimSuffix(base, ".go")
				seen[name] = true
				if strings.Contains(source, "AddMigration") || strings.Contains(source, "func init()") {
					t.Errorf("%s registers itself the v0.7 way:\n%s", base, source)
				}
				if !strings.Contains(source, `migration.Add("`+name+`",`) {
					t.Errorf("%s is not registered with migration.Add(%q, …)", base, name)
				}
				version, _, _ := strings.Cut(name, "_")
				if strings.Count(source, version) != 1 {
					t.Errorf("%s writes its version %d times; want once", base, strings.Count(source, version))
				}
			}
			for _, rel := range []string{
				"20250903034100_create_sessions_table.go",
				"20261110000000_create_notifications_table.go",
				"20250903034030_create_remember_tokens_table.go",
			} {
				data, err := os.ReadFile(filepath.Join(dir, rel))
				if err != nil {
					continue // not selected in this configuration
				}
				source := string(data)
				if !strings.Contains(source, "migration.SQLFor(") {
					t.Errorf("%s does not choose its DDL for the database being migrated", rel)
				}
				for _, fixed := range []string{"db.Postgres", "db.MySQL", "db.SQLite", "generated for"} {
					if strings.Contains(source, fixed) {
						t.Errorf("%s still fixes its dialect when generated (%q)", rel, fixed)
					}
				}
			}
		})
	}
	for _, name := range []string{
		"20250903034025_create_users_table",
		"20250903034030_create_remember_tokens_table",
		"20250903034100_create_sessions_table",
		"20261110000000_create_notifications_table",
	} {
		if !seen[name] {
			t.Errorf("no configuration generated %s, so this test did not check it", name)
		}
	}
}

// The users table is declared with the shortcuts, and its DDL is the one v0.7
// generated: ID is BigIncrements("id").Primary() and Timestamps the nullable
// DATETIME(6) pair, so a project created before keeps a matching schema.
func TestTheScaffoldedUsersTableUsesTheShortcuts(t *testing.T) {
	cfg := moduleCombinations()[0]
	root := scaffoldContractProject(t, cfg)
	source := readGenerated(t, root, "internal/migrations/20250903034025_create_users_table.go")
	for _, want := range []string{"t.ID()", "t.Timestamps()", `migration.Drop("users")`} {
		if !strings.Contains(source, want) {
			t.Errorf("the users migration lacks %s:\n%s", want, source)
		}
	}
}
