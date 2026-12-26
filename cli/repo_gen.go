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
)

//go:embed repo.txt
var repoStub string

// RepoGenerator scaffolds a repository for one model, once: the file is the
// project's afterwards, so an existing one is never overwritten.
//
// It goes into a package of its own below the repos directory —
// internal/repos/post/ for Post — unless dir names another package or flat
// asks for the repos package itself. Repositories in one package recompile
// together, with every package that imports them, after an edit to any one
// of them; FeatureShark's 240 in one package took 35–56 s a rebuild.
type RepoGenerator struct {
	model string
	dir   string
	flat  bool
}

func NewRepoGenerator(model, dir string) *RepoGenerator {
	return &RepoGenerator{model: strings.TrimSpace(model), dir: dir}
}

// Flat writes into the repos package itself, as projects generated before
// a package per resource was the default do.
func (g *RepoGenerator) Flat() *RepoGenerator {
	g.flat = true
	return g
}

// resourcePackage is the package a model's repository goes in: the model's
// name in lowercase letters and digits — blogpost for BlogPost — or its
// plural where that name is a Go keyword.
func resourcePackage(typeName string) string {
	name := strings.ToLower(typeName)
	if token.Lookup(name).IsKeyword() {
		name += "s"
	}
	return name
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
	if g.flat && strings.TrimSpace(g.dir) != "" {
		return errors.New("repo: --flat writes into the repos package itself and --dir into a package below it; give one")
	}
	sub := g.dir
	if sub == "" && !g.flat {
		sub = resourcePackage(typeName)
	}
	dir, packageName, err := packageDirectory(repoBase(), sub)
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
	storage := newGeneratedFiles()
	if err := ensurePackageDir(storage, dir); err != nil {
		return err
	}
	return storage.Write(file, formatted)
}

var repoCmd = &cobra.Command{
	Use:   "repo <Model>",
	Short: "Scaffold a repository for a model, once",
	Long: "Scaffold a repository for a model into a package of its own below the repos directory —\n" +
		"internal/repos/post/post_repo.go, package post, for Post: a few named queries over orm.Model,\n" +
		"whose connection or transaction comes from each call's context. --flat writes into the repos\n" +
		"package itself, as earlier projects have it; --dir names the package. The file is written once\n" +
		"and is yours afterwards; an existing one is never overwritten.",
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		dir, _ := cmd.Flags().GetString("dir")
		generator := NewRepoGenerator(args[0], dir)
		if flat, _ := cmd.Flags().GetBool("flat"); flat {
			generator.Flat()
		}
		if err := generator.Generate(); err != nil {
			return err
		}
		fmt.Println("Repository generated successfully.")
		return nil
	},
}

func init() {
	repoCmd.Flags().String("dir", "", "write into this package below the repos directory, such as billing (default: the model's name, post for Post)")
	repoCmd.Flags().Bool("flat", false, "write into the repos package itself rather than a package per resource")
}
