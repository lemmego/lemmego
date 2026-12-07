package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	lemmegoplugin "lemmego.org/plugin"
)

const pluginManifestName = "lemmego.plugin.json"

type localPluginLink struct {
	Path            string `json:"path"`
	PreviousVersion string `json:"previousVersion,omitempty"`
	HadPrevious     bool   `json:"hadPreviousRequirement"`
}

type goModuleEdit struct {
	Require []struct {
		Path    string `json:"Path"`
		Version string `json:"Version"`
	} `json:"Require"`
}

type downloadedModule struct {
	Dir     string `json:"Dir"`
	Version string `json:"Version"`
	GoMod   string `json:"GoMod"`
	Zip     string `json:"Zip"`
	Error   string `json:"Error"`
}

type PluginManifest = lemmegoplugin.Manifest

func validatePluginManifest(m PluginManifest) error {
	return m.Validate()
}

func checkFrameworkCompatibility(manifest PluginManifest) error {
	version, found, err := moduleRequirement("lemmego.org")
	if err != nil {
		return err
	}
	if !found {
		return errors.New("cannot determine the application's Lemmego version from go.mod")
	}
	return manifest.CompatibleWithFramework(version)
}
func readPluginManifest(dir string) (PluginManifest, error) {
	var m PluginManifest
	b, err := os.ReadFile(filepath.Join(dir, pluginManifestName))
	if err != nil {
		return m, fmt.Errorf("reading %s: %w", pluginManifestName, err)
	}
	if err = json.Unmarshal(b, &m); err != nil {
		return m, fmt.Errorf("parsing %s: %w", pluginManifestName, err)
	}
	return m, nil
}
func readGoModulePath(dir string) (string, error) {
	b, err := os.ReadFile(filepath.Join(dir, "go.mod"))
	if err != nil {
		return "", fmt.Errorf("reading plugin go.mod: %w", err)
	}
	for _, line := range strings.Split(string(b), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && fields[0] == "module" {
			return fields[1], nil
		}
	}
	return "", errors.New("plugin go.mod has no module declaration")
}
func ensurePluginWorkspace() error {
	_, err := os.Stat("go.work")
	if err == nil {
		if useErr := runGo(true, "work", "use", ".").Run(); useErr != nil {
			return fmt.Errorf("adding the application module to go.work: %w", useErr)
		}
		return nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := runGo(false, "work", "init", ".").Run(); err != nil {
		return fmt.Errorf("initializing local Go workspace: %w", err)
	}
	return nil
}
func readPluginLinks() (map[string]localPluginLink, error) {
	m := map[string]localPluginLink{}
	b, err := os.ReadFile(".lemmego/plugins.local.json")
	if errors.Is(err, os.ErrNotExist) {
		return m, nil
	}
	if err != nil {
		return nil, err
	}
	if err = json.Unmarshal(b, &m); err == nil {
		return m, nil
	}
	// Earlier CLI builds wrote a simple id-to-path map. Read it so existing
	// local overrides remain unlinkable after upgrading the CLI.
	legacy := map[string]string{}
	if legacyErr := json.Unmarshal(b, &legacy); legacyErr != nil {
		return nil, err
	}
	for id, path := range legacy {
		m[id] = localPluginLink{Path: path}
	}
	return m, nil
}

func readPluginSet() (map[string]string, error) {
	set := map[string]string{}
	b, err := os.ReadFile(".lemmego/plugins.json")
	if errors.Is(err, os.ErrNotExist) {
		return set, nil
	}
	if err != nil {
		return nil, err
	}
	if err = json.Unmarshal(b, &set); err != nil {
		return nil, fmt.Errorf("parsing .lemmego/plugins.json: %w", err)
	}
	return set, nil
}

func writePluginSet(set map[string]string) error {
	return writePluginJSON(".lemmego/plugins.json", set)
}

func writePluginLinks(m map[string]localPluginLink) error {
	return writePluginJSON(".lemmego/plugins.local.json", m)
}

func writePluginJSON(path string, value any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".plugins-*.json")
	if err != nil {
		return err
	}
	temporary := f.Name()
	defer os.Remove(temporary)
	if err = f.Chmod(0o644); err == nil {
		_, err = f.Write(append(b, '\n'))
	}
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(temporary, path)
}

func clonePluginSet(set map[string]string) map[string]string {
	clone := make(map[string]string, len(set))
	for id, module := range set {
		clone[id] = module
	}
	return clone
}

func clonePluginLinks(links map[string]localPluginLink) map[string]localPluginLink {
	clone := make(map[string]localPluginLink, len(links))
	for pluginID, link := range links {
		clone[pluginID] = link
	}
	return clone
}

func moduleRequirement(module string) (string, bool, error) {
	output, err := runGo(false, "mod", "edit", "-json").Output()
	if err != nil {
		return "", false, fmt.Errorf("reading application module requirements: %w", err)
	}
	var file goModuleEdit
	if err = json.Unmarshal(output, &file); err != nil {
		return "", false, fmt.Errorf("parsing application module requirements: %w", err)
	}
	for _, requirement := range file.Require {
		if requirement.Path == module {
			return requirement.Version, true, nil
		}
	}
	return "", false, nil
}

func runGo(useProjectWorkspace bool, args ...string) *exec.Cmd {
	workspace := "off"
	if useProjectWorkspace {
		workspace, _ = filepath.Abs("go.work")
	}
	cmd := exec.Command("go", args...)
	env := os.Environ()
	for i, value := range env {
		if strings.HasPrefix(value, "GOWORK=") {
			env[i] = "GOWORK=" + workspace
			cmd.Env = env
			return cmd
		}
	}
	cmd.Env = append(env, "GOWORK="+workspace)
	return cmd
}
