package gormconnector

import (
	"path/filepath"
	"testing"
	"time"

	"lemmego.org/gpa"
	"lemmego.org/migration"
)

// The SQLite driver hands a DATETIME back as a time.Time only when the
// column's declared type is exactly DATE, DATETIME or TIMESTAMP; a column the
// schema builder declared DATETIME(6) came back as text, and GORM refused to
// scan it: "storing string into *time.Time". The scaffolded users table
// declares created_at that way, so a generated GORM application on SQLite
// could not read back a user it had just stored.
func TestGormReadsASQLiteTimestampBackAsTime(t *testing.T) {
	connection, err := NewGormConnection(gpa.Config{
		Driver: "sqlite", Database: filepath.Join(t.TempDir(), "times.db"),
		Options: map[string]any{"gorm": map[string]any{"log_level": "silent"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := connection.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()

	ddl := migration.CreateFor("sqlite", "stamps", func(t *migration.Table) {
		t.BigIncrements("id").Primary()
		t.DateTime("created_at", 6).Nullable()
	}).Build()
	if err := connection.Exec(ddl).Error; err != nil {
		t.Fatal(err)
	}

	type stamp struct {
		ID        uint64
		CreatedAt time.Time
	}
	at := time.Date(2026, 12, 25, 9, 30, 15, 123456000, time.UTC)
	if err := connection.Table("stamps").Create(&stamp{CreatedAt: at}).Error; err != nil {
		t.Fatal(err)
	}
	var got stamp
	if err := connection.Table("stamps").First(&got).Error; err != nil {
		t.Fatalf("reading the row back: %v", err)
	}
	if !got.CreatedAt.Equal(at) {
		t.Fatalf("created_at read back as %v, want %v", got.CreatedAt, at)
	}
}
