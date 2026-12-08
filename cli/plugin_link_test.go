package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPluginLinkAndUnlinkPreservePublishedModuleState(t *testing.T) {
	for _, test := range []struct {
		name            string
		previousVersion string
		wantInstalled   bool
	}{
		{name: "local only"},
		{name: "published version override", previousVersion: "v1" + ".2.3", wantInstalled: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := mcpProject(t)
			if test.previousVersion != "" {
				writeFixtureFile(t, filepath.Join(root, "go.mod"), "module example.com/app\n\ngo 1.27\n\nrequire (\n\tlemmego.org v0.1.0\n\texample.com/acme/audit "+test.previousVersion+"\n)\n\nreplace example.com/acme/audit => ./plugins/audit\n")
			}
			chdirForTest(t, root)
			writeFixtureFile(t, filepath.Join(root, "bootstrap", "providers.go"), "package bootstrap\n// plugins.LinkedProviders()\n")
			pluginDir := filepath.Join(root, "plugins", "audit")
			pluginManifest := PluginManifest{
				Schema: 1, ID: "audit", Name: "Audit", Developer: "Acme", DeveloperEmail: "plugins@example.com",
				GoModule: "example.com/acme/audit", MinFrameworkVersion: "v0" + ".1.0",
			}
			manifestJSON, err := json.Marshal(pluginManifest)
			if err != nil {
				t.Fatal(err)
			}
			writeFixtureFile(t, filepath.Join(pluginDir, pluginManifestName), string(manifestJSON))
			writeFixtureFile(t, filepath.Join(pluginDir, "go.mod"), "module example.com/acme/audit\n\ngo 1.27\n")

			if err := pluginLink.RunE(pluginLink, []string{pluginDir}); err != nil {
				t.Fatal(err)
			}
			links, err := readPluginLinks()
			if err != nil || links["audit"].Path != pluginDir {
				t.Fatalf("linked plugin state = %#v, %v", links, err)
			}
			if links["audit"].HadPrevious != (test.previousVersion != "") || links["audit"].PreviousVersion != test.previousVersion {
				t.Fatalf("previous version state = %#v", links["audit"])
			}
			moduleVersion, found, err := moduleRequirement("example.com/acme/audit")
			if err != nil || !found {
				t.Fatalf("linked module requirement = %q, %t, %v", moduleVersion, found, err)
			}
			if test.previousVersion == "" && moduleVersion != "v0.0.0" {
				t.Fatalf("temporary local module requirement = %q", moduleVersion)
			}
			if _, err := os.Stat("go.work"); err != nil {
				t.Fatalf("plugin link did not create go.work: %v", err)
			}
			generated, err := os.ReadFile(filepath.Join(root, "internal", "plugins", "linked_plugins.go"))
			if err != nil || !strings.Contains(string(generated), "example.com/acme/audit") {
				t.Fatalf("generated linked provider source = %q, %v", generated, err)
			}

			if err := pluginUnlink.RunE(pluginUnlink, []string{"audit"}); err != nil {
				t.Fatal(err)
			}
			links, err = readPluginLinks()
			if err != nil || len(links) != 0 {
				t.Fatalf("plugin links after unlink = %#v, %v", links, err)
			}
			set, err := readPluginSet()
			if err != nil {
				t.Fatal(err)
			}
			if got, exists := set["audit"]; exists != test.wantInstalled || exists && got != "example.com/acme/audit" {
				t.Fatalf("plugin set after unlink = %#v", set)
			}
			moduleVersion, found, err = moduleRequirement("example.com/acme/audit")
			if err != nil {
				t.Fatal(err)
			}
			if test.wantInstalled && (!found || moduleVersion != test.previousVersion) {
				t.Fatalf("published module requirement after unlink = %q, %t", moduleVersion, found)
			}
			if !test.wantInstalled && found {
				t.Fatalf("local-only module requirement survived unlink at %q", moduleVersion)
			}
		})
	}
}

func TestPluginLinkRejectsManifestModuleMismatch(t *testing.T) {
	root := mcpProject(t)
	chdirForTest(t, root)
	pluginDir := filepath.Join(root, "plugin")
	manifest := PluginManifest{
		Schema: 1, ID: "billing", Name: "Billing", Developer: "Acme", DeveloperEmail: "plugins@example.com",
		GoModule: "example.com/acme/manifest", MinFrameworkVersion: "v0" + ".1.0",
	}
	manifestJSON, _ := json.Marshal(manifest)
	writeFixtureFile(t, filepath.Join(pluginDir, pluginManifestName), string(manifestJSON))
	writeFixtureFile(t, filepath.Join(pluginDir, "go.mod"), "module example.com/acme/actual\n\ngo 1.27\n")
	if err := pluginLink.RunE(pluginLink, []string{pluginDir}); err == nil || !strings.Contains(err.Error(), "does not match go.mod") {
		t.Fatalf("module mismatch returned %v", err)
	}
}

func TestPluginUnlinkWorksAfterLocalCheckoutIsRemoved(t *testing.T) {
	root := mcpProject(t)
	chdirForTest(t, root)
	writeFixtureFile(t, filepath.Join(root, "bootstrap", "providers.go"), "package bootstrap\n// plugins.LinkedProviders()\n")
	pluginDir := filepath.Join(root, "local-plugin")
	manifest := PluginManifest{
		Schema: 1, ID: "local-plugin", Name: "Local Plugin", Developer: "Acme", DeveloperEmail: "plugins@example.com",
		GoModule: "example.com/acme/local-plugin", MinFrameworkVersion: "v0" + ".1.0",
	}
	manifestJSON, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	writeFixtureFile(t, filepath.Join(pluginDir, pluginManifestName), string(manifestJSON))
	writeFixtureFile(t, filepath.Join(pluginDir, "go.mod"), "module "+manifest.GoModule+"\n\ngo 1.27\n")
	if err = pluginLink.RunE(pluginLink, []string{pluginDir}); err != nil {
		t.Fatal(err)
	}
	if err = os.RemoveAll(pluginDir); err != nil {
		t.Fatal(err)
	}

	if err = pluginUnlink.RunE(pluginUnlink, []string{manifest.ID}); err != nil {
		t.Fatalf("unlink after checkout removal: %v", err)
	}
	links, err := readPluginLinks()
	if err != nil || len(links) != 0 {
		t.Fatalf("plugin links after cleanup = %#v, %v", links, err)
	}
	set, err := readPluginSet()
	if err != nil || len(set) != 0 {
		t.Fatalf("plugin set after cleanup = %#v, %v", set, err)
	}
	if _, found, err := moduleRequirement(manifest.GoModule); err != nil || found {
		t.Fatalf("plugin requirement after cleanup exists=%t, err=%v", found, err)
	}
}

func TestPluginLinkRollsBackWhenProviderSyncFails(t *testing.T) {
	root := mcpProject(t)
	chdirForTest(t, root)
	writeFixtureFile(t, filepath.Join(root, "bootstrap", "providers.go"), "package bootstrap\n// plugins.LinkedProviders()\n")
	originalGoMod, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	pluginDir := filepath.Join(root, "local-plugin")
	manifest := PluginManifest{
		Schema: 1, ID: "local-plugin", Name: "Local Plugin", Developer: "Acme", DeveloperEmail: "plugins@example.com",
		GoModule: "example.com/acme/local-plugin", MinFrameworkVersion: "v0" + ".1.0", After: []string{"missing-plugin"},
	}
	manifestJSON, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	writeFixtureFile(t, filepath.Join(pluginDir, pluginManifestName), string(manifestJSON))
	writeFixtureFile(t, filepath.Join(pluginDir, "go.mod"), "module "+manifest.GoModule+"\n\ngo 1.27\n")

	if err = pluginLink.RunE(pluginLink, []string{pluginDir}); err == nil || !strings.Contains(err.Error(), "not linked") {
		t.Fatalf("plugin link with missing provider dependency returned %v", err)
	}
	gotGoMod, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil || string(gotGoMod) != string(originalGoMod) {
		t.Fatalf("go.mod after failed link = %q, %v", gotGoMod, err)
	}
	if _, err := os.Stat(filepath.Join(root, "go.work")); !os.IsNotExist(err) {
		t.Fatalf("go.work survived failed link: %v", err)
	}
	links, err := readPluginLinks()
	if err != nil || len(links) != 0 {
		t.Fatalf("plugin links after failed link = %#v, %v", links, err)
	}
	set, err := readPluginSet()
	if err != nil || len(set) != 0 {
		t.Fatalf("plugin set after failed link = %#v, %v", set, err)
	}
}

func TestPluginUnlinkRollsBackWhenProviderSyncFails(t *testing.T) {
	root := mcpProject(t)
	chdirForTest(t, root)
	writeFixtureFile(t, filepath.Join(root, "bootstrap", "providers.go"), "package bootstrap\n// plugins.LinkedProviders()\n")
	pluginDir := filepath.Join(root, "local-plugin")
	writeFixtureFile(t, filepath.Join(pluginDir, "go.mod"), "module example.com/acme/local-plugin\n\ngo 1.27\n")
	if err := runGo(false, "mod", "edit", "-require", "example.com/acme/local-plugin@v0.0.0").Run(); err != nil {
		t.Fatal(err)
	}
	if err := ensurePluginWorkspace(); err != nil {
		t.Fatal(err)
	}
	if err := runGo(true, "work", "use", pluginDir).Run(); err != nil {
		t.Fatal(err)
	}
	if err := writePluginLinks(map[string]localPluginLink{"local-plugin": {Path: pluginDir}}); err != nil {
		t.Fatal(err)
	}
	originalSet := map[string]string{
		"local-plugin": "example.com/acme/local-plugin",
		"broken":       "example.com/acme/missing-plugin",
	}
	if err := writePluginSet(originalSet); err != nil {
		t.Fatal(err)
	}

	if err := pluginUnlink.RunE(pluginUnlink, []string{"local-plugin"}); err == nil {
		t.Fatal("unlink succeeded while another registered plugin could not be resolved")
	}
	links, err := readPluginLinks()
	if err != nil || links["local-plugin"].Path != pluginDir {
		t.Fatalf("plugin links after failed unlink = %#v, %v", links, err)
	}
	set, err := readPluginSet()
	if err != nil || len(set) != len(originalSet) || set["local-plugin"] != originalSet["local-plugin"] {
		t.Fatalf("plugin set after failed unlink = %#v, %v", set, err)
	}
	version, found, err := moduleRequirement("example.com/acme/local-plugin")
	if err != nil || !found || version != "v0.0.0" {
		t.Fatalf("local module requirement after failed unlink = %q, %t, %v", version, found, err)
	}
	workspace, err := os.ReadFile(filepath.Join(root, "go.work"))
	if err != nil || !strings.Contains(string(workspace), pluginDir) {
		t.Fatalf("local module workspace after failed unlink = %q, %v", workspace, err)
	}
}

func TestPluginUnlinkRejectsDirectoriesOutsideLemmegoProjects(t *testing.T) {
	chdirForTest(t, t.TempDir())
	err := pluginUnlink.RunE(pluginUnlink, []string{"billing"})
	if err == nil || !strings.Contains(err.Error(), "this does not appear to be a Lemmego project directory") {
		t.Fatalf("plugin unlink outside a project returned %v", err)
	}
}
