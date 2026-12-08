package plugin

import (
	"strings"
	"testing"
)

func validManifest() Manifest {
	return Manifest{
		Schema: ManifestSchemaVersion, ID: "inventory-sync", Name: "Inventory Sync",
		Developer: "Example Developer", DeveloperEmail: "dev@example.com",
		GoModule: "github.com/example/inventory-sync", MinFrameworkVersion: "v0.2.5",
	}
}

func TestManifestValidateAcceptsValidMetadata(t *testing.T) {
	manifest := validManifest()
	manifest.Capabilities = []string{"crm.customer-sync"}
	manifest.Requires = []string{"persistence:orm", "module:search"}
	manifest.OptionalRequires = []string{"queue:redis"}
	manifest.After = []string{"catalog"}
	if err := manifest.Validate(); err != nil {
		t.Fatalf("Validate() error = %v", err)
	}
}

func TestManifestValidateRejectsInvalidMetadata(t *testing.T) {
	tests := []struct {
		name    string
		change  func(*Manifest)
		message string
	}{
		{"schema", func(m *Manifest) { m.Schema++ }, "unsupported plugin manifest schema"},
		{"id", func(m *Manifest) { m.ID = "UpperCase" }, "plugin id"},
		{"required fields", func(m *Manifest) { m.Name = " " }, "requires name"},
		{"module path", func(m *Manifest) { m.GoModule = "not a module" }, "valid Go module path"},
		{"framework version", func(m *Manifest) { m.MinFrameworkVersion = "latest" }, "minFrameworkVersion"},
		{"email", func(m *Manifest) { m.DeveloperEmail = "not-an-email" }, "valid email"},
		{"email display name", func(m *Manifest) { m.DeveloperEmail = "Developer <dev@example.com>" }, "valid email"},
		{"capability syntax", func(m *Manifest) { m.Capabilities = []string{"bad/capability"} }, "invalid value"},
		{"capability duplicate", func(m *Manifest) { m.Capabilities = []string{"search", "search"} }, "duplicate value"},
		{"required capability duplicate", func(m *Manifest) { m.Requires = []string{"auth", "auth"} }, "duplicate value"},
		{"optional capability syntax", func(m *Manifest) { m.OptionalRequires = []string{"bad/capability"} }, "invalid value"},
		{"after syntax", func(m *Manifest) { m.After = []string{"UpperCase"} }, "invalid value"},
		{"after duplicate", func(m *Manifest) { m.After = []string{"catalog", "catalog"} }, "duplicate value"},
		{"after self", func(m *Manifest) { m.After = []string{"inventory-sync"} }, "cannot run after itself"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			manifest := validManifest()
			test.change(&manifest)
			err := manifest.Validate()
			if err == nil || !strings.Contains(err.Error(), test.message) {
				t.Fatalf("Validate() error = %v, want message containing %q", err, test.message)
			}
		})
	}
}

func TestManifestValidateModule(t *testing.T) {
	manifest := validManifest()
	if err := manifest.ValidateModule(manifest.GoModule); err != nil {
		t.Fatalf("ValidateModule() error = %v", err)
	}
	if err := manifest.ValidateModule("example.com/other"); err == nil {
		t.Fatal("ValidateModule() accepted a different module path")
	}
}

func TestManifestCompatibleWithFramework(t *testing.T) {
	manifest := validManifest()
	for _, version := range []string{schemaTwoFrameworkVersion, "v0" + ".3.0"} {
		if err := manifest.CompatibleWithFramework(version); err != nil {
			t.Errorf("CompatibleWithFramework(%q) error = %v", version, err)
		}
	}
	if err := manifest.CompatibleWithFramework("v0.2.4"); err == nil {
		t.Fatal("CompatibleWithFramework() accepted a version below the minimum")
	}
	if err := manifest.CompatibleWithFramework("development"); err == nil {
		t.Fatal("CompatibleWithFramework() accepted an invalid framework version")
	}
}
