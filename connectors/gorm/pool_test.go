package gormconnector

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lemmego.org/app"
	"lemmego.org/config"
	"lemmego.org/db"
)

// DB_MAX_OPEN_CONNS and the rest reach the pool. They were read by nothing
// until db.Config, so an application sized its pool in configuration and ran
// on database/sql's unlimited default.
func TestThePoolSettingsAreApplied(t *testing.T) {
	for _, useGPA := range []bool{false, true} {
		t.Run(map[bool]string{false: "without GPA", true: "with GPA"}[useGPA], func(t *testing.T) {
			a := app.Configure(app.WithEnv(map[string]string{
				"DB_DRIVER":            "sqlite",
				"DB_DATABASE":          filepath.Join(t.TempDir(), "pool.sqlite"),
				"DB_MAX_OPEN_CONNS":    "7",
				"DB_MAX_IDLE_CONNS":    "2",
				"DB_CONN_MAX_LIFETIME": "1m",
			}))
			p := &Provider{UseGPA: useGPA}
			a.WithProviders([]app.Provider{p})
			if err := a.Boot(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = p.Shutdown(context.Background()) })

			cfg := app.Get[*db.Config](a)
			if got := cfg.Connections[cfg.Default].ConnMaxLifetime; got != time.Minute {
				t.Errorf("ConnMaxLifetime = %v", got)
			}
			conn, ok := db.Resolve(a)
			if !ok {
				t.Fatal("no connection registered")
			}
			if got := conn.SQLDB().Stats().MaxOpenConnections; got != 7 {
				t.Errorf("MaxOpenConnections = %d, want 7 from DB_MAX_OPEN_CONNS", got)
			}
		})
	}
}

// A connection the provider names but nobody configured is a problem found
// before anything opens, not a failure halfway through boot.
func TestAnUnconfiguredConnectionIsAConfigurationProblem(t *testing.T) {
	a := app.Configure(app.WithEnv(map[string]string{"DB_DRIVER": "sqlite", "DB_DATABASE": ":memory:"}))
	a.WithProviders([]app.Provider{&Provider{Connection: "analytics"}})
	err := a.Boot()
	var problems config.Problems
	if !errors.As(err, &problems) || !strings.Contains(err.Error(), `"analytics"`) {
		t.Fatalf("Boot() = %v, want a configuration problem naming the analytics connection", err)
	}
}
