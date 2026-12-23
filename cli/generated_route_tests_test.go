package cli

import (
	"strings"
	"testing"
)

// A generated project's route tests migrate their scratch database, so they
// have to import the package that registers the migrations, as cmd/app does.
// They did not: on Postgres and MySQL WithScratchDB refused to run with no
// migrations registered, and on SQLite the test passed against an empty
// database.
func TestGeneratedRouteTestsRegisterTheMigrations(t *testing.T) {
	for _, driver := range []SQLDriver{SQLSQLite, SQLLibSQL, SQLMySQL, SQLPostgres} {
		t.Run(string(driver), func(t *testing.T) {
			cfg := ProjectConfig{Name: "migrated" + string(driver), ModuleName: "example.com/migrated",
				Preset: PresetMVC, SQLDriver: driver, ORM: OrmLemmego, EnableAuth: true}
			root := scaffoldContractProject(t, cfg)
			const migrations = `_ "example.com/migrated/internal/migrations"`
			if !strings.Contains(readGenerated(t, root, "cmd/app/main.go"), migrations) {
				t.Fatalf("cmd/app/main.go does not import %s; the test below checks against it", migrations)
			}
			if !strings.Contains(readGenerated(t, root, "internal/routes/routes_test.go"), migrations) {
				t.Errorf("internal/routes/routes_test.go does not import %s, so its scratch database has nothing to migrate", migrations)
			}
		})
	}
}
