package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPluginNewPromptsAndScaffoldsProviderModule(t *testing.T) {
	root := mcpProject(t)
	chdirForTest(t, root)
	input := strings.Join([]string{
		"Audit trail", "Acme", "plugins@example.com", "example.com/acme/audit-trail", "v0" + ".2.8",
		"audit:events", "host:database", "host:mail", "base-plugin", "persistence:orm,persistence:gorm",
	}, "\n") + "\n"
	var output bytes.Buffer
	pluginNew.SetIn(strings.NewReader(input))
	pluginNew.SetOut(&output)
	t.Cleanup(func() {
		pluginNew.SetIn(nil)
		pluginNew.SetOut(nil)
	})
	if err := pluginNew.RunE(pluginNew, []string{"audit-trail"}); err != nil {
		t.Fatal(err)
	}
	pluginDir := filepath.Join(root, "plugins", "audit-trail")
	data, err := os.ReadFile(filepath.Join(pluginDir, pluginManifestName))
	if err != nil {
		t.Fatal(err)
	}
	var manifest PluginManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.Schema != 2 || manifest.ID != "audit-trail" || manifest.Name != "Audit trail" || strings.Join(manifest.Capabilities, ",") != "audit:events" || strings.Join(manifest.Requires, ",") != "host:database" || strings.Join(manifest.OptionalRequires, ",") != "host:mail" || strings.Join(manifest.After, ",") != "base-plugin" || len(manifest.RequiresAny) != 1 || strings.Join(manifest.RequiresAny[0], ",") != "persistence:orm,persistence:gorm" {
		t.Fatalf("scaffolded manifest = %#v", manifest)
	}
	provider, err := os.ReadFile(filepath.Join(pluginDir, "provider.go"))
	if err != nil || !strings.Contains(string(provider), "package audittrail") || !strings.Contains(string(provider), "func New() app.Provider") {
		t.Fatalf("scaffolded provider = %q, %v", provider, err)
	}
	if got, err := readGoModulePath(pluginDir); err != nil || got != "example.com/acme/audit-trail" {
		t.Fatalf("scaffolded module path = %q, %v", got, err)
	}
	if !strings.Contains(output.String(), "Created plugins/audit-trail") {
		t.Fatalf("scaffold output = %q", output.String())
	}
}

func TestPluginNewRejectsInvalidManifestBeforeWritingFiles(t *testing.T) {
	root := mcpProject(t)
	chdirForTest(t, root)
	input := "Bad\nAcme\nnot an email\nexample.com/acme/bad\nv0" + ".2.0\n\n\n\n\n"
	pluginNew.SetIn(strings.NewReader(input))
	t.Cleanup(func() { pluginNew.SetIn(nil) })
	if err := pluginNew.RunE(pluginNew, []string{"bad-plugin"}); err == nil || !strings.Contains(err.Error(), "valid email") {
		t.Fatalf("invalid manifest returned %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "plugins", "bad-plugin")); !os.IsNotExist(err) {
		t.Fatalf("invalid plugin left a directory behind: %v", err)
	}
}

func TestPluginNewScaffoldsFeatureModuleContract(t *testing.T) {
	root := mcpProject(t)
	chdirForTest(t, root)
	if err := pluginNew.Flags().Set("kind", "feature-module"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pluginNew.Flags().Set("kind", "integration") })
	input := "Audit trail\nAcme\nplugins@example.com\nexample.com/acme/audit-trail\nv0.2.6\n\n\n\n\n"
	pluginNew.SetIn(strings.NewReader(input))
	t.Cleanup(func() { pluginNew.SetIn(nil) })
	if err := pluginNew.RunE(pluginNew, []string{"audit-trail"}); err != nil {
		t.Fatal(err)
	}
	pluginDir := filepath.Join(root, "plugins", "audit-trail")
	manifestData, err := os.ReadFile(filepath.Join(pluginDir, pluginManifestName))
	if err != nil {
		t.Fatal(err)
	}
	var manifest PluginManifest
	if err = json.Unmarshal(manifestData, &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.Kind != "feature-module" {
		t.Fatalf("scaffolded kind = %q", manifest.Kind)
	}
	provider, err := os.ReadFile(filepath.Join(pluginDir, "provider.go"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"host.Plugin", "Module() modules.Module", `Name: "audit_trail"`} {
		if !strings.Contains(string(provider), want) {
			t.Errorf("feature module provider is missing %q:\n%s", want, provider)
		}
	}
}
