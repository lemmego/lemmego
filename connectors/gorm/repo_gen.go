package gormconnector

import (
	_ "embed"
	"fmt"
	"strings"

	"github.com/charmbracelet/huh"
	"github.com/spf13/cobra"
	"lemmego.org/api/app"
	"lemmego.org/cli"
	"lemmego.org/fsys"
)

//go:embed repo.txt
var repoStub string

type RepoConfig struct {
	Name string
}

type RepoGenerator struct {
	name string
}

func NewRepoGenerator(rc *RepoConfig) *RepoGenerator {
	return &RepoGenerator{rc.Name}
}

func (rg *RepoGenerator) GetPackagePath() string {
	return "internal/repos"
}

func (rg *RepoGenerator) GetStub() string {
	return repoStub
}

func (rg *RepoGenerator) render(moduleName string, appendable ...[]byte) (string, error) {
	parts := strings.Split(rg.GetPackagePath(), "/")
	packageName := rg.GetPackagePath()

	if len(parts) > 0 {
		packageName = parts[len(parts)-1]
	}

	tmplData := map[string]interface{}{
		"PackageName": packageName,
		"Name":        rg.name,
		"ModuleName":  moduleName,
		"Appendable":  "",
	}

	if len(appendable) > 0 {
		tmplData["Appendable"] = string(appendable[0])
	}

	return cli.ParseTemplate(tmplData, rg.GetStub(), cli.CommonFuncs)
}

func (rg *RepoGenerator) Generate(appendable ...[]byte) error {
	fs := fsys.NewLocalStorage("")
	modName, err := cli.GetModuleName()
	if err != nil {
		return err
	}

	output, err := rg.render(modName, appendable...)
	if err != nil {
		return err
	}

	fileName := rg.GetPackagePath() + "/" + rg.name + "_repo.go"
	if exists, _ := fs.Exists(rg.GetPackagePath()); exists {
		return fs.Write(fileName, []byte(output))
	}

	fs.CreateDirectory(rg.GetPackagePath())
	return fs.Write(fileName, []byte(output))
}

var genGormRepoCmd = func(a app.App) *cobra.Command {
	return &cobra.Command{
		Use:     "gorm:repo",
		Aliases: []string{"gorm:r"},
		Short:   "Generate a GORM repository",
		Long:    `Generate a repository with embedded GPA repository and custom methods`,
		Run: func(cmd *cobra.Command, args []string) {
			shouldRunInteractively, _ := cmd.PersistentFlags().GetBool("interactive")
			var repoName string

			if !shouldRunInteractively && len(args) == 0 {
				fmt.Println("Please provide a repository name")
				return
			}

			if shouldRunInteractively && len(args) == 0 {
				form := huh.NewForm(
					huh.NewGroup(
						huh.NewInput().
							Title("Enter the repository name in snake_case (e.g. 'user' for UserRepository)").
							Value(&repoName).
							Validate(cli.SnakeCase),
					),
				)

				if err := form.Run(); err != nil {
					fmt.Println(err)
					return
				}
			} else {
				repoName = args[0]
			}

			rg := NewRepoGenerator(&RepoConfig{Name: repoName})
			if err := rg.Generate(); err != nil {
				fmt.Println(err)
				return
			}
			fmt.Println("Repository generated successfully.")
		},
	}
}
