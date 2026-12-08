package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFrontendPeerDependencyWarningsListMissingHostPackages(t *testing.T) {
	root := t.TempDir()
	packageJSON := `{"dependencies":{"react":"^19.0.0"},"devDependencies":{"vite":"^8.0.0"}}`
	if err := os.WriteFile(filepath.Join(root, "package.json"), []byte(packageJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	manifest := frontendBuildManifest{Modules: []frontendContribution{{
		ID: "guard_operations",
		PeerDependencies: map[string]string{
			"react": "^19.0.0", "vite": "^8.0.0", "@base-ui/react": "^1.9.0",
		},
	}}}

	warnings := frontendPeerDependencyWarnings(root, manifest)
	if len(warnings) != 1 || !strings.Contains(warnings[0], `frontend module "guard_operations"`) || !strings.Contains(warnings[0], `@base-ui/react@^1.9.0`) {
		t.Fatalf("warnings = %#v; want missing @base-ui/react peer dependency", warnings)
	}
	if strings.Contains(warnings[0], "react@^19.0.0") || strings.Contains(warnings[0], "vite@^8.0.0") {
		t.Fatalf("declared host dependencies were reported missing: %q", warnings[0])
	}
}

func TestFrontendPeerDependencyWarningsAcceptPackagesFromAnyDependencySection(t *testing.T) {
	root := t.TempDir()
	packageJSON := `{"optionalDependencies":{"optional-peer":"^1.0.0"},"peerDependencies":{"shared-peer":"^2.0.0"}}`
	if err := os.WriteFile(filepath.Join(root, "package.json"), []byte(packageJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	manifest := frontendBuildManifest{Modules: []frontendContribution{{
		ID:               "demo",
		PeerDependencies: map[string]string{"optional-peer": "^1.0.0", "shared-peer": "^2.0.0"},
	}}}

	if warnings := frontendPeerDependencyWarnings(root, manifest); len(warnings) != 0 {
		t.Fatalf("warnings = %#v; want none", warnings)
	}
}
