package cli

import (
	_ "embed"
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	"lemmego.org/fsys"
)

//go:embed invoke_handler.txt
var invokeHandlerStub string

type InvokeHandlerConfig struct {
	Name string
	Dir  string
}

type InvokeHandlerGenerator struct {
	name string
	dir  string
}

func NewInvokeHandlerGenerator(config *InvokeHandlerConfig) *InvokeHandlerGenerator {
	return &InvokeHandlerGenerator{name: config.Name, dir: config.Dir}
}

func (g *InvokeHandlerGenerator) GetPackagePath() string {
	return Paths().HandlerPath
}

func (g *InvokeHandlerGenerator) Generate() error {
	fs := fsys.NewLocalStorage("")
	dir, packageName, err := packageDirectory(g.GetPackagePath(), g.dir)
	if err != nil {
		return err
	}
	output, err := ParseTemplate(map[string]interface{}{
		"PackageName": packageName,
		"Name":        g.name,
	}, invokeHandlerStub, CommonFuncs)
	if err != nil {
		return err
	}
	if err := ensurePackageDir(fs, dir); err != nil {
		return err
	}
	return fs.Write(dir+"/"+g.name+"_handler.go", []byte(output))
}

func (g *InvokeHandlerGenerator) Command() *cobra.Command {
	return invokeHandlerCmd
}

var invokeHandlerCmd = &cobra.Command{
	Use:   "invoke <name>",
	Short: "Generate one non-resourceful handler",
	Long:  "Generate a handler with a single InvokeHandler method. Use a snake_case name such as post_export.",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		name := strings.TrimSpace(args[0])
		if err := SnakeCase(name); err != nil {
			return fmt.Errorf("name must be snake_case: %w", err)
		}
		dir, _ := cmd.Flags().GetString("dir")
		if err := NewInvokeHandlerGenerator(&InvokeHandlerConfig{Name: name, Dir: dir}).Generate(); err != nil {
			return err
		}
		fmt.Println("Invokable handler generated successfully.")
		return nil
	},
}

func init() {
	invokeHandlerCmd.Flags().String("dir", "", "write into a package below the configured handler directory, such as admin/posts")
}
