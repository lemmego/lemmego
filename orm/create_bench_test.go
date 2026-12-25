package orm

import (
	"context"
	"database/sql"
	"testing"
	"time"
)

type benchStamped struct {
	ID        int64 `orm:"primaryKey;autoIncrement"`
	Body      string
	CreatedAt time.Time
	UpdatedAt time.Time
}

func (benchStamped) TableName() string { return "bench_stamped" }

// BenchmarkWriteCreateStamped inserts a row whose CreatedAt and UpdatedAt the
// ORM stamps, the write path that reads the clock.
func BenchmarkWriteCreateStamped(b *testing.B) {
	sqlDB, err := sql.Open("sqlite3_counting", ":memory:")
	if err != nil {
		b.Fatal(err)
	}
	sqlDB.SetMaxOpenConns(1)
	defer sqlDB.Close()
	if _, err := sqlDB.Exec(`CREATE TABLE bench_stamped (id INTEGER PRIMARY KEY AUTOINCREMENT, body TEXT, created_at DATETIME, updated_at DATETIME)`); err != nil {
		b.Fatal(err)
	}
	db := Open(sqlDB, SQLite())
	ctx := context.Background()
	b.ReportAllocs()
	for b.Loop() {
		if _, err := db.Model[benchStamped]().Create(ctx, &benchStamped{Body: "x"}); err != nil {
			b.Fatal(err)
		}
	}
}
