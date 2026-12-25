package cli

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const factoryModels = `package models

import "time"

type Status string

type Post struct {
	ID          uint64 ` + "`orm:\"primaryKey;autoIncrement\"`" + `
	UserID      uint64
	Title       string
	Body        string
	AuthorEmail string
	Slug        string
	Views       int64
	Score       int
	Rating      float32
	Published   bool
	Status      Status
	PublishedAt time.Time
	CreatedAt   time.Time
	UpdatedAt   time.Time
	DeletedAt   *time.Time
	Author      *User
	Tags        []Tag
	secret      string
}

type User struct {
	ID   uint64
	Name string
}

type Tag struct{ ID uint64 }
`

// gen factory reads the model with go/types and writes a definition giving
// each field a fake value by its name and type, once.
func TestFactoryGeneratorScaffoldsOnceFromTheModel(t *testing.T) {
	root := t.TempDir()
	chdirForTest(t, root)
	seedPaths(t, projectPaths{ModelPath: "./internal/models"})
	if err := os.WriteFile("go.mod", []byte("module example.test/app\n\ngo 1.22\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.FromSlash("internal/models"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.FromSlash("internal/models/post.go"), []byte(factoryModels), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := factoryCmd.RunE(factoryCmd, []string{"Post"}); err != nil {
		t.Fatal(err)
	}
	generated := readGeneratedFile(t, "internal/factories/post.go")
	if _, err := parser.ParseFile(token.NewFileSet(), "post.go", generated, parser.AllErrors); err != nil {
		t.Fatalf("the scaffold does not parse: %v\n%s", err, generated)
	}
	for _, want := range []string{
		"package factories",
		`"lemmego.org/factory"`,
		`"lemmego.org/fake"`,
		`"example.test/app/internal/models"`,
		"var Post = factory.New(func(f *fake.Faker) models.Post {",
		"Title:       f.Sentence(4),",
		"Body:        f.Paragraph(),",
		"AuthorEmail: f.Unique().Email(),",
		"Slug:        f.Unique().Slug(3),",
		"Views:       int64(f.Int(1, 1000)),",
		"Score:       f.Int(1, 1000),",
		"Rating:      float32(f.Float64(1, 1000)),",
		"Published:   f.Bool(),",
		"PublishedAt: f.Past(),",
		"// UserID: link a user with factory.For(&user,",
		"// Status: Status",
	} {
		if !strings.Contains(generated, want) {
			t.Errorf("missing %q in\n%s", want, generated)
		}
	}
	for _, unwanted := range []string{"ID", "CreatedAt", "UpdatedAt", "DeletedAt", "Author", "Tags", "secret"} {
		if strings.Contains(generated, "\t\t"+unwanted+":") || strings.Contains(generated, "// "+unwanted+":") {
			t.Errorf("the scaffold fills %s:\n%s", unwanted, generated)
		}
	}
	if strings.Contains(generated, "DO NOT EDIT") {
		t.Error("a scaffolded file says DO NOT EDIT; it is the project's to change")
	}

	edited := []byte(generated + "\n// the project's own change\n")
	if err := os.WriteFile(filepath.FromSlash("internal/factories/post.go"), edited, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := factoryCmd.RunE(factoryCmd, []string{"Post"}); err == nil || !strings.Contains(err.Error(), "never overwritten") {
		t.Fatalf("a second run = %v, want a refusal", err)
	}
	if got := readGeneratedFile(t, "internal/factories/post.go"); got != string(edited) {
		t.Fatal("a second run changed the project's file")
	}
	for _, bad := range []string{"not a model", "post", "Missing"} {
		if err := factoryCmd.RunE(factoryCmd, []string{bad}); err == nil {
			t.Errorf("gen factory %q was accepted", bad)
		}
	}
}
