package gormconnector

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
	"lemmego.org/gpa"
)

// GORM stamps CreatedAt and UpdatedAt with its NowFunc, which is local time
// unless the connection says otherwise. A timestamp column without a zone —
// TIMESTAMP on Postgres, DATETIME on MySQL — stores that as its wall clock
// and hands it back as UTC, so every stamp was off by the zone offset of the
// machine that wrote it.
func TestGormStampsTimestampsInUTC(t *testing.T) {
	connection, err := NewGormConnection(gpa.Config{
		Driver: "sqlite", Database: filepath.Join(t.TempDir(), "utc.db"),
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

	if loc := connection.Config.NowFunc().Location(); loc != time.UTC {
		t.Fatalf("GORM stamps timestamps in %v, want UTC", loc)
	}
}

// A DATETIME holds no zone: the MySQL driver writes a time.Time as its wall
// clock in the DSN's loc and reads one back as being in it. Local made what
// is stored depend on the machine that wrote it, and disagreed with the
// lemmego ORM's connector and apptest's scratch databases, which use UTC.
func TestGormMySQLDSNUsesUTC(t *testing.T) {
	cfg, err := mysql.ParseDSN(buildMySQLDSN(gpa.Config{Host: "db", Port: 3306, Username: "app", Password: "secret", Database: "app"}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Loc != time.UTC || !cfg.ParseTime {
		t.Fatalf("the MySQL DSN reads DATETIME in %v (parseTime %v), want UTC", cfg.Loc, cfg.ParseTime)
	}
}
