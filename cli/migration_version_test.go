package cli

import (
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
