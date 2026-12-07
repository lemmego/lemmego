package cli

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestPluginManifestFilesRoundTripAndReadLegacyLinks(t *testing.T) {
	root := t.TempDir()
	chdirForTest(t, root)

	if got, err := readPluginSet(); err != nil || len(got) != 0 {
		t.Fatalf("read missing plugin set = %#v, %v", got, err)
	}
	set := map[string]string{"billing": "example.com/acme/billing"}
	if err := writePluginSet(set); err != nil {
		t.Fatal(err)
	}
	if got, err := readPluginSet(); err != nil || !reflect.DeepEqual(got, set) {
		t.Fatalf("read plugin set = %#v, %v; want %#v", got, err, set)
	}

	if got, err := readPluginLinks(); err != nil || len(got) != 0 {
		t.Fatalf("read missing plugin links = %#v, %v", got, err)
	}
	if err := os.MkdirAll(".lemmego", 0o755); err != nil {
		t.Fatal(err)
	}
	legacy := `{"billing":"../billing-plugin"}`
	if err := os.WriteFile(filepath.Join(".lemmego", "plugins.local.json"), []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}
	links, err := readPluginLinks()
	if err != nil {
		t.Fatal(err)
	}
	if links["billing"].Path != "../billing-plugin" || links["billing"].HadPrevious {
		t.Fatalf("legacy link was not upgraded in memory: %#v", links)
	}
	links["billing"] = localPluginLink{Path: "../billing-plugin", PreviousVersion: "v1" + ".2.0", HadPrevious: true}
	if err := writePluginLinks(links); err != nil {
		t.Fatal(err)
	}
	got, err := readPluginLinks()
	if err != nil || !reflect.DeepEqual(got, links) {
		t.Fatalf("read plugin links = %#v, %v; want %#v", got, err, links)
	}
}

func TestReadPluginManifestAndGoModulePath(t *testing.T) {
	root := t.TempDir()
	if _, err := readPluginManifest(root); err == nil {
		t.Fatal("readPluginManifest succeeded without a manifest")
	}
	if err := os.WriteFile(filepath.Join(root, pluginManifestName), []byte(`{"schema":1,"id":"billing"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	manifest, err := readPluginManifest(root)
	if err != nil || manifest.ID != "billing" || manifest.Schema != 1 {
		t.Fatalf("readPluginManifest = %#v, %v", manifest, err)
	}
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/acme/billing\n\ngo 1.27\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	module, err := readGoModulePath(root)
	if err != nil || module != "example.com/acme/billing" {
		t.Fatalf("readGoModulePath = %q, %v", module, err)
	}
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("go 1.27\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := readGoModulePath(root); err == nil {
		t.Fatal("readGoModulePath succeeded without a module declaration")
	}
}

func TestPluginModuleRequirementAndWorkspaceCreation(t *testing.T) {
	root := t.TempDir()
	chdirForTest(t, root)
	if err := os.WriteFile("go.mod", []byte("module example.com/app\n\ngo 1.27\n\nrequire lemmego.org v0.2.5\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	version, found, err := moduleRequirement("lemmego.org")
	if err != nil || !found || version != "v0.2.5" {
		t.Fatalf("moduleRequirement = %q, %t, %v", version, found, err)
	}
	if _, found, err := moduleRequirement("example.com/missing"); err != nil || found {
		t.Fatalf("missing module requirement = %t, %v", found, err)
	}
	if err := ensurePluginWorkspace(); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile("go.work"); err != nil || !contains(string(data), "use .") {
		t.Fatalf("new go.work = %q, %v", data, err)
	}
}

func TestPluginStateClonesAndRestoresModuleFiles(t *testing.T) {
	root := t.TempDir()
	chdirForTest(t, root)
	originalMod := []byte("module example.com/app\n")
	originalSum := []byte("checksum\n")
	if err := os.WriteFile("go.mod", originalMod, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("go.sum", originalSum, 0o640); err != nil {
		t.Fatal(err)
	}
	set := map[string]string{"billing": "example.com/acme/billing"}
	setCopy := clonePluginSet(set)
	setCopy["billing"] = "changed"
	if set["billing"] == setCopy["billing"] {
		t.Fatal("clonePluginSet shares its map")
	}
	links := map[string]localPluginLink{"billing": {Path: "../billing"}}
	linksCopy := clonePluginLinks(links)
	linksCopy["billing"] = localPluginLink{Path: "changed"}
	if links["billing"].Path == linksCopy["billing"].Path {
		t.Fatal("clonePluginLinks shares its map")
	}
	state, err := captureGoModuleFiles()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("go.mod", []byte("changed"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove("go.sum"); err != nil {
		t.Fatal(err)
	}
	if err := state.Restore(); err != nil {
		t.Fatal(err)
	}
	mod, _ := os.ReadFile("go.mod")
	sum, _ := os.ReadFile("go.sum")
	modInfo, _ := os.Stat("go.mod")
	sumInfo, _ := os.Stat("go.sum")
	if !reflect.DeepEqual(mod, originalMod) || !reflect.DeepEqual(sum, originalSum) || modInfo.Mode().Perm() != 0o600 || sumInfo.Mode().Perm() != 0o640 {
		t.Fatalf("module state was not restored: go.mod=%q (%o), go.sum=%q (%o)", mod, modInfo.Mode().Perm(), sum, sumInfo.Mode().Perm())
	}

	if err := os.Remove("go.sum"); err != nil {
		t.Fatal(err)
	}
	state, err = captureGoModuleFiles()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("go.sum", []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := state.Restore(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat("go.sum"); !os.IsNotExist(err) {
		t.Fatalf("Restore left a go.sum that was absent from the captured state: %v", err)
	}
}
