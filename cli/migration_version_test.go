package cli

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A migration's version is the UTC time it was made, whatever the zone of
// the machine making it.
func TestMigrationVersionsAreUTC(t *testing.T) {
	local := time.Local
	time.Local = time.FixedZone("UTC+6", 6*60*60)
	t.Cleanup(func() { time.Local = local })

	before := time.Now().UTC().Truncate(time.Second)
	generator := NewMigrationGenerator(&MigrationConfig{TableName: "orders"})
	after := time.Now().UTC()

	version, err := time.Parse("20060102150405", generator.version)
	if err != nil {
		t.Fatal(err)
	}
	if version.Before(before) || version.After(after) {
		t.Fatalf("version %s, made between %s and %s UTC", generator.version, before.Format(time.TimeOnly), after.Format(time.TimeOnly))
	}
}

// A table generated from its name alone gets t.ID(), so it has a column: it
// was CREATE TABLE orders () before, which no database accepts.
func TestABareGeneratedTableHasAnID(t *testing.T) {
	root := t.TempDir()
	chdirForTest(t, root)
	t.Setenv("MIGRATIONS_DIR", "internal/migrations")
	if err := NewMigrationGenerator(&MigrationConfig{TableName: "orders"}).Generate(); err != nil {
		t.Fatal(err)
	}
	matches, err := filepath.Glob("internal/migrations/*_create_orders_table.go")
	if err != nil || len(matches) != 1 {
		t.Fatalf("%v, %v", matches, err)
	}
	generated := assertGoSource(t, matches[0])
	if !strings.Contains(generated, "t.ID()") || !strings.Contains(generated, `migration.Drop("orders")`) {
		t.Fatalf("the bare table has no key:\n%s", generated)
	}
}
