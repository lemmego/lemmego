package queue

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"

	"lemmego.org/db"
)

// A queue on an in-memory database accepts jobs and loses every one of them on
// restart, silently. The scaffold's SQLite connection carried
// "...?cache=shared&mode=memory" as its url default, and the queue prefers url
// over database while the ORM ignores url entirely — so every generated
// project ran its queue against a database that evaporated, on a different
// database from the rest of the application.
func TestInMemoryDatabaseIsReported(t *testing.T) {
	logged := captureLog(t)
	cfg := DefaultConfig()
	cfg.effective(sqliteDB("file:./storage/database.sqlite?cache=shared&mode=memory"))

	if !strings.Contains(logged.String(), "will not survive a restart") {
		t.Errorf("an in-memory queue database was not reported:\n%s", logged.String())
	}
}

func TestADurableDatabaseIsNotReported(t *testing.T) {
	logged := captureLog(t)
	cfg := DefaultConfig()
	cfg.effective(sqliteDB("file:./storage/database.sqlite"))

	if strings.Contains(logged.String(), "will not survive a restart") {
		t.Errorf("a durable database was reported as ephemeral:\n%s", logged.String())
	}
}

// The other spelling of the same thing.
func TestSharedCacheMemoryDSNIsReported(t *testing.T) {
	logged := captureLog(t)
	warnIfEphemeral("file::memory:?cache=shared")

	if !strings.Contains(logged.String(), "will not survive a restart") {
		t.Errorf(":memory: was not recognised:\n%s", logged.String())
	}
}

func sqliteDB(url string) *db.Config {
	return &db.Config{Default: "sqlite", Connections: map[string]db.ConnectionConfig{
		"sqlite": {Driver: "sqlite", URL: url, Database: "./storage/database.sqlite"},
	}}
}

func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var logged bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return &logged
}
