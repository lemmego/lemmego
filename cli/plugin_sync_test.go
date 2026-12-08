package cli

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOrderPluginsRespectsDependenciesAndRejectsInvalidGraphs(t *testing.T) {
	manifests := map[string]PluginManifest{
		"base":      {ID: "base"},
		"billing":   {ID: "billing", After: []string{"base"}},
		"reporting": {ID: "reporting", After: []string{"billing"}},
	}
	ordered, err := orderPlugins([]string{"reporting", "billing", "base"}, manifests)
	if err != nil || strings.Join(ordered, ",") != "base,billing,reporting" {
		t.Fatalf("orderPlugins = %v, %v", ordered, err)
	}
	if _, err := orderPlugins([]string{"billing"}, map[string]PluginManifest{"billing": {ID: "billing", After: []string{"missing"}}}); err == nil || !strings.Contains(err.Error(), "not linked") {
		t.Fatalf("missing dependency returned %v", err)
	}
	cycle := map[string]PluginManifest{
		"first":  {ID: "first", After: []string{"second"}},
		"second": {ID: "second", After: []string{"first"}},
	}
	if _, err := orderPlugins([]string{"first", "second"}, cycle); err == nil || !strings.Contains(err.Error(), "dependency cycle") {
		t.Fatalf("dependency cycle returned %v", err)
	}
}

func TestSyncLinkedPluginsGeneratesProvidersAndFiltersMissingCapabilities(t *testing.T) {
	root := mcpProject(t)
	chdirForTest(t, root)
	writeFixtureFile(t, filepath.Join(root, "go.mod"), "module example.com/app\n\ngo 1.27\n\nrequire lemmego.org v0.2.8\n")
	writeFixtureFile(t, filepath.Join(root, "bootstrap", "providers.go"), "package bootstrap\n// plugins.LinkedProviders()\n")
	writeFixtureFile(t, filepath.Join(root, ".lemmego", "project.json"), `{"schema":1,"capabilities":["host:database","persistence:orm","queue:database"]}`)

	plugins := map[string]PluginManifest{
		"base": {
			Schema: 1, ID: "base", Name: "Base", Developer: "Acme", DeveloperEmail: "plugins@example.com",
			GoModule: "example.com/acme/base", MinFrameworkVersion: "v0" + ".1.0", Capabilities: []string{"feature:billing"},
		},
		"consumer": {
			Schema: 2, ID: "consumer", Name: "Consumer", Developer: "Acme", DeveloperEmail: "plugins@example.com",
			GoModule: "example.com/acme/consumer", MinFrameworkVersion: "v0" + ".2.8", Requires: []string{"feature:billing"},
			RequiresAny: [][]string{{"persistence:orm", "persistence:gorm"}, {"queue:redis", "queue:database"}}, OptionalRequires: []string{"feature:mail"}, After: []string{"base"},
		},
		"unavailable": {
			Schema: 1, ID: "unavailable", Name: "Unavailable", Developer: "Acme", DeveloperEmail: "plugins@example.com",
			GoModule: "example.com/acme/unavailable", MinFrameworkVersion: "v0" + ".1.0", Requires: []string{"host:missing"},
		},
	}
	set := make(map[string]string, len(plugins))
	links := make(map[string]localPluginLink, len(plugins))
	for id, manifest := range plugins {
		pluginDir := filepath.Join(root, "plugins", id)
		if err := os.MkdirAll(pluginDir, 0o755); err != nil {
			t.Fatal(err)
		}
		manifestJSON, err := json.Marshal(manifest)
		if err != nil {
			t.Fatal(err)
		}
		writeFixtureFile(t, filepath.Join(pluginDir, pluginManifestName), string(manifestJSON))
		writeFixtureFile(t, filepath.Join(pluginDir, "go.mod"), "module "+manifest.GoModule+"\n\ngo 1.27\n")
		set[id] = manifest.GoModule
		links[id] = localPluginLink{Path: pluginDir}
	}
	if err := writePluginSet(set); err != nil {
		t.Fatal(err)
	}
	if err := writePluginLinks(links); err != nil {
		t.Fatal(err)
	}
	if err := syncLinkedPlugins(); err != nil {
		t.Fatal(err)
	}
	generated, err := os.ReadFile(filepath.Join(root, "internal", "plugins", "linked_plugins.go"))
	if err != nil {
		t.Fatal(err)
	}
	source := string(generated)
	if strings.Index(source, "example.com/acme/base") > strings.Index(source, "example.com/acme/consumer") {
		t.Fatalf("providers are not emitted in dependency order:\n%s", source)
	}
	if strings.Contains(source, "example.com/acme/unavailable") {
		t.Fatalf("plugin with an unavailable required capability was included:\n%s", source)
	}
	if !strings.Contains(source, "example.com/acme/consumer") {
		t.Fatalf("plugin with one available alternative capability was excluded:\n%s", source)
	}
	for _, declaration := range []string{"func LinkedModulePlugins() []host.Plugin", "func LinkedModuleRegistry() (*modules.Registry, error)"} {
		if !strings.Contains(source, declaration) {
			t.Errorf("generated plugin wiring is missing %q:\n%s", declaration, source)
		}
	}
}

func TestSyncLinkedPluginsSkipsPluginRequiringNewerFramework(t *testing.T) {
	root := mcpProject(t)
	chdirForTest(t, root)
	writeFixtureFile(t, filepath.Join(root, "bootstrap", "providers.go"), "package bootstrap\n// plugins.LinkedProviders()\n")
	pluginDir := filepath.Join(root, "plugins", "new-framework")
	manifest := PluginManifest{
		Schema: 1, ID: "new-framework", Name: "New Framework", Developer: "Acme", DeveloperEmail: "plugins@example.com",
		GoModule: "example.com/acme/new-framework", MinFrameworkVersion: "v0" + ".2.9",
	}
	data, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	writeFixtureFile(t, filepath.Join(pluginDir, pluginManifestName), string(data))
	writeFixtureFile(t, filepath.Join(pluginDir, "go.mod"), "module "+manifest.GoModule+"\n\ngo 1.27\n")
	if err = writePluginSet(map[string]string{manifest.ID: manifest.GoModule}); err != nil {
		t.Fatal(err)
	}
	if err = writePluginLinks(map[string]localPluginLink{manifest.ID: {Path: pluginDir}}); err != nil {
		t.Fatal(err)
	}

	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	previousStderr := os.Stderr
	os.Stderr = write
	defer func() { os.Stderr = previousStderr }()
	if err = syncLinkedPlugins(); err != nil {
		_ = write.Close()
		t.Fatal(err)
	}
	if err = write.Close(); err != nil {
		t.Fatal(err)
	}
	warning, err := io.ReadAll(read)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(warning), "requires Lemmego v0.2.9 or newer") {
		t.Fatalf("missing framework compatibility warning: %s", warning)
	}
	generated, err := os.ReadFile(filepath.Join(root, "internal", "plugins", "linked_plugins.go"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(generated), manifest.GoModule) {
		t.Fatalf("incompatible plugin was included in generated provider wiring:\n%s", generated)
	}
}

func TestSyncLinkedPluginsExcludesPluginWhenNoAlternativeCapabilityIsAvailable(t *testing.T) {
	root := mcpProject(t)
	chdirForTest(t, root)
	writeFixtureFile(t, filepath.Join(root, "bootstrap", "providers.go"), "package bootstrap\n// plugins.LinkedProviders()\n")
	writeFixtureFile(t, filepath.Join(root, ".lemmego", "project.json"), `{"schema":1,"capabilities":["persistence:orm"]}`)
	pluginDir := filepath.Join(root, "plugins", "multi-adapter")
	manifest := PluginManifest{
		Schema: 2, ID: "multi-adapter", Name: "Multi Adapter", Developer: "Acme", DeveloperEmail: "plugins@example.com",
		GoModule: "example.com/acme/multi-adapter", MinFrameworkVersion: "v0" + ".2.8",
		RequiresAny: [][]string{{"queue:redis", "queue:database"}},
	}
	data, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	writeFixtureFile(t, filepath.Join(pluginDir, pluginManifestName), string(data))
	writeFixtureFile(t, filepath.Join(pluginDir, "go.mod"), "module "+manifest.GoModule+"\n\ngo 1.27\n")
	if err = writePluginSet(map[string]string{manifest.ID: manifest.GoModule}); err != nil {
		t.Fatal(err)
	}
	if err = writePluginLinks(map[string]localPluginLink{manifest.ID: {Path: pluginDir}}); err != nil {
		t.Fatal(err)
	}
	if err = syncLinkedPlugins(); err != nil {
		t.Fatal(err)
	}
	source, err := os.ReadFile(filepath.Join(root, "internal", "plugins", "linked_plugins.go"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(source), manifest.GoModule) {
		t.Fatalf("plugin with no available alternative capability was included:\n%s", source)
	}
}

func TestRequireLinkedPluginHookExplainsMissingBootstrap(t *testing.T) {
	chdirForTest(t, t.TempDir())
	if err := requireLinkedPluginHook(); err == nil || !strings.Contains(err.Error(), "reading bootstrap/providers.go") {
		t.Fatalf("missing providers file returned %v", err)
	}
	writeFixtureFile(t, "bootstrap/providers.go", "package bootstrap\nfunc LoadProviders() {}\n")
	if err := requireLinkedPluginHook(); err == nil || !strings.Contains(err.Error(), "predates plugin provider wiring") {
		t.Fatalf("providers without plugin hook returned %v", err)
	}
}
