package cli

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// gen repo writes a repository over orm.Model into a package of its own
// below the repos directory, once: a second run leaves the file the project
// has changed alone.
func TestRepoGeneratorScaffoldsOnce(t *testing.T) {
	root := t.TempDir()
	chdirForTest(t, root)
	seedPaths(t, projectPaths{ModelPath: "./internal/models"})
	if err := os.WriteFile("go.mod", []byte("module example.test/app\n\ngo 1.22\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := repoCmd.RunE(repoCmd, []string{"BlogPost"}); err != nil {
		t.Fatal(err)
	}
	generated := readGeneratedFile(t, "internal/repos/blogpost/blog_post_repo.go")
	if _, err := parser.ParseFile(token.NewFileSet(), "blog_post_repo.go", generated, parser.AllErrors); err != nil {
		t.Fatalf("the scaffold does not parse: %v\n%s", err, generated)
	}
	for _, want := range []string{
		"package blogpost",
		`"example.test/app/internal/models"`,
		"blogpost.BlogPost().Latest(c, c.Page(), 15)",
		"type BlogPostRepository struct{}",
		"func BlogPost() BlogPostRepository",
		"return orm.Model[models.BlogPost]()",
		"func (r BlogPostRepository) Find(ctx context.Context, id any) (*models.BlogPost, error)",
		"return r.query().Latest().Paginate(ctx, page, perPage)",
		"func (r BlogPostRepository) Create(ctx context.Context, blogPost *models.BlogPost) error",
	} {
		if !strings.Contains(generated, want) {
			t.Errorf("missing %q in\n%s", want, generated)
		}
	}
	if strings.Contains(generated, "DO NOT EDIT") {
		t.Error("a scaffolded file says DO NOT EDIT; it is the project's to change")
	}

	edited := []byte(generated + "\n// the project's own change\n")
	if err := os.WriteFile(filepath.FromSlash("internal/repos/blogpost/blog_post_repo.go"), edited, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := repoCmd.RunE(repoCmd, []string{"BlogPost"}); err == nil || !strings.Contains(err.Error(), "never overwritten") {
		t.Fatalf("a second run = %v, want a refusal", err)
	}
	if got := readGeneratedFile(t, "internal/repos/blogpost/blog_post_repo.go"); got != string(edited) {
		t.Fatal("a second run changed the project's file")
	}
	if err := repoCmd.RunE(repoCmd, []string{"not a model"}); err == nil {
		t.Fatal("a name that is not a Go type was accepted")
	}
}

// A repository package per resource is the default because a project's
// repositories in one package recompile together, with everything that
// imports them, after an edit to any of them. --flat keeps the one
// package, as projects generated before it have; --dir names the package.
func TestRepoGeneratorPackagePerResourceFlatAndDir(t *testing.T) {
	root := t.TempDir()
	chdirForTest(t, root)
	seedPaths(t, projectPaths{ModelPath: "./internal/models"})
	if err := os.WriteFile("go.mod", []byte("module example.test/app\n\ngo 1.22\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run := func(args []string, flags map[string]string) error {
		t.Helper()
		cmd := *repoCmd
		cmd.ResetFlags()
		cmd.Flags().String("dir", "", "")
		cmd.Flags().Bool("flat", false, "")
		for name, value := range flags {
			if err := cmd.Flags().Set(name, value); err != nil {
				t.Fatal(err)
			}
		}
		return cmd.RunE(&cmd, args)
	}
	for _, c := range []struct {
		model string
		flags map[string]string
		path  string
		pkg   string
	}{
		{"Post", nil, "internal/repos/post/post_repo.go", "package post"},
		{"Invoice", map[string]string{"flat": "true"}, "internal/repos/invoice_repo.go", "package repos"},
		{"Refund", map[string]string{"dir": "billing"}, "internal/repos/billing/refund_repo.go", "package billing"},
		{"Type", nil, "internal/repos/types/type_repo.go", "package types"},
	} {
		if err := run([]string{c.model}, c.flags); err != nil {
			t.Fatalf("%s: %v", c.model, err)
		}
		if got := readGeneratedFile(t, c.path); !strings.Contains(got, c.pkg+"\n") {
			t.Errorf("%s: %s does not declare %s:\n%s", c.model, c.path, c.pkg, got)
		}
	}
	if err := run([]string{"Charge"}, map[string]string{"flat": "true", "dir": "billing"}); err == nil {
		t.Fatal("--flat with --dir was accepted")
	}
}
