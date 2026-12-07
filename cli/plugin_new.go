package cli

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	lemmegoplugin "lemmego.org/plugin"
)

var pluginNew = &cobra.Command{
	Use: "new <slug>", Short: "Scaffold a plugin module in this Lemmego project",
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		if !isLemmegoProject() {
			return errors.New("this does not appear to be a Lemmego project directory")
		}
		m := PluginManifest{Schema: lemmegoplugin.ManifestSchemaVersion, ID: args[0]}
		m.Name, _ = cmd.Flags().GetString("name")
		m.Developer, _ = cmd.Flags().GetString("developer")
		m.DeveloperEmail, _ = cmd.Flags().GetString("email")
		m.GoModule, _ = cmd.Flags().GetString("module")
		m.MinFrameworkVersion, _ = cmd.Flags().GetString("min-framework")
		m.Description, _ = cmd.Flags().GetString("description")
		m.Kind, _ = cmd.Flags().GetString("kind")
		m.Capabilities, _ = cmd.Flags().GetStringSlice("capability")
		m.Requires, _ = cmd.Flags().GetStringSlice("requires")
		alternativeGroups, _ := cmd.Flags().GetStringArray("requires-any")
		for _, group := range alternativeGroups {
			m.RequiresAny = append(m.RequiresAny, strings.Split(group, ","))
		}
		m.OptionalRequires, _ = cmd.Flags().GetStringSlice("optional-requires")
		m.After, _ = cmd.Flags().GetStringSlice("after")
		nameDefault := strings.ReplaceAll(args[0], "-", " ")
		if m.Name == "" {
			m.Name = nameDefault
		}
		askName := !cmd.Flags().Changed("name")
		reader := bufio.NewReader(cmd.InOrStdin())
		for _, field := range []struct {
			label        string
			value        *string
			defaultValue string
			ask          bool
		}{
			{"Plugin name", &m.Name, nameDefault, askName},
			{"Developer name", &m.Developer, "", false}, {"Developer email", &m.DeveloperEmail, "", false},
			{"Go module path", &m.GoModule, "", false}, {"Minimum Lemmego version (for example v0.2.8 when using alternative capabilities)", &m.MinFrameworkVersion, "", false},
		} {
			if !field.ask && strings.TrimSpace(*field.value) != "" {
				continue
			}
			if field.defaultValue != "" {
				fmt.Fprintf(cmd.OutOrStdout(), "%s [%s]: ", field.label, field.defaultValue)
			} else {
				fmt.Fprintf(cmd.OutOrStdout(), "%s: ", field.label)
			}
			value, err := reader.ReadString('\n')
			if err != nil && len(value) == 0 {
				return err
			}
			value = strings.TrimSpace(value)
			if value == "" {
				value = field.defaultValue
			}
			*field.value = value
		}
		for _, field := range []struct {
			label string
			flag  string
			value *[]string
		}{
			{"Capabilities this plugin provides (comma-separated)", "capability", &m.Capabilities},
			{"Required host capabilities (comma-separated; for example persistence:orm)", "requires", &m.Requires},
			{"Optional host capabilities (comma-separated)", "optional-requires", &m.OptionalRequires},
			{"Plugin IDs that must load first (comma-separated)", "after", &m.After},
		} {
			if cmd.Flags().Changed(field.flag) {
				continue
			}
			values, err := promptPluginList(cmd, reader, field.label)
			if err != nil {
				return err
			}
			*field.value = values
		}
		if !cmd.Flags().Changed("requires-any") {
			groups, err := promptCapabilityAlternatives(cmd, reader)
			if err != nil {
				return err
			}
			m.RequiresAny = groups
		}
		if len(m.RequiresAny) == 0 {
			m.Schema = 1
		}
		if err := validatePluginManifest(m); err != nil {
			return err
		}
		pluginsDir := "plugins"
		if err := os.MkdirAll(pluginsDir, 0o755); err != nil {
			return err
		}
		dir := filepath.Join(pluginsDir, args[0])
		if _, err := os.Stat(dir); err == nil {
			return fmt.Errorf("plugin directory %s already exists", dir)
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		temporary, err := os.MkdirTemp(pluginsDir, "."+args[0]+"-*")
		if err != nil {
			return err
		}
		defer os.RemoveAll(temporary)
		data, err := json.MarshalIndent(m, "", "  ")
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(temporary, pluginManifestName), append(data, '\n'), 0o644); err != nil {
			return err
		}
		goMod := fmt.Sprintf("module %s\n\ngo 1.27\n\nrequire lemmego.org %s\n", m.GoModule, m.MinFrameworkVersion)
		if err := os.WriteFile(filepath.Join(temporary, "go.mod"), []byte(goMod), 0o644); err != nil {
			return err
		}
		pkg := strings.ReplaceAll(args[0], "-", "")
		provider := integrationProviderSource(pkg, m.Name)
		if m.EffectiveKind() == lemmegoplugin.KindFeatureModule {
			provider = featureModuleProviderSource(pkg, strings.ReplaceAll(args[0], "-", "_"), m.Name, m.Description)
		}
		if err := os.WriteFile(filepath.Join(temporary, "provider.go"), []byte(provider), 0o644); err != nil {
			return err
		}
		readme := fmt.Sprintf("# %s\n\nA Lemmego plugin module. See https://lemmego.org/docs/core-concepts/plugins/ for development and compatibility guidance.\n", m.Name)
		if err := os.WriteFile(filepath.Join(temporary, "README.md"), []byte(readme), 0o644); err != nil {
			return err
		}
		if err := os.Rename(temporary, dir); err != nil {
			return fmt.Errorf("finalizing plugin directory: %w", err)
		}
		fmt.Fprintf(cmd.OutOrStdout(), "Created %s. See https://lemmego.org/docs/core-concepts/plugins/\n", dir)
		return nil
	},
}

func promptCapabilityAlternatives(cmd *cobra.Command, reader *bufio.Reader) ([][]string, error) {
	var groups [][]string
	for {
		fmt.Fprint(cmd.OutOrStdout(), "Alternative host capability group (comma-separated; blank when done): ")
		line, err := reader.ReadString('\n')
		if err != nil && len(line) == 0 {
			if errors.Is(err, io.EOF) {
				return groups, nil
			}
			return nil, err
		}
		line = strings.TrimSpace(line)
		if line == "" {
			return groups, nil
		}
		values := strings.Split(line, ",")
		for index := range values {
			values[index] = strings.TrimSpace(values[index])
		}
		groups = append(groups, values)
		if err != nil {
			return groups, nil
		}
	}
}

func integrationProviderSource(pkg, name string) string {
	return fmt.Sprintf("package %s\n\nimport \"lemmego.org/app\"\n\n// Provider contributes %s to a Lemmego application.\ntype Provider struct{}\n\nfunc New() app.Provider { return &Provider{} }\n\nfunc (*Provider) Provide(*app.ProviderContext) error { return nil }\n", pkg, name)
}

func featureModuleProviderSource(pkg, moduleName, name, description string) string {
	return fmt.Sprintf("package %s\n\nimport (\n\t\"lemmego.org/app\"\n\t\"lemmego.org/modules\"\n\t\"lemmego.org/modules/host\"\n)\n\n// Provider contributes the %s tenant feature.\ntype Provider struct{}\n\nvar _ host.Plugin = (*Provider)(nil)\n\nfunc New() host.Plugin { return &Provider{} }\n\nfunc (*Provider) Provide(*app.ProviderContext) error { return nil }\n\nfunc (*Provider) Module() modules.Module {\n\treturn modules.Module{Name: %q, Title: %q, Description: %q}\n}\n", pkg, name, moduleName, name, description)
}

func promptPluginList(cmd *cobra.Command, reader *bufio.Reader, label string) ([]string, error) {
	fmt.Fprintf(cmd.OutOrStdout(), "%s: ", label)
	line, err := reader.ReadString('\n')
	if err != nil && len(line) == 0 {
		return nil, err
	}
	values := strings.Split(line, ",")
	result := make([]string, 0, len(values))
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			result = append(result, value)
		}
	}
	return result, nil
}
