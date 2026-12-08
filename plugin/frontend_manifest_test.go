package plugin

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestReadFrontendManifestValidatesModuleOwnedFiles(t *testing.T) {
	root := t.TempDir()
	writeFrontendFixture(t, root, []string{"frontend/Page.tsx", "frontend/entry.ts", "frontend/style.css"})
	writeFrontendManifest(t, root, `{"schema":1,"id":"inventory","framework":"react","pages":{"Inventory/Index":"frontend/Page.tsx"},"entries":{"inventory":"frontend/entry.ts"},"styles":["frontend/style.css"],"peerDependencies":{"react":"^19.0.0"}}`)

	manifest, found, err := ReadFrontendManifest(root)
	if err != nil || !found {
		t.Fatalf("ReadFrontendManifest = %#v, %v, found=%t", manifest, err, found)
	}
	if manifest.ID != "inventory" || manifest.Framework != "react" || manifest.Pages["Inventory/Index"] != "frontend/Page.tsx" {
		t.Fatalf("manifest = %#v", manifest)
	}
}

func TestReadFrontendManifestRejectsPathsOutsideModule(t *testing.T) {
	root := t.TempDir()
	writeFrontendFixture(t, root, []string{"frontend/Page.tsx"})
	writeFrontendManifest(t, root, `{"schema":1,"id":"inventory","framework":"react","pages":{"Inventory/Index":"../outside.tsx"}}`)

	_, _, err := ReadFrontendManifest(root)
	if err == nil || !strings.Contains(err.Error(), "escapes package directory") {
		t.Fatalf("ReadFrontendManifest error = %v; want path escape rejection", err)
	}
}

func TestReadFrontendManifestRejectsSymlinkEscapingModule(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	writeFrontendFixture(t, root, nil)
	if err := os.WriteFile(filepath.Join(outside, "Page.tsx"), []byte("export {}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(root, "frontend")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "frontend")); err != nil {
		t.Fatal(err)
	}
	writeFrontendManifest(t, root, `{"schema":1,"id":"inventory","framework":"react","pages":{"Inventory/Index":"frontend/Page.tsx"}}`)

	_, _, err := ReadFrontendManifest(root)
	if err == nil || !strings.Contains(err.Error(), "resolves outside package directory") {
		t.Fatalf("ReadFrontendManifest error = %v; want symlink escape rejection", err)
	}
}

func TestReadFrontendManifestIgnoresAbsentManifest(t *testing.T) {
	manifest, found, err := ReadFrontendManifest(t.TempDir())
	if err != nil || found || manifest.ID != "" {
		t.Fatalf("ReadFrontendManifest for absent file = %#v, %v, found=%t", manifest, err, found)
	}
}

func TestFrontendManifestRejectsNonRegistryPeerSpecs(t *testing.T) {
	for _, version := range []string{"file:../../outside", "git+https://example.invalid/repo", "latest"} {
		t.Run(version, func(t *testing.T) {
			manifest := FrontendManifest{Schema: 1, ID: "inventory", Framework: "react", PeerDependencies: map[string]string{"react": version}}
			if err := manifest.Validate(t.TempDir()); err == nil {
				t.Fatalf("Validate accepted peer dependency spec %q", version)
			}
		})
	}
	manifest := FrontendManifest{Schema: 1, ID: "inventory", Framework: "react", PeerDependencies: map[string]string{"react": "^19.0.0 || ^20.0.0"}}
	if err := manifest.Validate(t.TempDir()); err != nil {
		t.Fatalf("Validate rejected a semver range: %v", err)
	}
}

func writeFrontendFixture(t *testing.T, root string, paths []string) {
	t.Helper()
	for _, name := range paths {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("export {}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(root, "frontend"), 0o755); err != nil {
		t.Fatal(err)
	}
}

func writeFrontendManifest(t *testing.T, root, contents string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, FrontendManifestFilename), []byte(contents), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestFrontendManifestHostPackagesAddsFrameworkRuntimeToPeers(t *testing.T) {
	react := FrontendManifest{Framework: "react", PeerDependencies: map[string]string{"lucide-react": "^0.5.0", "react": "^19.0.0", "@inertiajs/react": "^2.0.0"}}
	if got, want := react.HostPackages(), []string{"@inertiajs/react", "lucide-react", "react", "react-dom"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("react HostPackages = %#v; want %#v", got, want)
	}
	vue := FrontendManifest{Framework: "vue"}
	if got, want := vue.HostPackages(), []string{"vue"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("vue HostPackages = %#v; want %#v", got, want)
	}
}
