// Package plugin defines the manifest shared by Lemmego plugins, applications,
// and the Lemmego marketplace.
package plugin

import (
	"fmt"
	"net/mail"
	"regexp"
	"strings"

	"golang.org/x/mod/module"
	"golang.org/x/mod/semver"
)

// ManifestSchemaVersion is the current JSON manifest schema version.
const ManifestSchemaVersion = 2

const (
	KindIntegration   = "integration"
	KindFeatureModule = "feature-module"
)

var (
	pluginIDPattern   = regexp.MustCompile(`^[a-z][a-z0-9-]{1,62}$`)
	capabilityPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._:-]{0,127}$`)
)

// Manifest describes a compiled Go plugin and the capabilities it contributes
// to an application. The Go module version is supplied by Go's version tags,
// not duplicated in this manifest.
type Manifest struct {
	Schema              int        `json:"schema"`
	ID                  string     `json:"id"`
	Kind                string     `json:"kind,omitempty"`
	Name                string     `json:"name"`
	Description         string     `json:"description,omitempty"`
	Developer           string     `json:"developer"`
	DeveloperEmail      string     `json:"developerEmail"`
	GoModule            string     `json:"goModule"`
	MinFrameworkVersion string     `json:"minFrameworkVersion"`
	Capabilities        []string   `json:"capabilities,omitempty"`
	Requires            []string   `json:"requires,omitempty"`
	RequiresAny         [][]string `json:"requiresAny,omitempty"`
	OptionalRequires    []string   `json:"optionalRequires,omitempty"`
	After               []string   `json:"after,omitempty"`
}

// Validate checks the manifest's stable identity and metadata fields.
func (m Manifest) Validate() error {
	if m.Schema != 1 && m.Schema != ManifestSchemaVersion {
		return fmt.Errorf("unsupported plugin manifest schema %d", m.Schema)
	}
	if m.Schema < 2 && len(m.RequiresAny) > 0 {
		return fmt.Errorf("plugin manifest requiresAny needs schema 2")
	}
	if !pluginIDPattern.MatchString(m.ID) {
		return fmt.Errorf("plugin id must be a lowercase slug of 2-63 letters, digits, or hyphens")
	}
	if m.Kind != "" && m.Kind != KindIntegration && m.Kind != KindFeatureModule {
		return fmt.Errorf("plugin kind must be %q or %q", KindIntegration, KindFeatureModule)
	}
	if strings.TrimSpace(m.Name) == "" || strings.TrimSpace(m.Developer) == "" || strings.TrimSpace(m.DeveloperEmail) == "" || strings.TrimSpace(m.GoModule) == "" || strings.TrimSpace(m.MinFrameworkVersion) == "" {
		return fmt.Errorf("plugin manifest requires name, developer, developerEmail, goModule, and minFrameworkVersion")
	}
	if err := module.CheckPath(m.GoModule); err != nil {
		return fmt.Errorf("goModule is not a valid Go module path: %w", err)
	}
	if !semver.IsValid(m.MinFrameworkVersion) {
		return fmt.Errorf("minFrameworkVersion must be a semantic Go module version such as v0.2.3")
	}
	address, err := mail.ParseAddress(m.DeveloperEmail)
	if err != nil || address.Address != strings.TrimSpace(m.DeveloperEmail) {
		return fmt.Errorf("developerEmail must be a valid email address")
	}
	if len(m.RequiresAny) > 0 && semver.Compare(m.MinFrameworkVersion, "v0.2.8") < 0 {
		return fmt.Errorf("plugin manifest requiresAny needs Lemmego v0.2.8 or newer")
	}
	if err := validateCapabilities("capabilities", m.Capabilities); err != nil {
		return err
	}
	if err := validateCapabilities("requires", m.Requires); err != nil {
		return err
	}
	if err := validateCapabilityAlternatives(m.Requires, m.OptionalRequires, m.RequiresAny); err != nil {
		return err
	}
	if err := validateCapabilities("optionalRequires", m.OptionalRequires); err != nil {
		return err
	}
	if err := validateUnique("after", m.After, pluginIDPattern); err != nil {
		return err
	}
	for _, id := range m.After {
		if id == m.ID {
			return fmt.Errorf("plugin %q cannot run after itself", m.ID)
		}
	}
	return nil
}

func validateCapabilityAlternatives(required, optional []string, groups [][]string) error {
	seen := make(map[string]int)
	for index, group := range groups {
		if len(group) == 0 {
			return fmt.Errorf("plugin manifest requiresAny group %d must contain at least one capability", index+1)
		}
		if err := validateCapabilities("requiresAny", group); err != nil {
			return err
		}
		for _, capability := range group {
			if containsCapability(required, capability) {
				return fmt.Errorf("plugin manifest capability %q in requiresAny also appears in requires", capability)
			}
			if containsCapability(optional, capability) {
				return fmt.Errorf("plugin manifest capability %q in requiresAny also appears in optionalRequires", capability)
			}
			if previous, exists := seen[capability]; exists {
				return fmt.Errorf("plugin manifest requiresAny capability %q appears in groups %d and %d", capability, previous, index+1)
			}
			seen[capability] = index + 1
		}
	}
	return nil
}

func containsCapability(capabilities []string, target string) bool {
	for _, capability := range capabilities {
		if capability == target {
			return true
		}
	}
	return false
}

// EffectiveKind returns the declared plugin kind, defaulting older manifests
// to an integration provider.
func (m Manifest) EffectiveKind() string {
	if m.Kind == "" {
		return KindIntegration
	}
	return m.Kind
}

// ValidateModule confirms that the manifest names the module declared by the
// plugin's go.mod file.
func (m Manifest) ValidateModule(modulePath string) error {
	if modulePath != m.GoModule {
		return fmt.Errorf("plugin manifest module %q does not match go.mod module %q", m.GoModule, modulePath)
	}
	return nil
}

// CompatibleWithFramework reports whether the application framework version
// satisfies the plugin's declared minimum.
func (m Manifest) CompatibleWithFramework(version string) error {
	if !semver.IsValid(version) {
		return fmt.Errorf("cannot determine the application's Lemmego version from go.mod")
	}
	if semver.Compare(version, m.MinFrameworkVersion) < 0 {
		return fmt.Errorf("plugin %q requires Lemmego %s or newer; this application pins %s", m.ID, m.MinFrameworkVersion, version)
	}
	return nil
}

func validateCapabilities(field string, values []string) error {
	return validateUnique(field, values, capabilityPattern)
}

func validateUnique(field string, values []string, pattern *regexp.Regexp) error {
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		if !pattern.MatchString(value) {
			return fmt.Errorf("plugin manifest %s contains invalid value %q", field, value)
		}
		if _, exists := seen[value]; exists {
			return fmt.Errorf("plugin manifest %s contains duplicate value %q", field, value)
		}
		seen[value] = struct{}{}
	}
	return nil
}
