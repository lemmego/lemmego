package cmd

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"lemmego.org/migration"
)

// up, down and fresh bound their run by MIGRATION_TIMEOUT, --timeout wins
// for one run, and a duration without a unit is refused rather than guessed.
func TestMigrateCommandsTakeTheirTimeoutFromTheEnvironmentOrTheFlag(t *testing.T) {
	for _, cmd := range []*cobra.Command{migrateUpCmd, migrateDownCmd, migrateFreshCmd} {
		t.Run(cmd.Use, func(t *testing.T) {
			clearDatabaseEnvironment(t)
			dsn := filepath.Join(t.TempDir(), "timeout.db")
			setFlags(t, cmd, map[string]string{"driver": "sqlite", "dsn": dsn})
			t.Cleanup(func() { migration.GetMigrator().SetTimeout(migration.DefaultTimeout) })

			t.Setenv("MIGRATION_TIMEOUT", "45s")
			if out, err := runLifecycle(t, cmd); err != nil || strings.Contains(out, "Unable") {
				t.Fatalf("%s failed: %v\n%s", cmd.Use, err, out)
			}
			if got := migration.GetMigrator().Timeout(); got != 45*time.Second {
				t.Fatalf("MIGRATION_TIMEOUT=45s gave a %s timeout", got)
			}

			setFlags(t, cmd, map[string]string{"timeout": "0"})
			if out, err := runLifecycle(t, cmd); err != nil || strings.Contains(out, "Unable") {
				t.Fatalf("%s --timeout 0 failed: %v\n%s", cmd.Use, err, out)
			}
			if got := migration.GetMigrator().Timeout(); got != 0 {
				t.Fatalf("--timeout 0 gave a %s timeout over MIGRATION_TIMEOUT", got)
			}
		})
	}

	t.Run("bare number", func(t *testing.T) {
		clearDatabaseEnvironment(t)
		setFlags(t, migrateUpCmd, map[string]string{"driver": "sqlite", "dsn": filepath.Join(t.TempDir(), "bare.db")})
		t.Setenv("MIGRATION_TIMEOUT", "30")
		out, err := runLifecycle(t, migrateUpCmd)
		if err == nil && !strings.Contains(out, "MIGRATION_TIMEOUT") {
			t.Fatalf("MIGRATION_TIMEOUT=30 was accepted:\n%s", out)
		}
	})
}
