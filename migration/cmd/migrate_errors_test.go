package cmd

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

// sliceValue is the part of pflag's slice flags these tests need.
type sliceValue interface{ Replace([]string) error }

// captureOutput collects what fn prints; the lifecycle commands report through
// stdout rather than returning errors.
func captureOutput(t *testing.T, fn func()) string {
	t.Helper()
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	previous := os.Stdout
	os.Stdout = write
	defer func() { os.Stdout = previous }()
	fn()
	if err := write.Close(); err != nil {
		t.Fatal(err)
	}
	out, err := io.ReadAll(read)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

// setFlags sets the package-level command's flags and restores them, so one
// test's database cannot leak into the next.
func setFlags(t *testing.T, cmd *cobra.Command, values map[string]string) {
	t.Helper()
	for name, value := range values {
		flag := cmd.Flags().Lookup(name)
		if flag == nil {
			t.Fatalf("%s has no --%s flag", cmd.Use, name)
		}
		if slice, ok := flag.Value.(sliceValue); ok {
			if err := slice.Replace([]string{value}); err != nil {
				t.Fatal(err)
			}
		} else if err := flag.Value.Set(value); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		for name := range values {
			flag := cmd.Flags().Lookup(name)
			if slice, ok := flag.Value.(sliceValue); ok {
				_ = slice.Replace(nil)
			} else {
				_ = flag.Value.Set(flag.DefValue)
			}
		}
	})
}

func clearDatabaseEnvironment(t *testing.T) {
	t.Helper()
	for _, name := range []string{"DB_DRIVER", "DATABASE_URL", "DATABASE_URL_UNPOOLED", "DB_URL", "DB_HOST", "DB_PORT", "DB_USERNAME", "DB_PASSWORD", "DB_DATABASE", "DB_PARAMS", "DB_SSLMODE"} {
		t.Setenv(name, "")
	}
}

// runLifecycle runs a lifecycle command the way the CLI does and returns what
// it printed together with any returned error.
func runLifecycle(t *testing.T, cmd *cobra.Command) (string, error) {
	t.Helper()
	var err error
	out := captureOutput(t, func() {
		if cmd.RunE != nil {
			err = cmd.RunE(cmd, nil)
			return
		}
		cmd.Run(cmd, nil)
	})
	return out, err
}

func TestLifecycleCommandsReportConfigurationErrorsBeforeConnecting(t *testing.T) {
	for _, test := range []struct {
		name  string
		flags map[string]string
		want  string
	}{
		{name: "no driver", flags: map[string]string{"driver": ""}, want: "driver is required"},
		// The host defaults to localhost, as it does for the application;
		// nothing defaults a Postgres role.
		{name: "no connection details", flags: map[string]string{"driver": "postgres", "dsn": ""}, want: "DB Username is required"},
	} {
		for _, cmd := range []*cobra.Command{migrateUpCmd, migrateDownCmd, migrateStatusCmd, migrateFreshCmd} {
			t.Run(test.name+"/"+cmd.Use, func(t *testing.T) {
				clearDatabaseEnvironment(t)
				setFlags(t, cmd, test.flags)
				out, err := runLifecycle(t, cmd)
				if err != nil {
					out += err.Error()
				}
				if !strings.Contains(out, test.want) {
					t.Fatalf("%s reported %q, want %q", cmd.Use, out, test.want)
				}
			})
		}
	}
}

func TestLifecycleCommandsRefuseAnUnknownMigrationPath(t *testing.T) {
	for _, cmd := range []*cobra.Command{migrateUpCmd, migrateDownCmd, migrateStatusCmd, migrateFreshCmd} {
		t.Run(cmd.Use, func(t *testing.T) {
			clearDatabaseEnvironment(t)
			setFlags(t, cmd, map[string]string{
				"driver": "sqlite", "dsn": filepath.Join(t.TempDir(), "unknown-path.db"), "path": "no_such_migration_path",
			})
			out, err := runLifecycle(t, cmd)
			if err != nil {
				out += err.Error()
			}
			if !strings.Contains(strings.ToLower(out), "unable to select migration paths") {
				t.Fatalf("%s with an unknown path reported %q", cmd.Use, out)
			}
		})
	}
}

func TestStatusCommandReportsAgainstARealDatabase(t *testing.T) {
	clearDatabaseEnvironment(t)
	setFlags(t, migrateStatusCmd, map[string]string{"driver": "sqlite", "dsn": filepath.Join(t.TempDir(), "status.db")})
	out, err := runLifecycle(t, migrateStatusCmd)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "Unable to") {
		t.Fatalf("status against an empty database reported a failure:\n%s", out)
	}
}

func TestCreateCommandRequiresAName(t *testing.T) {
	if out := captureOutput(t, func() { migrateCreateCmd.Run(migrateCreateCmd, nil) }); !strings.Contains(out, "Migration name is required") {
		t.Fatalf("create without a name printed %q", out)
	}
}
