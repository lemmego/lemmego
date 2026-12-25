package apptest

import (
	"testing"
	"time"

	gormconnector "lemmego.org/connectors/gorm"
	ormconnector "lemmego.org/connectors/orm"
	"lemmego.org/db"
	"lemmego.org/factory"
	"lemmego.org/fake"
)

type stampedRow struct {
	ID        int64 `orm:"primaryKey;autoIncrement" gorm:"primaryKey"`
	Body      string
	CreatedAt time.Time
	UpdatedAt time.Time
}

func (stampedRow) TableName() string { return "stamped_rows" }

var stampedRows = factory.New(func(f *fake.Faker) stampedRow { return stampedRow{Body: f.Word()} })

// The ORM and GORM connectors stamp timestamps from the App's clock, so a
// test that freezes it knows the exact stamp a write gets.
func TestConnectorsStampFromTheAppsClock(t *testing.T) {
	at := time.Date(2000, 1, 1, 9, 0, 0, 0, time.UTC)
	for name, provider := range map[string]func() Option{
		"orm":  func() Option { return WithProviders(&ormconnector.Provider{}) },
		"gorm": func() Option { return WithProviders(&gormconnector.Provider{}) },
	} {
		t.Run(name, func(t *testing.T) {
			a := New(t, WithEnv(sqliteEnv()), WithScratchSQLiteNoMigrate(), provider())
			conn, ok := db.Resolve(a.App())
			if !ok {
				t.Fatal("no db.Connection")
			}
			if _, err := conn.SQLDB().Exec(`CREATE TABLE stamped_rows (id INTEGER PRIMARY KEY AUTOINCREMENT, body TEXT, created_at DATETIME, updated_at DATETIME)`); err != nil {
				t.Fatal(err)
			}
			a.FreezeTime(at)
			row := a.Create(stampedRows)
			if !row.CreatedAt.Equal(at) || !row.UpdatedAt.Equal(at) {
				t.Fatalf("stamped %v / %v, want the frozen %v", row.CreatedAt, row.UpdatedAt, at)
			}
			var stored time.Time
			if err := conn.SQLDB().QueryRow(`SELECT created_at FROM stamped_rows WHERE id = ?`, row.ID).Scan(&stored); err != nil {
				t.Fatal(err)
			}
			if !stored.Equal(at) {
				t.Fatalf("stored created_at %v, want %v", stored, at)
			}
		})
	}
}
