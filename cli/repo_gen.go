package cli

import (
	_ "embed"
	"errors"
	"fmt"
	"go/format"
	"go/token"
	"os"
	"path/filepath"
	"strings"

	"github.com/iancoleman/strcase"
	"github.com/spf13/cobra"
	"lemmego.org/fsys"
)

//go:embed repo.txt
var repoStub string

// RepoGenerator scaffolds a repository for one model, once: the file is the
// project's afterwards, so an existing one is never overwritten.
type RepoGenerator struct {
	model string
	dir   string
}

func NewRepoGenerator(model, dir string) *RepoGenerator {
	return &RepoGenerator{model: strings.TrimSpace(model), dir: dir}
}

// repoBase is where repositories go: a repos package beside the models.
func repoBase() string {
	return filepath.Join(filepath.Dir(filepath.Clean(Paths().ModelPath)), "repos")
}

func (g *RepoGenerator) Generate() error {
	typeName := strcase.ToCamel(g.model)
	if !token.IsIdentifier(g.model) || !token.IsIdentifier(typeName) || !token.IsExported(typeName) {
		return fmt.Errorf("repo: %q is not a model name; give the model's type, such as Post", g.model)
	}
	dir, packageName, err := packageDirectory(repoBase(), g.dir)
	if err != nil {
		return err
	}
	modelImportPath, modelPackage, err := modelImport()
	if err != nil {
		return err
	}
	file := filepath.Join(dir, strcase.ToSnake(typeName)+"_repo.go")
	if _, err := os.Stat(file); err == nil {
		return fmt.Errorf("repo: %s already exists; a scaffolded repository is yours to change, so it is never overwritten", file)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	variable := strcase.ToLowerCamel(typeName)
	if token.Lookup(variable).IsKeyword() || variable == modelPackage || variable == "orm" || variable == "ctx" || variable == "r" {
		variable = "row"
	}
	output, err := ParseTemplate(map[string]any{
		"PackageName":  packageName,
		"Type":         typeName,
		"ModelImport":  modelImportPath,
		"ModelPackage": modelPackage,
		"Readable":     strcase.ToDelimited(typeName, ' '),
		"Var":          variable,
	}, repoStub, CommonFuncs)
	if err != nil {
		return err
	}
	formatted, err := format.Source([]byte(output))
	if err != nil {
		return fmt.Errorf("repo: the scaffold did not format: %w", err)
	}
	storage := fsys.NewLocalStorage("")
	if err := ensurePackageDir(storage, dir); err != nil {
		return err
	}
	return storage.Write(file, formatted)
}

var repoCmd = &cobra.Command{
	Use:   "repo <Model>",
	Short: "Scaffold a repository for a model, once",
	Long: "Scaffold a repository for a model into a repos package beside the models: a few named\n" +
		"queries over orm.Model, whose connection or transaction comes from each call's context.\n" +
		"The file is written once and is yours afterwards; an existing one is never overwritten.",
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		dir, _ := cmd.Flags().GetString("dir")
		if err := NewRepoGenerator(args[0], dir).Generate(); err != nil {
			return err
		}
		fmt.Println("Repository generated successfully.")
		return nil
	},
}

func init() {
	repoCmd.Flags().String("dir", "", "write into a package below the repos directory, such as billing")
}
