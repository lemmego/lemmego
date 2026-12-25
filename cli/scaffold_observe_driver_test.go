package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestObserveIsWiredByTheConnectorItself: a project with observe and the
// Lemmego ORM gives the connector Observe: true, for every database, and
// carries no driver file of its own. The file it used to carry was a chain
// of per-driver branches, and libSQL once had none, which emitted
// observe.Wrap() with no argument and did not compile.
func TestObserveIsWiredByTheConnectorItself(t *testing.T) {
	for _, driver := range []SQLDriver{SQLSQLite, SQLMySQL, SQLPostgres, SQLLibSQL} {
		t.Run(string(driver), func(t *testing.T) {
			dir := scaffoldForContract(t, ProjectConfig{
				ModuleName: "example.com/observe/" + string(driver),
				Preset:     PresetMVC,
				SQLDriver:  driver,
				Modules:    []Module{"observe"},
			})
			providers := readGenerated(t, dir, "bootstrap/providers.go")
			if !strings.Contains(providers, "Observe: true,") {
				t.Errorf("the connector is not given Observe: true:\n%s", providers)
			}
			if strings.Contains(providers, "ObservedDriver") {
				t.Error("providers.go still names a driver of the project's own")
			}
			if _, err := os.Stat(filepath.Join(dir, "internal", "plugins", "observe_driver.go")); !os.IsNotExist(err) {
				t.Errorf("internal/plugins/observe_driver.go was generated (%v)", err)
			}
		})
	}
}

// TestAProjectHasNoErrorMapOfItsOwn: errors are answered by the built-in
// error pages, so the scaffold writes no errmap.go and the bundle sets no
// ErrMap.
func TestAProjectHasNoErrorMapOfItsOwn(t *testing.T) {
	dir := scaffoldForContract(t, ProjectConfig{
		ModuleName: "example.com/errmap", Preset: PresetMVC, Frontend: FrontendGoTemplates,
	})
	if _, err := os.Stat(filepath.Join(dir, "bootstrap", "errmap.go")); !os.IsNotExist(err) {
		t.Errorf("bootstrap/errmap.go was generated (%v)", err)
	}
	if strings.Contains(readGenerated(t, dir, "bootstrap/app.go"), "ErrMap") {
		t.Error("the bundle still sets an ErrMap")
	}
	for _, page := range []string{"401", "403", "404", "419", "500"} {
		if _, err := os.Stat(filepath.Join(dir, "templates", page+".page.gohtml")); err != nil {
			t.Errorf("the %s page the built-in error map renders is missing: %v", page, err)
		}
	}
}
