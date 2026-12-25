package cli

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// gen repo writes a repository over orm.Model beside the models, once: a
// second run leaves the file the project has changed alone.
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
	generated := readGeneratedFile(t, "internal/repos/blog_post_repo.go")
	if _, err := parser.ParseFile(token.NewFileSet(), "blog_post_repo.go", generated, parser.AllErrors); err != nil {
		t.Fatalf("the scaffold does not parse: %v\n%s", err, generated)
	}
	for _, want := range []string{
		"package repos",
		`"example.test/app/internal/models"`,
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
	if err := os.WriteFile(filepath.FromSlash("internal/repos/blog_post_repo.go"), edited, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := repoCmd.RunE(repoCmd, []string{"BlogPost"}); err == nil || !strings.Contains(err.Error(), "never overwritten") {
		t.Fatalf("a second run = %v, want a refusal", err)
	}
	if got := readGeneratedFile(t, "internal/repos/blog_post_repo.go"); got != string(edited) {
		t.Fatal("a second run changed the project's file")
	}
	if err := repoCmd.RunE(repoCmd, []string{"not a model"}); err == nil {
		t.Fatal("a name that is not a Go type was accepted")
	}
}
