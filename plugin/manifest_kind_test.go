package plugin

import "testing"

func TestManifestKindDefaultsAndValidates(t *testing.T) {
	manifest := Manifest{Kind: ""}
	if got := manifest.EffectiveKind(); got != KindIntegration {
		t.Fatalf("EffectiveKind() = %q, want %q", got, KindIntegration)
	}
	manifest = Manifest{
		Schema: ManifestSchemaVersion, ID: "audit-trail", Name: "Audit Trail",
		Developer: "Acme", DeveloperEmail: "plugins@example.com",
		GoModule: "example.com/acme/audit-trail", MinFrameworkVersion: "v0.2.6",
	}
	for _, kind := range []string{KindIntegration, KindFeatureModule} {
		manifest.Kind = kind
		if err := manifest.Validate(); err != nil {
			t.Errorf("Validate() rejected kind %q: %v", kind, err)
		}
	}
	manifest.Kind = "unknown"
	if err := manifest.Validate(); err == nil {
		t.Fatal("Validate() accepted an unknown plugin kind")
	}
}
