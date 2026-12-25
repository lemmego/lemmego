package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The signing key is crypto/rand and a line in .env; it needs nothing the
// external commands provide. Written after them, a failed `go mod tidy` —
// which ends `lemmego new` — left a project whose .env said APP_KEY= and an
// application that could sign nobody in. So it is written before any of them
// runs, whatever their outcome.
func TestNewWritesTheAppKeyBeforeAnyExternalCommand(t *testing.T) {
	root := t.TempDir()
	chdirForTest(t, root)

	previousFlags, previousNonInteractive, previousRunner := projectFlags, nonInteractive, runCommand
	t.Cleanup(func() {
		projectFlags, nonInteractive, runCommand = previousFlags, previousNonInteractive, previousRunner
	})
	projectFlags = projectFlagSet{
		Module: "github.com/example/keyed", Preset: "mvc", Frontend: "go_templates",
		ORM: "orm", Database: "sqlite", Cache: "memory", Queue: "none",
		Session: "memory", Disk: "local", Modules: "oauth2", Auth: true,
	}
	nonInteractive = true
	var ran []string
	runCommand = func(dirPath string, command string, args ...string) ([]byte, error) {
		ran = append(ran, command+" "+strings.Join(args, " "))
		env, err := os.ReadFile(filepath.Join(dirPath, ".env"))
		if err != nil {
			t.Fatalf("%s ran before .env existed: %v", command, err)
		}
		if key := appKeyValue(string(env)); key == "" {
			t.Errorf("%s %v ran while .env had no APP_KEY", command, args)
		}
		if _, err := os.Stat(filepath.Join(dirPath, "storage", "oauth", "private.key")); err != nil {
			t.Errorf("%s %v ran before the OAuth keys were written: %v", command, args, err)
		}
		return nil, nil
	}

	if err := newCmd.RunE(newCmd, []string{"keyed"}); err != nil {
		t.Fatal(err)
	}
	if len(ran) == 0 {
		t.Fatal("no external command ran, so the ordering went unchecked")
	}
}

func appKeyValue(env string) string {
	for _, line := range strings.Split(env, "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "APP_KEY="); ok {
			return strings.Trim(v, `"`)
		}
	}
	return ""
}
