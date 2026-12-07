package cli

import (
	"fmt"

	"github.com/spf13/cobra"
)

var pluginValidate = &cobra.Command{Use: "validate [directory]", Short: "Validate a plugin manifest", Args: cobra.MaximumNArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
	dir := "."
	if len(args) > 0 {
		dir = args[0]
	}
	m, err := readPluginManifest(dir)
	if err != nil {
		return err
	}
	if err = validatePluginManifest(m); err != nil {
		return err
	}
	module, err := readGoModulePath(dir)
	if err != nil {
		return err
	}
	if err = m.ValidateModule(module); err != nil {
		return err
	}
	if err = checkFrameworkCompatibility(m); err != nil {
		return err
	}
	fmt.Fprintf(cmd.OutOrStdout(), "Plugin %s (%s) manifest is valid.\n", m.ID, m.GoModule)
	return nil
}}
