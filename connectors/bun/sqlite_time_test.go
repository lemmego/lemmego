package bunconnector

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/uptrace/bun"
	"lemmego.org/gpa"
	"lemmego.org/migration"
)

// The SQLite driver hands a DATETIME back as a time.Time only when the
// column's declared type is exactly DATE, DATETIME or TIMESTAMP, and the
// schema builder declared the scaffold's timestamps DATETIME(6). Bun parses
// the text itself, so this holds either way; it is here beside GORM's, which
// did not, so that the two connectors are held to the same contract.
func TestBunReadsASQLiteTimestampBackAsTime(t *testing.T) {
	db, err := NewBunConnection(gpa.Config{Driver: "sqlite", Database: filepath.Join(t.TempDir(), "times.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()

	ddl := migration.CreateFor("sqlite", "stamps", func(t *migration.Table) {
		t.BigIncrements("id").Primary()
		t.DateTime("created_at", 6).Nullable()
	}).Build()
	if _, err := db.ExecContext(ctx, ddl); err != nil {
		t.Fatal(err)
	}

	type stamp struct {
		bun.BaseModel `bun:"table:stamps"`
		ID            uint64    `bun:"id,pk,autoincrement"`
		CreatedAt     time.Time `bun:"created_at"`
	}
	at := time.Date(2026, 12, 25, 9, 30, 15, 123456000, time.UTC)
	if _, err := db.NewInsert().Model(&stamp{CreatedAt: at}).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	var got stamp
	if err := db.NewSelect().Model(&got).Limit(1).Scan(ctx); err != nil {
		t.Fatalf("reading the row back: %v", err)
	}
	if !got.CreatedAt.Equal(at) {
		t.Fatalf("created_at read back as %v, want %v", got.CreatedAt, at)
	}
}
