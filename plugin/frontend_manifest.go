package plugin

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

const FrontendManifestFilename = "lemmego.frontend.json"

var (
	frontendPackageNamePattern  = regexp.MustCompile(`^(?:@[a-z0-9][a-z0-9._-]*/)?[a-z0-9][a-z0-9._-]*$`)
	frontendVersionRangePattern = regexp.MustCompile(`^[0-9xX.*^<>=|+ -]+$`)
)

// FrontendManifest describes the web assets a Go module contributes to its
// host application's Vite build.
type FrontendManifest struct {
	Schema           int               `json:"schema"`
	ID               string            `json:"id"`
	Framework        string            `json:"framework"`
	Pages            map[string]string `json:"pages"`
	Entries          map[string]string `json:"entries,omitempty"`
	Styles           []string          `json:"styles,omitempty"`
	PeerDependencies map[string]string `json:"peerDependencies,omitempty"`
}

// ReadFrontendManifest reads and validates the optional manifest in a Go
// module. found is false when the module has no frontend contribution.
func ReadFrontendManifest(root string) (FrontendManifest, bool, error) {
	var manifest FrontendManifest
	manifestPath, err := frontendManifestPath(root)
	if err != nil {
		return manifest, false, err
	}
	data, err := os.ReadFile(manifestPath)
	if errors.Is(err, os.ErrNotExist) {
		return manifest, false, nil
	}
	if err != nil {
		return manifest, false, fmt.Errorf("reading %s: %w", FrontendManifestFilename, err)
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		return manifest, true, fmt.Errorf("parsing %s: %w", FrontendManifestFilename, err)
	}
	if err := manifest.Validate(root); err != nil {
		return manifest, true, fmt.Errorf("validating %s: %w", FrontendManifestFilename, err)
	}
	return manifest, true, nil
}

// Validate checks the schema and requires every declared source file to stay
// inside the module, including after symbolic links are resolved.
func (m FrontendManifest) Validate(root string) error {
	if m.Schema != 1 {
		return fmt.Errorf("unsupported schema %d", m.Schema)
	}
	if strings.TrimSpace(m.ID) == "" {
		return errors.New("id is required")
	}
	if m.Framework != "react" && m.Framework != "vue" {
		return errors.New("framework must be react or vue")
	}
	if err := validateFrontendNamedPaths(root, "page", m.Pages); err != nil {
		return err
	}
	if err := validateFrontendNamedPaths(root, "entry", m.Entries); err != nil {
		return err
	}
	if err := validateFrontendPaths(root, "style", m.Styles); err != nil {
		return err
	}
	for name, version := range m.PeerDependencies {
		if !frontendPackageNamePattern.MatchString(name) || !frontendVersionRangePattern.MatchString(version) || !strings.ContainsAny(version, "0123456789*xX") {
			return fmt.Errorf("peerDependencies entry %q must have a valid npm package name and version range", name)
		}
	}
	return nil
}

// HostPackages names the npm packages that the contributed source imports
// from the host application: the framework runtime plus every declared peer,
// sorted and without duplicates. The source lives outside the host's project
// root — in the Go module cache once installed — so Node resolution walking up
// from it never reaches the host's node_modules. A build must therefore
// resolve exactly these packages from the host root (Vite's resolve.dedupe);
// a package the source imports that is not listed here does not resolve.
func (m FrontendManifest) HostPackages() []string {
	seen := map[string]bool{}
	switch m.Framework {
	case "react":
		seen["react"], seen["react-dom"] = true, true
	case "vue":
		seen["vue"] = true
	}
	for name := range m.PeerDependencies {
		seen[name] = true
	}
	packages := make([]string, 0, len(seen))
	for name := range seen {
		packages = append(packages, name)
	}
	sort.Strings(packages)
	return packages
}

func frontendManifestPath(root string) (string, error) {
	absoluteRoot, err := filepath.Abs(root)
	if err != nil {
		return "", fmt.Errorf("resolving module directory: %w", err)
	}
	realRoot, err := filepath.EvalSymlinks(absoluteRoot)
	if err != nil {
		return "", fmt.Errorf("resolving module directory: %w", err)
	}
	manifestPath, err := filepath.EvalSymlinks(filepath.Join(absoluteRoot, FrontendManifestFilename))
	if errors.Is(err, os.ErrNotExist) {
		return filepath.Join(realRoot, FrontendManifestFilename), nil
	}
	if err != nil {
		return "", fmt.Errorf("resolving %s: %w", FrontendManifestFilename, err)
	}
	if err := ensureFrontendPathInside(realRoot, manifestPath); err != nil {
		return "", fmt.Errorf("%s: %w", FrontendManifestFilename, err)
	}
	return manifestPath, nil
}

func validateFrontendNamedPaths(root, kind string, values map[string]string) error {
	names := make([]string, 0, len(values))
	for name := range values {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if strings.TrimSpace(name) == "" {
			return fmt.Errorf("%ss must have non-empty names", kind)
		}
		if err := validateFrontendPath(root, values[name]); err != nil {
			return fmt.Errorf("%s %q: %w", kind, name, err)
		}
	}
	return nil
}

func validateFrontendPaths(root, kind string, values []string) error {
	for _, value := range values {
		if err := validateFrontendPath(root, value); err != nil {
			return fmt.Errorf("%s: %w", kind, err)
		}
	}
	return nil
}

func validateFrontendPath(root, relative string) error {
	if relative == "" || strings.Contains(relative, "\\") || path.IsAbs(relative) {
		return errors.New("path must be relative and use forward slashes")
	}
	clean := path.Clean(relative)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return errors.New("path escapes package directory")
	}
	absoluteRoot, err := filepath.Abs(root)
	if err != nil {
		return fmt.Errorf("resolving module directory: %w", err)
	}
	realRoot, err := filepath.EvalSymlinks(absoluteRoot)
	if err != nil {
		return fmt.Errorf("resolving module directory: %w", err)
	}
	absolutePath := filepath.Join(absoluteRoot, filepath.FromSlash(clean))
	realPath, err := filepath.EvalSymlinks(absolutePath)
	if err != nil {
		return fmt.Errorf("%s: %w", relative, err)
	}
	if err := ensureFrontendPathInside(realRoot, realPath); err != nil {
		return err
	}
	info, err := os.Stat(realPath)
	if err != nil {
		return fmt.Errorf("%s: %w", relative, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", relative)
	}
	return nil
}

func ensureFrontendPathInside(root, candidate string) error {
	relative, err := filepath.Rel(root, candidate)
	if err != nil {
		return fmt.Errorf("resolving path: %w", err)
	}
	if relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return errors.New("path resolves outside package directory")
	}
	return nil
}
