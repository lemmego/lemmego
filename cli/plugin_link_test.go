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

func TestPluginUnlinkRejectsDirectoriesOutsideLemmegoProjects(t *testing.T) {
	chdirForTest(t, t.TempDir())
	err := pluginUnlink.RunE(pluginUnlink, []string{"billing"})
	if err == nil || !strings.Contains(err.Error(), "this does not appear to be a Lemmego project directory") {
		t.Fatalf("plugin unlink outside a project returned %v", err)
	}
}
