package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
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
	source, _ := cmd.Flags().GetString("source")
	marketplace, _ := cmd.Flags().GetString("marketplace")
	var err error
	module, version, ok := strings.Cut(args[0], "@")
	if !ok || module == "" || version == "" {
		return errors.New("plugin module must include a version, for example github.com/acme/plugin@v1.2.3")
	}
	var marketplaceURL *url.URL
	var approved approvedMarketplaceRelease
	if source == "marketplace" {
		marketplaceURL, err = validateMarketplaceURL(marketplace)
		if err != nil {
			return err
		}
		approved, err = resolveApprovedMarketplaceReleaseArtifacts(cmd.Context(), marketplaceURL, module, version)
		if err != nil {
			return err
		}
	}
	downloadCommand, err := runGoForPluginSource(source, marketplaceURL, module, "mod", "download", "-json", module+"@"+version)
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
	if source == "marketplace" {
		if err = verifyMarketplaceModuleArtifacts(downloaded, approved); err != nil {
			return err
		}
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
	installCommand, err := runGoForPluginSource(source, marketplaceURL, module, "get", module+"@"+version)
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
	pluginAdd.Flags().String("source", "go", "Plugin source: go or marketplace")
	pluginAdd.Flags().String("marketplace", "https://marketplace.lemmego.org", "Marketplace base URL when --source=marketplace")
}

func runGoForPluginSource(source string, marketplace *url.URL, module string, args ...string) (*exec.Cmd, error) {
	switch source {
	case "go":
		return runGo(false, args...), nil
	case "marketplace":
		if marketplace == nil {
			return nil, errors.New("marketplace source requires a valid marketplace URL")
		}
		return runGoWithMarketplaceProxyForModule(false, marketplace, module, args...)
	default:
		return nil, errors.New("plugin source must be go or marketplace")
	}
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

func runGoWithMarketplaceProxyForModule(useWorkspace bool, marketplace *url.URL, module string, args ...string) (*exec.Cmd, error) {
	command, err := runGoWithMarketplaceProxy(useWorkspace, marketplace, args...)
	if err != nil {
		return nil, err
	}
	noSumDB := environmentValue(command.Env, "GONOSUMDB")
	if noSumDB == "" {
		noSumDB = environmentValue(command.Env, "GOPRIVATE")
	}
	if !containsCommaPattern(noSumDB, module) {
		if noSumDB != "" {
			noSumDB += ","
		}
		noSumDB += module
	}
	command.Env = replaceEnvironmentValue(command.Env, "GONOSUMDB", noSumDB)
	return command, nil
}

func containsCommaPattern(patterns, value string) bool {
	for _, pattern := range strings.Split(patterns, ",") {
		if strings.TrimSpace(pattern) == value {
			return true
		}
	}
	return false
}

type approvedMarketplaceRelease struct {
	Module    string
	Version   string
	ModSHA256 string
	ZipSHA256 string
}

func resolveApprovedMarketplaceRelease(ctx context.Context, marketplace *url.URL, module, version string) error {
	_, err := fetchApprovedMarketplaceRelease(ctx, marketplace, module, version, false)
	return err
}

func resolveApprovedMarketplaceReleaseArtifacts(ctx context.Context, marketplace *url.URL, module, version string) (approvedMarketplaceRelease, error) {
	return fetchApprovedMarketplaceRelease(ctx, marketplace, module, version, true)
}

func fetchApprovedMarketplaceRelease(ctx context.Context, marketplace *url.URL, module, version string, requireArtifactHashes bool) (approvedMarketplaceRelease, error) {
	endpointURL, err := url.Parse(endpoint(marketplace, "/api/marketplace/plugin-releases/resolve"))
	if err != nil {
		return approvedMarketplaceRelease{}, err
	}
	query := endpointURL.Query()
	query.Set("module", module)
	query.Set("version", version)
	endpointURL.RawQuery = query.Encode()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpointURL.String(), nil)
	if err != nil {
		return approvedMarketplaceRelease{}, err
	}
	response, err := marketplaceHTTPClient.Do(request)
	if err != nil {
		return approvedMarketplaceRelease{}, fmt.Errorf("checking plugin release approval: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusNotFound {
		return approvedMarketplaceRelease{}, fmt.Errorf("plugin release %s@%s is not approved and published on %s", module, version, marketplace.Host)
	}
	if response.StatusCode != http.StatusOK {
		return approvedMarketplaceRelease{}, fmt.Errorf("checking plugin release approval: marketplace returned HTTP %d", response.StatusCode)
	}
	var result struct {
		Release struct {
			Module    string `json:"module"`
			Version   string `json:"version"`
			ModSHA256 string `json:"mod_sha256"`
			ZipSHA256 string `json:"zip_sha256"`
		} `json:"release"`
	}
	if err = json.NewDecoder(io.LimitReader(response.Body, 64<<10)).Decode(&result); err != nil {
		return approvedMarketplaceRelease{}, fmt.Errorf("reading marketplace release approval: %w", err)
	}
	if result.Release.Module != module || result.Release.Version != version {
		return approvedMarketplaceRelease{}, errors.New("marketplace resolved a different plugin module or version")
	}
	if requireArtifactHashes && (!validSHA256(result.Release.ModSHA256) || !validSHA256(result.Release.ZipSHA256)) {
		return approvedMarketplaceRelease{}, errors.New("marketplace did not provide valid artifact hashes for the approved release")
	}
	return approvedMarketplaceRelease{
		Module: result.Release.Module, Version: result.Release.Version,
		ModSHA256: result.Release.ModSHA256, ZipSHA256: result.Release.ZipSHA256,
	}, nil
}

func validSHA256(value string) bool {
	decoded, err := hex.DecodeString(value)
	return err == nil && len(decoded) == sha256.Size
}

func verifyMarketplaceModuleArtifacts(downloaded downloadedModule, approved approvedMarketplaceRelease) error {
	modHash, err := fileSHA256(downloaded.GoMod)
	if err != nil {
		return fmt.Errorf("hashing downloaded plugin go.mod: %w", err)
	}
	if modHash != approved.ModSHA256 {
		return errors.New("downloaded plugin go.mod does not match the approved Marketplace release")
	}
	zipHash, err := fileSHA256(downloaded.Zip)
	if err != nil {
		return fmt.Errorf("hashing downloaded plugin archive: %w", err)
	}
	if zipHash != approved.ZipSHA256 {
		return errors.New("downloaded plugin archive does not match the approved Marketplace release")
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
