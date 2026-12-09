package cli

import (
	_ "embed"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/iancoleman/strcase"
	"github.com/spf13/cobra"
	"lemmego.org/fsys"
)

//go:embed command.txt
var commandStub string

type AppCommandGenerator struct {
	name string
	dir  string
}

func NewCommandGenerator(name, dir string) *AppCommandGenerator {
	return &AppCommandGenerator{name: strings.TrimSpace(name), dir: dir}
}

func (g *AppCommandGenerator) Generate() error {
	if err := SnakeCase(g.name); err != nil {
		return fmt.Errorf("command name: %w", err)
	}
	dir, packageName, err := packageDirectory(Paths().CommandPath, g.dir)
	if err != nil {
		return err
	}
	commandName := strcase.ToCamel(g.name)
	output, err := ParseTemplate(map[string]interface{}{
		"PackageName": packageName,
		"CommandName": commandName,
		"TypeName":    commandName,
		"Name":        strings.ReplaceAll(g.name, "_", " "),
		"Use":         strings.ReplaceAll(g.name, "_", "-"),
	}, commandStub, CommonFuncs)
	if err != nil {
		return err
	}
	storage := fsys.NewLocalStorage("")
	if err := ensurePackageDir(storage, dir); err != nil {
		return err
	}
	return storage.Write(filepath.Join(dir, g.name+".go"), []byte(output))
}

var commandCmd = &cobra.Command{
	Use:   "command <snake_case_name>",
	Short: "Generate a Cobra application command",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		dir, _ := cmd.Flags().GetString("dir")
		if err := NewCommandGenerator(args[0], dir).Generate(); err != nil {
			return err
		}
		fmt.Println("Command generated successfully. Register it in bootstrap.LoadCommands().")
		return nil
	},
}

func init() {
	commandCmd.Flags().String("dir", "", "write into a package below the configured command directory, such as admin")
}
