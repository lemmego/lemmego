package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/spf13/cobra"
)

const mobileManifestName = "lemmego.mobile.json"
const mobileGeneratedPath = ".lemmego/mobile.generated.json"

type mobileManifest struct {
	Schema      int           `json:"schema"`
	ID          string        `json:"id"`
	Entry       string        `json:"entry"`
	Requires    []string      `json:"requires,omitempty"`
	Permissions []string      `json:"permissions,omitempty"`
	Routes      []mobileRoute `json:"routes,omitempty"`
	Native      *mobileNative `json:"native,omitempty"`
}

type mobileRoute struct {
	ID         string `json:"id"`
	Path       string `json:"path"`
	Title      string `json:"title"`
	Permission string `json:"permission,omitempty"`
}

type mobileNative struct {
	Modules            []string          `json:"modules,omitempty"`
	ExpoPlugins        []string          `json:"expoPlugins,omitempty"`
	IOSInfoPlist       map[string]string `json:"iosInfoPlist,omitempty"`
	AndroidPermissions []string          `json:"androidPermissions,omitempty"`
}

type mobileContribution struct {
	ID          string        `json:"id"`
	Package     string        `json:"package"`
	Root        string        `json:"root"`
	Entry       string        `json:"entry"`
	Routes      []mobileRoute `json:"routes,omitempty"`
	Permissions []string      `json:"permissions,omitempty"`
	Requires    []string      `json:"requires,omitempty"`
	Native      *mobileNative `json:"native,omitempty"`
}

type mobileBuildManifest struct {
	Schema  int                  `json:"schema"`
	Modules []mobileContribution `json:"modules"`
}

var mobileCmd = &cobra.Command{
	Use:   "mobile",
	Short: "Manage package-owned mobile contributions",
}

var mobileSyncCmd = &cobra.Command{
	Use:   "sync",
	Short: "Discover mobile contributions from compiled Go packages",
	RunE: func(cmd *cobra.Command, args []string) error {
		if err := syncMobile(); err != nil {
			return err
		}
		_, err := fmt.Fprintf(cmd.OutOrStdout(), "Mobile contributions written to %s.\n", mobileGeneratedPath)
		return err
	},
}

func init() {
	mobileCmd.AddCommand(mobileSyncCmd)
}

func syncMobile() error {
	return syncMobileAt(".")
}

func syncMobileAt(appRoot string) error {
	output, err := runGoCommand(appRoot, "go", "list", "-deps", "-json", "./cmd/app")
	if err != nil {
		return fmt.Errorf("discovering Go packages: %w", err)
	}
	packages, err := decodeFrontendPackages(output)
	if err != nil {
		return fmt.Errorf("reading Go package list: %w", err)
	}
	absoluteRoot, err := filepath.Abs(appRoot)
	if err != nil {
		return fmt.Errorf("resolving application root: %w", err)
	}
	manifest, err := buildMobileManifest(packages, absoluteRoot)
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return fmt.Errorf("encoding mobile manifest: %w", err)
	}
	data = append(data, '\n')
	generatedPath := filepath.Join(absoluteRoot, mobileGeneratedPath)
	if err := os.MkdirAll(filepath.Dir(generatedPath), 0o755); err != nil {
		return fmt.Errorf("creating mobile metadata directory: %w", err)
	}
	if existing, err := os.ReadFile(generatedPath); err == nil && bytes.Equal(existing, data) {
		return nil
	}
	tmp, err := os.CreateTemp(filepath.Dir(generatedPath), ".mobile-generated-*")
	if err != nil {
		return fmt.Errorf("staging mobile manifest: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("writing mobile manifest: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("closing mobile manifest: %w", err)
	}
	if err := os.Rename(tmpName, generatedPath); err != nil {
		return fmt.Errorf("installing mobile manifest: %w", err)
	}
	return nil
}

func buildMobileManifest(packages []frontendPackage, appRoot string) (mobileBuildManifest, error) {
	result := mobileBuildManifest{Schema: 1, Modules: []mobileContribution{}}
	seenPackages := map[string]bool{}
	seenModuleIDs := map[string]bool{}
	seenRouteIDs := map[string]string{}
	selectedGoModules := map[string]bool{}
	for _, pkg := range packages {
		modulePath := pkg.Module.Path
		if modulePath == "" {
			continue
		}
		selectedGoModules[modulePath] = true
		if separator := strings.LastIndex(modulePath, "/"); separator >= 0 {
			selectedGoModules[modulePath[separator+1:]] = true
		} else {
			selectedGoModules[modulePath] = true
		}
	}
	for _, pkg := range packages {
		if pkg.Standard || pkg.Dir == "" || seenPackages[pkg.ImportPath] {
			continue
		}
		seenPackages[pkg.ImportPath] = true
		path := filepath.Join(pkg.Dir, mobileManifestName)
		data, err := os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return result, fmt.Errorf("reading %s: %w", path, err)
		}
		var manifest mobileManifest
		if err := json.Unmarshal(data, &manifest); err != nil {
			return result, fmt.Errorf("parsing %s: %w", path, err)
		}
		if err := validateMobileManifest(manifest, pkg.Dir); err != nil {
			return result, fmt.Errorf("validating %s: %w", path, err)
		}
		if seenModuleIDs[manifest.ID] {
			return result, fmt.Errorf("mobile module id %q is contributed more than once", manifest.ID)
		}
		seenModuleIDs[manifest.ID] = true
		for _, route := range manifest.Routes {
			if previous, duplicate := seenRouteIDs[route.ID]; duplicate {
				return result, fmt.Errorf("mobile route id %q is contributed by both %s and %s", route.ID, previous, manifest.ID)
			}
			seenRouteIDs[route.ID] = manifest.ID
		}
		relativeRoot, err := filepath.Rel(appRoot, pkg.Dir)
		if err != nil {
			return result, fmt.Errorf("resolving root for mobile module %q: %w", manifest.ID, err)
		}
		contribution := mobileContribution{
			ID: manifest.ID, Package: pkg.ImportPath,
			Root: filepath.ToSlash(relativeRoot), Entry: manifest.Entry,
			Routes:      append([]mobileRoute(nil), manifest.Routes...),
			Permissions: append([]string(nil), manifest.Permissions...),
			Requires:    append([]string(nil), manifest.Requires...),
			Native:      cloneMobileNative(manifest.Native),
		}
		result.Modules = append(result.Modules, contribution)
	}
	for _, contribution := range result.Modules {
		for _, required := range contribution.Requires {
			if !seenModuleIDs[required] && !selectedGoModules[required] {
				return result, fmt.Errorf("mobile module %q requires %q, but that module is not in the selected Go build", contribution.ID, required)
			}
		}
	}
	sort.Slice(result.Modules, func(i, j int) bool { return result.Modules[i].ID < result.Modules[j].ID })
	return result, nil
}

func validateMobileManifest(manifest mobileManifest, packageDir string) error {
	if manifest.Schema != 1 {
		return fmt.Errorf("unsupported schema %d", manifest.Schema)
	}
	if strings.TrimSpace(manifest.ID) == "" {
		return fmt.Errorf("id is required")
	}
	if err := validateMobileModulePath(packageDir, manifest.Entry); err != nil {
		return fmt.Errorf("entry: %w", err)
	}
	seenRequirements := map[string]bool{}
	for _, required := range manifest.Requires {
		if strings.TrimSpace(required) == "" || seenRequirements[required] {
			return fmt.Errorf("requires must contain non-empty, unique module ids")
		}
		seenRequirements[required] = true
	}
	seenPermissions := map[string]bool{}
	for _, permission := range manifest.Permissions {
		if strings.TrimSpace(permission) == "" || seenPermissions[permission] {
			return fmt.Errorf("permissions must contain non-empty, unique permission codes")
		}
		seenPermissions[permission] = true
	}
	seenRoutes := map[string]bool{}
	for _, route := range manifest.Routes {
		if strings.TrimSpace(route.ID) == "" || strings.TrimSpace(route.Path) == "" || strings.TrimSpace(route.Title) == "" {
			return fmt.Errorf("each route requires an id, path, and title")
		}
		if strings.HasPrefix(route.Path, "/") || filepath.IsAbs(route.Path) {
			return fmt.Errorf("route %q path must be relative", route.ID)
		}
		if seenRoutes[route.ID] {
			return fmt.Errorf("route id %q is repeated within module %q", route.ID, manifest.ID)
		}
		seenRoutes[route.ID] = true
	}
	if manifest.Native != nil {
		for _, plugin := range manifest.Native.ExpoPlugins {
			if err := validateMobileModulePath(packageDir, plugin); err != nil {
				return fmt.Errorf("Expo config plugin: %w", err)
			}
		}
	}
	return nil
}

func validateMobileModulePath(root, relative string) error {
	if relative == "" || filepath.IsAbs(relative) {
		return fmt.Errorf("path must be relative")
	}
	clean := filepath.Clean(filepath.FromSlash(relative))
	if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return fmt.Errorf("path escapes package directory")
	}
	absoluteRoot, err := filepath.Abs(root)
	if err != nil {
		return fmt.Errorf("resolving package directory: %w", err)
	}
	realRoot, err := filepath.EvalSymlinks(absoluteRoot)
	if err != nil {
		return fmt.Errorf("resolving package directory: %w", err)
	}
	realPath, err := filepath.EvalSymlinks(filepath.Join(absoluteRoot, clean))
	if err != nil {
		return fmt.Errorf("%s: %w", relative, err)
	}
	relativePath, err := filepath.Rel(realRoot, realPath)
	if err != nil {
		return fmt.Errorf("resolving %s: %w", relative, err)
	}
	if relativePath == ".." || strings.HasPrefix(relativePath, ".."+string(filepath.Separator)) {
		return fmt.Errorf("path resolves outside package directory")
	}
	info, err := os.Stat(realPath)
	if err != nil {
		return fmt.Errorf("%s: %w", relative, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("path must name a file")
	}
	return nil
}

func cloneMobileNative(native *mobileNative) *mobileNative {
	if native == nil {
		return nil
	}
	clone := &mobileNative{
		Modules:            append([]string(nil), native.Modules...),
		ExpoPlugins:        append([]string(nil), native.ExpoPlugins...),
		AndroidPermissions: append([]string(nil), native.AndroidPermissions...),
	}
	if native.IOSInfoPlist != nil {
		clone.IOSInfoPlist = make(map[string]string, len(native.IOSInfoPlist))
		for key, value := range native.IOSInfoPlist {
			clone.IOSInfoPlist[key] = value
		}
	}
	return clone
}
