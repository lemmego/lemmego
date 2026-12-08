package cli

import (
	_ "embed"
	"fmt"
	"path/filepath"
	"strings"

	"lemmego.org/fsys"

	"github.com/iancoleman/strcase"
	"github.com/spf13/cobra"
)

//go:embed ai_agent.txt
var aiAgentStub string

// AIAgentGenerator writes one code-defined agent to the configured agent path.
type AIAgentGenerator struct{ name string }

func NewAIAgentGenerator(name string) *AIAgentGenerator {
	return &AIAgentGenerator{name: strings.TrimSpace(name)}
}

func (g *AIAgentGenerator) GetPackagePath() string { return Paths().AIAgentPath }

func (g *AIAgentGenerator) GetStub() string { return aiAgentStub }

func (g *AIAgentGenerator) Generate() error {
	if err := SnakeCase(g.name); err != nil {
		return fmt.Errorf("AI agent name: %w", err)
	}
	packagePath := g.GetPackagePath()
	if strings.TrimSpace(packagePath) == "" {
		return fmt.Errorf("AI agent path is not configured")
	}
	parts := strings.Split(filepath.ToSlash(packagePath), "/")
	packageName := parts[len(parts)-1]
	if err := SnakeCase(packageName); err != nil {
		return fmt.Errorf("AI agent directory must end in a snake_case Go package name: %w", err)
	}
	output, err := ParseTemplate(map[string]interface{}{
		"PackageName": packageName,
		"Name":        g.name,
		"TypeName":    strcase.ToCamel(g.name) + "Agent",
	}, g.GetStub(), CommonFuncs)
	if err != nil {
		return err
	}
	storage := fsys.NewLocalStorage("")
	if err := ensurePackageDir(storage, packagePath); err != nil {
		return err
	}
	if err := storage.Write(filepath.Join(packagePath, g.name+"_agent.go"), []byte(output)); err != nil {
		return err
	}
	return nil
}

func (g *AIAgentGenerator) Command() *cobra.Command { return aiAgentCmd }

var aiAgentCmd = &cobra.Command{
	Use:   "ai-agent <snake_case_name>",
	Short: "Generate a code-defined AI agent",
	Args:  cobra.ExactArgs(1),
	RunE: func(_ *cobra.Command, args []string) error {
		return NewAIAgentGenerator(args[0]).Generate()
	},
}
