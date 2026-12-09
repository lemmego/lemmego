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

//go:embed service.txt
var serviceStub string

type ServiceGenerator struct {
	name string
	dir  string
}

func NewServiceGenerator(name, dir string) *ServiceGenerator {
	return &ServiceGenerator{name: strings.TrimSpace(name), dir: dir}
}

func (g *ServiceGenerator) Generate() error {
	if err := SnakeCase(g.name); err != nil {
		return fmt.Errorf("service name: %w", err)
	}
	dir, packageName, err := packageDirectory(Paths().ServicePath, g.dir)
	if err != nil {
		return err
	}
	typeName := strcase.ToCamel(g.name) + "Service"
	output, err := ParseTemplate(map[string]interface{}{
		"PackageName": packageName,
		"TypeName":    typeName,
		"Name":        strings.ReplaceAll(g.name, "_", " "),
	}, serviceStub, CommonFuncs)
	if err != nil {
		return err
	}
	storage := fsys.NewLocalStorage("")
	if err := ensurePackageDir(storage, dir); err != nil {
		return err
	}
	return storage.Write(filepath.Join(dir, g.name+"_service.go"), []byte(output))
}

var serviceCmd = &cobra.Command{
	Use:   "service <snake_case_name>",
	Short: "Generate an application service",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		dir, _ := cmd.Flags().GetString("dir")
		if err := NewServiceGenerator(args[0], dir).Generate(); err != nil {
			return err
		}
		fmt.Println("Service generated successfully.")
		return nil
	},
}

func init() {
	serviceCmd.Flags().String("dir", "", "write into a package below the configured service directory, such as billing/reports")
}
