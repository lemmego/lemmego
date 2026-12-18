package app

import (
	"encoding/json"
	"errors"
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
// belongs. The CLI runs as its own binary and cannot read the project's
// configuration, which only this application can resolve — so it asks rather
// than guesses, and a project that moved its models to ./domain/models gets
// its next generated model there.
//
// A pre-boot command: it needs no provider, and a configuration with
// problems is reported as a warning rather than stopping it.
func pathsCommand(a App) *cobra.Command {
	return &cobra.Command{
		Use:    "config:paths",
		Short:  "Print the paths this project generates code into",
		Hidden: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			encoded, err := json.Marshal(a.AppConfig().Paths)
			if err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), string(encoded))
			return nil
		},
	}
}

// configCheckUse is config:check's name, which the pre-boot dispatcher
// recognises: it is the one command that reports problems itself.
const configCheckUse = "config:check"

// errConfigCheckFailed is config:check's failure, already reported.
var errConfigCheckFailed = errors.New("the configuration has problems")

// configCheckCommand resolves every configuration — the application's, its
// settings and each provider's — without starting anything, and fails when
// any setting needs fixing. Run it against each environment before deploying.
func configCheckCommand(a App) *cobra.Command {
	return &cobra.Command{
		Use:           configCheckUse,
		Short:         "Check the configuration without starting the application",
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			resolved := Configs(a)
			if impl, ok := a.(interface{ configure() error }); ok {
				if err := impl.configure(); err != nil {
					var problems config.Problems
					if !errors.As(err, &problems) {
						problems = config.AsProblems(err, "")
					}
					fmt.Fprint(cmd.ErrOrStderr(), problems.Report())
					return errConfigCheckFailed
				}
			}
			fmt.Fprintf(cmd.OutOrStdout(), "The configuration is valid: %d configurations resolved.\n", len(resolved))
			return nil
		},
	}
}
