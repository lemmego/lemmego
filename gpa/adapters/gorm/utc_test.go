package gpagorm

import (
	"testing"
	"time"

	"lemmego.org/gpa"
)

// GORM stamps CreatedAt and UpdatedAt with its NowFunc, which is local time
// unless the connection says otherwise. A timestamp column without a zone
// stores that as its wall clock and hands it back as UTC, so every stamp was
// off by the zone offset of the machine that wrote it.
func TestProviderStampsTimestampsInUTC(t *testing.T) {
	provider, err := NewProvider(gpa.Config{Driver: "sqlite", Database: ":memory:"})
	if err != nil {
		t.Fatal(err)
	}
	defer provider.Close()

	if loc := provider.db.Config.NowFunc().Location(); loc != time.UTC {
		t.Fatalf("GORM stamps timestamps in %v, want UTC", loc)
	}
}
