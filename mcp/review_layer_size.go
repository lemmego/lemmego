package mcp

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// A layer package directly in internal/repos, internal/services and the
// other resource layers is compiled as one unit: an edit to any file in it
// recompiles all of it, and every package that imports it. FeatureShark's
// internal/repos reached 240 files and 40,690 lines, which took 35–56 s to
// compile after every edit and recompiled about a hundred importers with
// it. Fifty files or ten thousand lines is well short of that and well past
// what one resource needs, so it is where review-code suggests a package per
// resource.
const (
	maxLayerPackageFiles = 50
	maxLayerPackageLines = 10_000
)

// sizedLayers are the layers whose packages are split by resource. Models
// relate to each other and would import each other in a cycle; routes,
// migrations and middleware stay one package each.
var sizedLayers = []string{"repos", "repositories", "services", "handlers", "inputs"}

// reviewLargeLayerPackages warns about a layer package — the files directly
// in internal/<layer> — of more than maxLayerPackageFiles non-test files or
// maxLayerPackageLines lines. importers is what reviewImportNames returned.
func reviewLargeLayerPackages(root, internal string, importers map[string]map[string]bool, out *reviewCodeOutput) {
	module := modulePath(root)
	for _, layer := range sizedLayers {
		dir := filepath.Join(internal, layer)
		files, lines := layerPackageSize(dir)
		if files <= maxLayerPackageFiles && lines <= maxLayerPackageLines {
			continue
		}
		recompiled := "all of it"
		if module != "" {
			count := 0
			for importer := range importers[module+"/internal/"+layer] {
				if importer != dir {
					count++
				}
			}
			recompiled = fmt.Sprintf("all of it and the %d packages that import it", count)
		}
		out.Warnings = append(out.Warnings, reviewCodeFinding{
			Path: "internal/" + layer,
			Rule: "large-layer-package",
			Message: fmt.Sprintf("internal/%s is one package of %d files (%d lines): every edit recompiles %s — "+
				"split it into a package per resource (internal/%s/<resource>/)", layer, files, lines, recompiled, layer),
		})
	}
}

// layerPackageSize counts the non-test Go files directly in dir and their
// lines.
func layerPackageSize(dir string) (files, lines int) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, 0
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		files++
		lines += bytes.Count(data, []byte{'\n'})
	}
	return files, lines
}

// modulePath is the module go.mod at root declares, or "".
func modulePath(root string) string {
	file, err := os.Open(filepath.Join(root, "go.mod"))
	if err != nil {
		return ""
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(scanner.Text()), "module "); ok {
			return strings.Trim(strings.TrimSpace(rest), `"`)
		}
	}
	return ""
}
