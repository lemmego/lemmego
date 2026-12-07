package cli

import "github.com/spf13/cobra"

var pluginCmd = &cobra.Command{Use: "plugin", Short: "Create and manage Lemmego plugins"}

func init() {
	pluginNew.Flags().String("name", "", "Display name")
	pluginNew.Flags().String("developer", "", "Developer name")
	pluginNew.Flags().String("email", "", "Developer email")
	pluginNew.Flags().String("module", "", "Go module path (for example github.com/acme/my-plugin)")
	pluginNew.Flags().String("min-framework", "", "Minimum Lemmego version, such as v0.2.3")
	pluginNew.Flags().String("description", "", "Short plugin description")
	pluginNew.Flags().String("kind", "integration", "Plugin kind: integration or feature-module")
	pluginNew.Flags().StringSlice("capability", nil, "Capability provided by this plugin (repeatable)")
	pluginNew.Flags().StringSlice("requires", nil, "Capability required by this plugin (repeatable)")
	pluginNew.Flags().StringArray("requires-any", nil, "Alternative capability group; repeat for each required group (for example persistence:orm,persistence:gorm)")
	pluginNew.Flags().StringSlice("optional-requires", nil, "Optional capability used when available (repeatable)")
	pluginNew.Flags().StringSlice("after", nil, "Plugin ID whose provider must run first (repeatable)")
	pluginCmd.AddCommand(pluginNew, pluginAdd, pluginRemove, pluginValidate, pluginLink, pluginUnlink, pluginSync, pluginPackage, pluginPublish)
}
