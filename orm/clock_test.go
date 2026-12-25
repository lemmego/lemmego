package orm

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"lemmego.org/clock"
)

type stampedNote struct {
	ID        int64 `orm:"primaryKey;autoIncrement"`
	Body      string
	CreatedAt time.Time
	UpdatedAt time.Time
	DeletedAt *time.Time
}

func (stampedNote) TableName() string { return "stamped_notes" }

// CreatedAt, UpdatedAt and DeletedAt are stamped from the clock the handle
// was opened with, so a test that freezes it knows the exact stamp.
func TestTimestampsAreStampedFromTheHandlesClock(t *testing.T) {
	sqlDB, err := sql.Open("sqlite3_counting", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { sqlDB.Close() })
	if _, err := sqlDB.Exec(`CREATE TABLE stamped_notes (id INTEGER PRIMARY KEY AUTOINCREMENT, body TEXT, created_at DATETIME, updated_at DATETIME, deleted_at DATETIME)`); err != nil {
		t.Fatal(err)
	}
	c := clock.New()
	db := Open(sqlDB, SQLite(), WithClock(c))
	ctx := context.Background()

	at := time.Date(2000, 1, 1, 9, 0, 0, 0, time.UTC)
	c.Freeze(at)
	note := &stampedNote{Body: "first"}
	if _, err := db.Model[stampedNote]().Create(ctx, note); err != nil {
		t.Fatal(err)
	}
	if !note.CreatedAt.Equal(at) || !note.UpdatedAt.Equal(at) {
		t.Fatalf("created %v / updated %v, want both %v", note.CreatedAt, note.UpdatedAt, at)
	}

	c.Travel(time.Hour)
	note.Body = "edited"
	if _, err := db.Model[stampedNote]().Update(ctx, note); err != nil {
		t.Fatal(err)
	}
	if want := at.Add(time.Hour); !note.UpdatedAt.Equal(want) || !note.CreatedAt.Equal(at) {
		t.Fatalf("after an update: created %v / updated %v, want %v / %v", note.CreatedAt, note.UpdatedAt, at, want)
	}

	c.Travel(time.Hour)
	if _, err := db.Model[stampedNote]().Delete(ctx, note); err != nil {
		t.Fatal(err)
	}
	if want := at.Add(2 * time.Hour); note.DeletedAt == nil || !note.DeletedAt.Equal(want) {
		t.Fatalf("soft delete stamped %v, want %v", note.DeletedAt, want)
	}

	other := &stampedNote{Body: "second"}
	if _, err := db.Model[stampedNote]().Create(ctx, other); err != nil {
		t.Fatal(err)
	}
	c.Travel(time.Hour)
	if _, err := db.Model[stampedNote]().Where(Eq("id", other.ID)).DeleteAll(ctx); err != nil {
		t.Fatal(err)
	}
	var deletedAt time.Time
	if err := sqlDB.QueryRow(`SELECT deleted_at FROM stamped_notes WHERE id = ?`, other.ID).Scan(&deletedAt); err != nil {
		t.Fatal(err)
	}
	if want := at.Add(3 * time.Hour); !deletedAt.Equal(want) {
		t.Fatalf("a bulk soft delete stamped %v, want %v", deletedAt, want)
	}
}
