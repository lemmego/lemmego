package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os/exec"
	"strings"

	"github.com/spf13/cobra"
)

var pluginAdd = &cobra.Command{Use: "add <module>@<version>", Short: "Add a versioned plugin Go module", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
	if !isLemmegoProject() {
		return errors.New("this does not appear to be a Lemmego project directory")
	}
	if err := requireLinkedPluginHook(); err != nil {
		return err
	}
	marketplace, _ := cmd.Flags().GetString("marketplace")
	marketplaceURL, err := validateMarketplaceURL(marketplace)
	if err != nil {
		return err
	}
	module, version, ok := strings.Cut(args[0], "@")
	if !ok || module == "" || version == "" {
		return errors.New("plugin module must include a version, for example github.com/acme/plugin@v1.2.3")
	}
	if err = resolveApprovedMarketplaceRelease(cmd.Context(), marketplaceURL, module, version); err != nil {
		return err
	}
	downloadCommand, err := runGoWithMarketplaceProxy(false, marketplaceURL, "mod", "download", "-json", module+"@"+version)
	if err != nil {
		return err
	}
	output, err := downloadCommand.Output()
	if err != nil {
		return fmt.Errorf("downloading plugin module metadata: %w", err)
	}
	var downloaded downloadedModule
	if err = json.Unmarshal(output, &downloaded); err != nil {
		return fmt.Errorf("reading downloaded plugin module metadata: %w", err)
	}
	if downloaded.Error != "" {
		return fmt.Errorf("downloading plugin module metadata: %s", downloaded.Error)
	}
	if downloaded.Dir == "" {
		return errors.New("Go did not report a source directory for the plugin module")
	}
	if downloaded.Version != version {
		return fmt.Errorf("Go resolved plugin version %q instead of requested version %q", downloaded.Version, version)
	}
	manifest, err := readPluginManifest(downloaded.Dir)
	if err != nil {
		return err
	}
	if err = validatePluginManifest(manifest); err != nil {
		return err
	}
	if err = checkFrameworkCompatibility(manifest); err != nil {
		return err
	}
	actualModule, err := readGoModulePath(downloaded.Dir)
	if err != nil {
		return err
	}
	if err = manifest.ValidateModule(actualModule); err != nil {
		return err
	}
	if actualModule != module {
		return fmt.Errorf("requested module %q does not match plugin go.mod module %q", module, actualModule)
	}
	set, err := readPluginSet()
	if err != nil {
		return err
	}
	if existing, found := set[manifest.ID]; found && existing != module {
		return fmt.Errorf("plugin id %q is already registered to module %q", manifest.ID, existing)
	}
	links, err := readPluginLinks()
	if err != nil {
		return err
	}
	if _, linked := links[manifest.ID]; linked {
		return fmt.Errorf("plugin %q has a local link; unlink it before changing its installed version", manifest.ID)
	}
	moduleState, err := captureGoModuleFiles()
	if err != nil {
		return err
	}
	originalSet := clonePluginSet(set)
	installCommand, err := runGoWithMarketplaceProxy(false, marketplaceURL, "get", module+"@"+version)
	if err != nil {
		return err
	}
	if err = installCommand.Run(); err != nil {
		return errors.Join(fmt.Errorf("adding plugin and its Go dependencies: %w", err), moduleState.Restore())
	}
	set[manifest.ID] = module
	if err = writePluginSet(set); err != nil {
		return errors.Join(err, moduleState.Restore())
	}
	if err = syncLinkedPlugins(); err != nil {
		return errors.Join(err, restorePluginInstall(moduleState, originalSet))
	}
	fmt.Fprintf(cmd.OutOrStdout(), "Added %s at %s.\n", manifest.ID, version)
	return nil
}}

func init() {
	pluginAdd.Flags().String("marketplace", "https://marketplace.lemmego.org", "Marketplace module proxy base URL")
}

func runGoWithMarketplaceProxy(useWorkspace bool, marketplace *url.URL, args ...string) (*exec.Cmd, error) {
	command := runGo(useWorkspace, args...)
	current := environmentValue(command.Env, "GOPROXY")
	if current == "off" {
		return nil, errors.New("GOPROXY=off prevents plugin module resolution")
	}
	if current == "" {
		current = "https://proxy.golang.org,direct"
	}
	proxy := endpoint(marketplace, "/proxy") + "," + current
	command.Env = replaceEnvironmentValue(command.Env, "GOPROXY", proxy)
	return command, nil
}

func resolveApprovedMarketplaceRelease(ctx context.Context, marketplace *url.URL, module, version string) error {
	endpointURL, err := url.Parse(endpoint(marketplace, "/api/marketplace/plugin-releases/resolve"))
	if err != nil {
		return err
	}
	query := endpointURL.Query()
	query.Set("module", module)
	query.Set("version", version)
	endpointURL.RawQuery = query.Encode()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpointURL.String(), nil)
	if err != nil {
		return err
	}
	response, err := marketplaceHTTPClient.Do(request)
	if err != nil {
		return fmt.Errorf("checking plugin release approval: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusNotFound {
		return fmt.Errorf("plugin release %s@%s is not approved and published on %s", module, version, marketplace.Host)
	}
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("checking plugin release approval: marketplace returned HTTP %d", response.StatusCode)
	}
	var result struct {
		Release struct {
			Module  string `json:"module"`
			Version string `json:"version"`
		} `json:"release"`
	}
	if err = json.NewDecoder(io.LimitReader(response.Body, 64<<10)).Decode(&result); err != nil {
		return fmt.Errorf("reading marketplace release approval: %w", err)
	}
	if result.Release.Module != module || result.Release.Version != version {
		return errors.New("marketplace resolved a different plugin module or version")
	}
	return nil
}

func environmentValue(values []string, key string) string {
	prefix := key + "="
	for _, value := range values {
		if strings.HasPrefix(value, prefix) {
			return strings.TrimPrefix(value, prefix)
		}
	}
	return ""
}

func replaceEnvironmentValue(values []string, key, value string) []string {
	prefix := key + "="
	updated := make([]string, 0, len(values)+1)
	for _, item := range values {
		if !strings.HasPrefix(item, prefix) {
			updated = append(updated, item)
		}
	}
	return append(updated, prefix+value)
}

var pluginRemove = &cobra.Command{Use: "remove <plugin-id>", Short: "Remove an installed plugin", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
	if !isLemmegoProject() {
		return errors.New("this does not appear to be a Lemmego project directory")
	}
	set, err := readPluginSet()
	if err != nil {
		return err
	}
	module, ok := set[args[0]]
	if !ok {
		return fmt.Errorf("plugin %q is not installed", args[0])
	}
	links, err := readPluginLinks()
	if err != nil {
		return err
	}
	if _, linked := links[args[0]]; linked {
		return fmt.Errorf("plugin %q has a local override; unlink it before removing the plugin", args[0])
	}
	moduleState, err := captureGoModuleFiles()
	if err != nil {
		return err
	}
	originalSet := clonePluginSet(set)
	delete(set, args[0])
	if err = runGo(false, "mod", "edit", "-droprequire", module).Run(); err != nil {
		return errors.Join(fmt.Errorf("removing plugin module requirement: %w", err), moduleState.Restore())
	}
	if err = writePluginSet(set); err != nil {
		return errors.Join(err, restorePluginInstall(moduleState, originalSet))
	}
	if err = syncLinkedPlugins(); err != nil {
		return errors.Join(err, restorePluginInstall(moduleState, originalSet))
	}
	return nil
}}

func restorePluginInstall(moduleState goModuleFiles, pluginSet map[string]string) error {
	return errors.Join(moduleState.Restore(), writePluginSet(pluginSet), syncLinkedPlugins())
}
