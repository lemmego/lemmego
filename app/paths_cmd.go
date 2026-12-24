package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/spf13/cobra"
	"lemmego.org/config"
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
	DTOPath        string `json:"dto_path"`
	MiddlewarePath string `json:"middleware_path"`
	MigrationPath  string `json:"migration_path"`
	ModelPath      string `json:"model_path"`
	RoutePath      string `json:"route_path"`
	AIAgentPath    string `json:"ai_agent_path"`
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
			encoded, err := json.Marshal(a.Config().Paths)
			if err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), string(encoded))
			return nil
		},
	}
}

// ServerChecker is a resolved configuration that can ask the servers it names
// whether they are what it says. config:check calls it once the configuration
// itself is valid: *db.Config asks a MySQL-family server whether it is MySQL
// or MariaDB, which DB_DRIVER must name.
//
// A problem is an error, config.Problems keyed on the variable that fixes
// it, and fails the check; a server that could not be asked is a warning,
// printed and not failed, since config:check runs where the database may not
// be reachable.
type ServerChecker interface {
	CheckServers(ctx context.Context) (warnings []string, err error)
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
			resolved := Configs(a)
			var problems config.Problems
			for _, cfg := range resolved {
				checker, ok := cfg.(ServerChecker)
				if !ok {
					continue
				}
				warnings, err := checker.CheckServers(cmd.Context())
				for _, warning := range warnings {
					fmt.Fprintf(cmd.ErrOrStderr(), "warning: %s\n", warning)
				}
				if err != nil {
					problems = append(problems, config.AsProblems(err, "")...)
				}
			}
			if len(problems) > 0 {
				fmt.Fprint(cmd.ErrOrStderr(), problems.Report())
				return errConfigCheckFailed
			}
			fmt.Fprintf(cmd.OutOrStdout(), "The configuration is valid: %d configurations resolved.\n", len(resolved))
			return nil
		},
	}
}
