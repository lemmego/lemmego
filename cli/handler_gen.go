package cli

import (
	_ "embed"
	"fmt"

	"github.com/charmbracelet/huh"

	"lemmego.org/fsys"

	"github.com/spf13/cobra"
)

//go:embed handler.txt
var handlerStub string

type HandlerField struct {
	Name string
}

type HandlerConfig struct {
	Name string
	Dir  string
}

type HandlerGenerator struct {
	name string
	dir  string
}

func NewHandlerGenerator(mc *HandlerConfig) *HandlerGenerator {
	return &HandlerGenerator{name: mc.Name, dir: mc.Dir}
}

func (hg *HandlerGenerator) GetPackagePath() string {
	return Paths().HandlerPath
}

func (hg *HandlerGenerator) GetStub() string {
	return handlerStub
}

func (hg *HandlerGenerator) Generate(appendable ...[]byte) error {
	fs := fsys.NewLocalStorage("")
	dir, packageName, err := packageDirectory(hg.GetPackagePath(), hg.dir)
	if err != nil {
		return err
	}

	tmplData := map[string]interface{}{
		"PackageName": packageName,
		"Name":        hg.name,
	}

	// Always present, because every stub ends with {{.Appendable}} and a key
	// that is absent renders as the literal "<no value>" into generated source.
	tmplData["Appendable"] = ""
	if len(appendable) > 0 {
		tmplData["Appendable"] = string(appendable[0])
	}

	output, err := ParseTemplate(tmplData, hg.GetStub(), CommonFuncs)

	if err != nil {
		return err
	}

	if err := ensurePackageDir(fs, dir); err != nil {
		return err
	}

	err = fs.Write(dir+"/"+hg.name+"_handlers.go", []byte(output))

	if err != nil {
		return err
	}

	return nil
}

func (hg *HandlerGenerator) Command() *cobra.Command {
	return handlerCmd
}

var handlerCmd = &cobra.Command{
	Use:     "handler",
	Aliases: []string{"handlers", "h"},
	Short:   "Generate a handler set",
	Long:    `Generate a handler set`,
	Run: func(cmd *cobra.Command, args []string) {
		var handlerName string

		if !shouldRunInteractively && len(args) == 0 {
			fmt.Println("Please provide a handler name")
			return
		}

		if shouldRunInteractively && len(args) == 0 {
			form := huh.NewForm(
				huh.NewGroup(
					huh.NewInput().
						Title("Enter the resource name in snake_case").
						Value(&handlerName).
						Validate(SnakeCase),
				),
			)

			err := form.Run()

			if err != nil {
				fmt.Println(err)
				return
			}
		} else {
			handlerName = args[0]
		}

		dir, _ := cmd.Flags().GetString("dir")
		mg := NewHandlerGenerator(&HandlerConfig{Name: handlerName, Dir: dir})
		err := mg.Generate()
		if err != nil {
			fmt.Println(err)
			return
		}
		fmt.Println("Handler generated successfully.")
	},
}

func init() {
	handlerCmd.Flags().String("dir", "", "write into a package below the configured handler directory, such as admin/posts")
}
