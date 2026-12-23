package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// gen dto writes a JSON-tagged struct into internal/dto/<resource>/ and, with
// --model, constructors that copy from the model — and the project builds.
func TestDTOGeneratorWritesAStructAndAConstructorThatBuild(t *testing.T) {
	root := t.TempDir()
	chdirForTest(t, root)
	seedPaths(t, projectPaths{DTOPath: "./internal/dto", ModelPath: "./internal/models"})
	files := map[string]string{
		"go.mod":                     "module example.test/app\n\ngo 1.22\n",
		"internal/models/article.go": "package models\n\ntype Article struct {\n\tID uint64\n\tTitle string\n\tAuthorID uint64\n\tSecret string\n}\n",
	}
	for rel, source := range files {
		if err := os.MkdirAll(filepath.Dir(rel), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(rel, []byte(source), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	for _, flag := range [][2]string{{"dir", "articles"}, {"model", "Article"}} {
		previous, _ := dtoCmd.Flags().GetString(flag[0])
		t.Cleanup(func() { _ = dtoCmd.Flags().Set(flag[0], previous) })
		if err := dtoCmd.Flags().Set(flag[0], flag[1]); err != nil {
			t.Fatal(err)
		}
	}
	for _, field := range []string{"id:uint64", "title:string", "author_id:uint64"} {
		if err := dtoCmd.Flags().Set("field", field); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { _ = dtoCmd.Flags().Lookup("field").Value.(interface{ Replace([]string) error }).Replace(nil) })
	if err := dtoCmd.RunE(dtoCmd, []string{"article"}); err != nil {
		t.Fatal(err)
	}

	generated := readGeneratedFile(t, "internal/dto/articles/article.go")
	for _, want := range []string{
		"package articles",
		`import "example.test/app/internal/models"`,
		"ID       uint64 `json:\"id\"`",
		"Title    string `json:\"title\"`",
		"AuthorID uint64 `json:\"author_id\"`",
		"func ArticleFrom(model *models.Article) Article {",
		"func ArticlesFrom(models []models.Article) []Article {",
	} {
		if !strings.Contains(generated, want) {
			t.Errorf("missing %q in\n%s", want, generated)
		}
	}
	if strings.Contains(generated, "Secret") {
		t.Errorf("the DTO copies a field it was not given:\n%s", generated)
	}

	build := exec.Command("go", "build", "./...")
	build.Env = append(os.Environ(), "GOWORK=off", "GOFLAGS=-mod=mod")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("the generated DTO does not build: %v\n%s", err, output)
	}
}

func TestDTOGeneratorRefusesWhatItCannotWrite(t *testing.T) {
	root := t.TempDir()
	chdirForTest(t, root)
	seedPaths(t, projectPaths{DTOPath: "./internal/dto", ModelPath: "./internal/models"})

	for name, generator := range map[string]*DTOGenerator{
		"a name that is not snake case": NewDTOGenerator("Not-Valid", "", "", nil),
		"a field with no type":          NewDTOGenerator("article", "", "", []string{"title"}),
		"a type that is not Go":         NewDTOGenerator("article", "", "", []string{"title:not a type"}),
		"a path out of the directory":   NewDTOGenerator("article", "../outside", "", nil),
		"a model that is not a name":    NewDTOGenerator("article", "", "models.Article", nil),
		"a model with no go.mod":        NewDTOGenerator("article", "", "Article", nil),
	} {
		if err := generator.Generate(); err == nil {
			t.Errorf("%s: generated anyway", name)
		}
	}

	// With no fields and no model: an id, and no constructor.
	if err := NewDTOGenerator("tag", "", "", nil).Generate(); err != nil {
		t.Fatal(err)
	}
	generated := readGeneratedFile(t, "internal/dto/tag.go")
	if !strings.Contains(generated, "package dto") || !strings.Contains(generated, "ID string `json:\"id\"`") ||
		strings.Contains(generated, "From(") {
		t.Fatalf("unexpected default DTO:\n%s", generated)
	}
}
