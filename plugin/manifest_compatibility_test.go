package plugin

import (
	"strings"
	"testing"
)

const schemaTwoFrameworkVersion = "v0" + ".2.8"

func compatibilityManifest() Manifest {
	return Manifest{
		Schema: ManifestSchemaVersion, ID: "compatibility-example", Name: "Compatibility Example",
		Developer: "Example Developer", DeveloperEmail: "dev@example.com",
		GoModule: "github.com/example/compatibility-example", MinFrameworkVersion: "v0" + ".2.5",
	}
}

func TestManifestValidateAcceptsCapabilityAlternativeGroups(t *testing.T) {
	manifest := compatibilityManifest()
	manifest.MinFrameworkVersion = schemaTwoFrameworkVersion
	manifest.RequiresAny = [][]string{{"persistence:orm", "persistence:gorm"}, {"queue:redis", "queue:database"}}
	if err := manifest.Validate(); err != nil {
		t.Fatalf("Validate() error = %v", err)
	}
}

func TestManifestSchemaTwoRequiresFrameworkVersionTwoPointEight(t *testing.T) {
	manifest := compatibilityManifest()
	manifest.Schema = 2
	manifest.MinFrameworkVersion = "v0" + ".2.7"
	manifest.RequiresAny = [][]string{{"persistence:orm", "persistence:gorm"}}
	if err := manifest.Validate(); err == nil || !strings.Contains(err.Error(), "requiresAny needs Lemmego v0.2.8 or newer") {
		t.Fatalf("Validate() error = %v, want schema 2 framework version requirement", err)
	}
}

func TestManifestValidateKeepsSchemaOneManifestsCompatible(t *testing.T) {
	manifest := compatibilityManifest()
	manifest.Schema = 1
	if err := manifest.Validate(); err != nil {
		t.Fatalf("Validate() rejected a schema 1 manifest: %v", err)
	}
	manifest.RequiresAny = [][]string{{"persistence:orm", "persistence:gorm"}}
	if err := manifest.Validate(); err == nil || !strings.Contains(err.Error(), "requiresAny needs schema 2") {
		t.Fatalf("Validate() error = %v, want schema 2 requirement", err)
	}
}

func TestManifestValidateRejectsInvalidCapabilityAlternativeGroups(t *testing.T) {
	tests := []struct {
		name     string
		groups   [][]string
		requires []string
		message  string
	}{
		{name: "empty group", groups: [][]string{{}}, message: "requiresAny group 1 must contain at least one capability"},
		{name: "invalid capability", groups: [][]string{{"persistence/orm"}}, message: "invalid value"},
		{name: "duplicate within group", groups: [][]string{{"persistence:orm", "persistence:orm"}}, message: "duplicate value"},
		{name: "required overlap", groups: [][]string{{"persistence:orm", "persistence:gorm"}}, requires: []string{"persistence:orm"}, message: "also appears in requires"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			manifest := compatibilityManifest()
			manifest.MinFrameworkVersion = "v0.2.8"
			manifest.RequiresAny = test.groups
			manifest.Requires = test.requires
			err := manifest.Validate()
			if err == nil || !strings.Contains(err.Error(), test.message) {
				t.Fatalf("Validate() error = %v, want message containing %q", err, test.message)
			}
		})
	}
}
