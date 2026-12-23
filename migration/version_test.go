package migration

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A migration's version is the UTC time it was made, whatever the zone of
// the machine making it.
func TestCreatedMigrationVersionsAreUTC(t *testing.T) {
	local := time.Local
	time.Local = time.FixedZone("UTC+6", 6*60*60)
	t.Cleanup(func() { time.Local = local })
	root := t.TempDir()
	t.Setenv("MIGRATIONS_DIR", root)

	before := time.Now().UTC().Truncate(time.Second)
	if err := CreateMigration("create_orders_table"); err != nil {
		t.Fatal(err)
	}
	after := time.Now().UTC()

	files, err := filepath.Glob(filepath.Join(root, "*_create_orders_table.go"))
	if err != nil || len(files) != 1 {
		t.Fatalf("files %v, %v", files, err)
	}
	stamp, _, _ := strings.Cut(filepath.Base(files[0]), "_")
	version, err := time.Parse("20060102150405", stamp)
	if err != nil {
		t.Fatal(err)
	}
	if version.Before(before) || version.After(after) {
		t.Fatalf("version %s, made between %s and %s UTC", stamp, before.Format(time.TimeOnly), after.Format(time.TimeOnly))
	}
}
