package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
)

type frontendHostPackages struct {
	Dependencies         map[string]string `json:"dependencies"`
	DevDependencies      map[string]string `json:"devDependencies"`
	OptionalDependencies map[string]string `json:"optionalDependencies"`
	PeerDependencies     map[string]string `json:"peerDependencies"`
}

func frontendPeerDependencyWarnings(root string, manifest frontendBuildManifest) []string {
	host, err := readFrontendHostPackages(root)
	if err != nil {
		return []string{fmt.Sprintf("Warning: checking frontend peer dependencies failed: %v", err)}
	}
	installed := host.declaredPackages()
	return missingFrontendPeerWarnings(manifest.Modules, installed)
}

func readFrontendHostPackages(root string) (frontendHostPackages, error) {
	var host frontendHostPackages
	data, err := os.ReadFile(filepath.Join(root, "package.json"))
	if errors.Is(err, os.ErrNotExist) {
		return host, nil
	}
	if err != nil {
		return host, fmt.Errorf("reading package.json: %w", err)
	}
	if err := json.Unmarshal(data, &host); err != nil {
		return host, fmt.Errorf("parsing package.json: %w", err)
	}
	return host, nil
}

func (p frontendHostPackages) declaredPackages() map[string]bool {
	declared := map[string]bool{}
	for _, section := range []map[string]string{p.Dependencies, p.DevDependencies, p.OptionalDependencies, p.PeerDependencies} {
		for name := range section {
			declared[name] = true
		}
	}
	return declared
}

func missingFrontendPeerWarnings(modules []frontendContribution, installed map[string]bool) []string {
	var warnings []string
	for _, module := range modules {
		missing := missingFrontendPeers(module.PeerDependencies, installed)
		if len(missing) == 0 {
			continue
		}
		warnings = append(warnings, fmt.Sprintf("Warning: frontend module %q declares peer dependencies not listed in package.json: %v", module.ID, missing))
	}
	sort.Strings(warnings)
	return warnings
}

func missingFrontendPeers(required map[string]string, installed map[string]bool) []string {
	var missing []string
	for name, version := range required {
		if !installed[name] {
			missing = append(missing, fmt.Sprintf("%s@%s", name, version))
		}
	}
	sort.Strings(missing)
	return missing
}

func printFrontendPeerDependencyWarnings(out io.Writer, root string) {
	data, err := os.ReadFile(filepath.Join(root, frontendGeneratedPath))
	if err != nil {
		return
	}
	var manifest frontendBuildManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return
	}
	for _, warning := range frontendPeerDependencyWarnings(root, manifest) {
		fmt.Fprintln(out, warning)
	}
}
