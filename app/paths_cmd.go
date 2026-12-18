package app

import (
	"encoding/json"
	"fmt"

	"github.com/spf13/cobra"
	"lemmego.org/config"
	"lemmego.org/utils"
)

// ProjectPaths is where generated code goes, as the application resolves it.
//
// The field names are the config keys, so the JSON this produces can be read
// without knowing anything about the struct.
type ProjectPaths struct {
	ConfigPath     string `json:"config_path"`
	CommandPath    string `json:"command_path"`
	HandlerPath    string `json:"handler_path"`
	InputPath      string `json:"input_path"`
	ServicePath    string `json:"service_path"`
	MiddlewarePath string `json:"middleware_path"`
	MigrationPath  string `json:"migration_path"`
	ModelPath      string `json:"model_path"`
	RoutePath      string `json:"route_path"`
	AIAgentPath    string `json:"ai_agent_path"`
}

// ResolvedPaths reports where an application with this configuration puts
// generated code. A nil configuration yields the conventional paths.
func ResolvedPaths(cfg config.Configuration) ProjectPaths {
	return ProjectPaths{
		ConfigPath:     utils.ConfigPath(cfg),
		CommandPath:    utils.CommandPath(cfg),
		HandlerPath:    utils.HandlerPath(cfg),
		InputPath:      utils.InputPath(cfg),
		ServicePath:    utils.ServicePath(cfg),
		MiddlewarePath: utils.MiddlewarePath(cfg),
		MigrationPath:  utils.MigrationPath(cfg),
		ModelPath:      utils.ModelPath(cfg),
		RoutePath:      utils.RoutePath(cfg),
		AIAgentPath:    utils.AIAgentPath(cfg),
	}
}

// pathsCommand prints the application's resolved paths as JSON.
//
// It exists so the CLI's generators can put a file where this project says it
// belongs. The CLI runs as its own binary and cannot read internal/configs,
// which is Go source only this application can execute — so it asks rather
// than guesses, and a project that moved its models to ./domain/models gets
// its next generated model there.
func pathsCommand(a App) *cobra.Command {
	return &cobra.Command{
		Use:    "config:paths",
		Short:  "Print the paths this project generates code into",
		Hidden: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			encoded, err := json.Marshal(ResolvedPaths(a.Config()))
			if err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), string(encoded))
			return nil
		},
	}
}
