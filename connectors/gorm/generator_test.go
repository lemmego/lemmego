package gormconnector

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGormGeneratorCommandsCreateFiles(t *testing.T) {
	root := t.TempDir()
	oldDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(oldDir) })
	if err := os.WriteFile("go.mod", []byte("module example.com/gorm-command\n\ngo 1.24\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	model := genGormModelCmd(nil)
	model.SetArgs([]string{"operator"})
	if err := model.Execute(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "internal", "models", "operator.go")); err != nil {
		t.Fatalf("model command did not create the model: %v", err)
	}

	repo := genGormRepoCmd(nil)
	repo.SetArgs([]string{"operator"})
	if err := repo.Execute(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "internal", "repos", "operator_repo.go")); err != nil {
		t.Fatalf("repository command did not create the repository: %v", err)
	}

	missingModel := genGormModelCmd(nil)
	if err := missingModel.Execute(); err != nil {
		t.Fatal(err)
	}
	missingRepo := genGormRepoCmd(nil)
	if err := missingRepo.Execute(); err != nil {
		t.Fatal(err)
	}
}

func TestModelGeneratorRender(t *testing.T) {
	model := NewModelGenerator(&ModelConfig{
		Name: "user_profile",
		Fields: []*ModelField{
			{Name: "created_at", Type: "time.Time", Required: true},
			{Name: "display_name", Type: "string"},
		},
	})

	output, err := model.render()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(output, "<no value>") {
		t.Fatal("generated model contains an unset template value")
	}
	if !strings.Contains(output, `import "time"`) {
		t.Fatal("generated model does not import time")
	}
	parseGeneratedGo(t, output)
}

func TestRepoGeneratorRender(t *testing.T) {
	repo := NewRepoGenerator(&RepoConfig{Name: "user_profile"})

	output, err := repo.render("example.com/project")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(output, "<no value>") {
		t.Fatal("generated repository contains an unset template value")
	}
	parseGeneratedGo(t, output)

	output, err = repo.render("example.com/project", []byte("// custom method"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output, "// custom method") {
		t.Fatal("generated repository omitted appendable content")
	}
	parseGeneratedGo(t, output)
}

func parseGeneratedGo(t *testing.T, source string) {
	t.Helper()
	if _, err := parser.ParseFile(token.NewFileSet(), "generated.go", source, parser.AllErrors); err != nil {
		t.Fatalf("generated Go is not valid syntax: %v\n%s", err, source)
	}
}
