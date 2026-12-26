package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"

	"github.com/spf13/cobra"
	"lemmego.org/plugin"
)

const frontendManifestName = plugin.FrontendManifestFilename
const frontendGeneratedPath = ".lemmego/frontend.generated.json"

type frontendManifest = plugin.FrontendManifest

type frontendPackage struct {
	ImportPath string           `json:"ImportPath"`
	Dir        string           `json:"Dir"`
	Standard   bool             `json:"Standard"`
	DepOnly    bool             `json:"DepOnly"`
	Module     frontendGoModule `json:"Module"`
}

type frontendGoModule struct {
	Path string `json:"Path"`
}

type frontendContribution struct {
	ID               string            `json:"id"`
	Framework        string            `json:"framework"`
	Package          string            `json:"package"`
	Root             string            `json:"root"`
	Pages            map[string]string `json:"pages,omitempty"`
	Entries          map[string]string `json:"entries,omitempty"`
	Styles           []string          `json:"styles,omitempty"`
	PeerDependencies map[string]string `json:"peerDependencies,omitempty"`
}

type frontendBuildManifest struct {
	Schema  int                    `json:"schema"`
	Pages   map[string]string      `json:"pages"`
	Modules []frontendContribution `json:"modules"`
}

var frontendCmd = &cobra.Command{
	Use:   "frontend",
	Short: "Manage package-owned frontend contributions",
}

var frontendSyncCmd = &cobra.Command{
	Use:   "sync",
	Short: "Discover frontend contributions from compiled Go packages",
	RunE: func(cmd *cobra.Command, args []string) error {
		if err := syncFrontend(); err != nil {
			return err
		}
		fmt.Fprintf(cmd.OutOrStdout(), "Frontend contributions written to %s.\n", frontendGeneratedPath)
		printFrontendPeerDependencyWarnings(cmd.OutOrStdout(), ".")
		return nil
	},
}

func init() {
	frontendCmd.AddCommand(frontendSyncCmd)
}

func syncFrontend() error {
	output, err := runGoCommand(".", "go", "list", "-deps", "-json", "./cmd/app")
	if err != nil {
		return fmt.Errorf("discovering Go packages: %w", err)
	}

	packages, err := decodeFrontendPackages(output)
	if err != nil {
		return fmt.Errorf("reading Go package list: %w", err)
	}
	manifest, err := buildFrontendManifest(packages)
	if err != nil {
		return err
	}

	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return fmt.Errorf("encoding frontend manifest: %w", err)
	}
	data = append(data, '\n')
	if err := os.MkdirAll(filepath.Dir(frontendGeneratedPath), 0o755); err != nil {
		return fmt.Errorf("creating frontend metadata directory: %w", err)
	}
	if existing, err := os.ReadFile(frontendGeneratedPath); err == nil && bytes.Equal(existing, data) {
		return nil
	}
	tmp, err := os.CreateTemp(filepath.Dir(frontendGeneratedPath), ".frontend-generated-*")
	if err != nil {
		return fmt.Errorf("staging frontend manifest: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("writing frontend manifest: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("closing frontend manifest: %w", err)
	}
	if err := os.Rename(tmpName, frontendGeneratedPath); err != nil {
		return fmt.Errorf("installing frontend manifest: %w", err)
	}
	return nil
}

func syncFrontendIfProject() {
	if !fileExists("go.mod") || !dirExists("cmd/app") || (!hasFrontendManifestFiles() && !hasLemmegoFrontendPackage()) {
		return
	}
	fmt.Println("> Discovering package frontend contributions...")
	if err := syncFrontend(); err != nil {
		fmt.Printf("Error: %v\n", err)
		os.Exit(1)
	}
	printFrontendPeerDependencyWarnings(os.Stdout, ".")
}

func hasLemmegoFrontendPackage() bool {
	data, err := os.ReadFile("package.json")
	return err == nil && bytes.Contains(data, []byte(`"@lemmego/vite"`))
}

func hasFrontendManifestFiles() bool {
	found := false
	_ = filepath.WalkDir(".", func(current string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if current != "." && (filepath.Base(current) == ".git" || filepath.Base(current) == "node_modules") {
				return filepath.SkipDir
			}
			return nil
		}
		if filepath.Base(current) == frontendManifestName {
			found = true
			return filepath.SkipAll
		}
		return nil
	})
	return found
}

func decodeFrontendPackages(output []byte) ([]frontendPackage, error) {
	decoder := json.NewDecoder(bytes.NewReader(output))
	var packages []frontendPackage
	for {
		var pkg frontendPackage
		if err := decoder.Decode(&pkg); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return nil, err
		}
		packages = append(packages, pkg)
	}
	return packages, nil
}

func buildFrontendManifest(packages []frontendPackage) (frontendBuildManifest, error) {
	result := frontendBuildManifest{Schema: 1, Pages: map[string]string{}, Modules: []frontendContribution{}}
	seenPackages := map[string]bool{}
	seenIDs := map[string]bool{}
	for _, pkg := range packages {
		if pkg.Standard || pkg.Dir == "" || seenPackages[pkg.ImportPath] {
			continue
		}
		seenPackages[pkg.ImportPath] = true
		manifest, found, err := plugin.ReadFrontendManifest(pkg.Dir)
		if !found && err == nil {
			continue
		}
		if err != nil {
			return result, fmt.Errorf("reading frontend contribution in %s: %w", pkg.Dir, err)
		}
		if seenIDs[manifest.ID] {
			return result, fmt.Errorf("frontend module id %q is contributed more than once", manifest.ID)
		}
		seenIDs[manifest.ID] = true
		contribution := frontendContribution{
			ID: manifest.ID, Framework: manifest.Framework, Package: pkg.ImportPath,
			Root: pkg.Dir, Pages: map[string]string{}, Entries: map[string]string{},
			Styles:           append([]string(nil), manifest.Styles...),
			PeerDependencies: manifest.PeerDependencies,
		}
		for name, relative := range manifest.Pages {
			absolute := filepath.Join(pkg.Dir, filepath.FromSlash(relative))
			contribution.Pages[name] = frontendSourcePath(absolute)
			if prior, ok := result.Pages[name]; ok {
				return result, fmt.Errorf("frontend page %q is contributed by both %s and %s", name, prior, manifest.ID)
			}
			result.Pages[name] = frontendSourcePath(absolute)
		}
		for name, relative := range manifest.Entries {
			contribution.Entries[name] = frontendSourcePath(filepath.Join(pkg.Dir, filepath.FromSlash(relative)))
		}
		contribution.Root = frontendSourcePath(pkg.Dir)
		result.Modules = append(result.Modules, contribution)
	}
	sort.Slice(result.Modules, func(i, j int) bool { return result.Modules[i].ID < result.Modules[j].ID })
	return result, nil
}

func frontendSourcePath(absolute string) string {
	root, err := os.Getwd()
	if err != nil {
		return filepath.ToSlash(absolute)
	}
	relative, err := filepath.Rel(root, absolute)
	if err != nil {
		return filepath.ToSlash(absolute)
	}
	return filepath.ToSlash(relative)
}
