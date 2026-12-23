package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The scaffold Makefile's test target told users to export
// APPTEST_POSTGRES_DSN, and warned that database tests would skip without it.
// Nothing reads that variable: apptest's scratch databases come from the
// application's own configuration, .env.test under a test binary, and fail
// rather than skip when the server is down. The target now says that, and
// warns only when there is no .env.test for a project on a database server.
func TestScaffoldMakefileTestTargetNamesTheConfigurationTestsRead(t *testing.T) {
	makefile, err := scaffoldEmbedFS.ReadFile("_scaffold/base/Makefile")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(makefile), "APPTEST_") {
		t.Error("the Makefile names an APPTEST_ variable; apptest reads none — its scratch databases come from .env.test")
	}

	makeBin, err := exec.LookPath("make")
	if err != nil {
		t.Skip("no make on PATH")
	}
	// A go that only says it ran, so the target's own output is all there is.
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "go"), []byte("#!/bin/sh\necho go \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name    string
		env     string
		envTest bool
		note    bool
	}{
		{"postgres without .env.test", "DB_DRIVER=postgres\n", false, true},
		{"mysql without .env.test", "DB_DRIVER='mysql'\n", false, true},
		{"postgres with .env.test", "DB_DRIVER=postgres\n", true, false},
		{"sqlite", "DB_DRIVER=sqlite\n", false, false},
		{"no database", "APP_NAME=x\n", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			files := map[string]string{"Makefile": string(makefile), ".env": tc.env}
			if tc.envTest {
				files[".env.test"] = tc.env
			}
			for name, body := range files {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			cmd := exec.Command(makeBin, "-s", "test")
			cmd.Dir = dir
			cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("make test: %v\n%s", err, out)
			}
			if !strings.Contains(string(out), "go test ./...") {
				t.Errorf("make test did not run go test:\n%s", out)
			}
			noted := strings.Contains(string(out), "no .env.test")
			if noted != tc.note {
				t.Errorf("note printed %v, want %v:\n%s", noted, tc.note, out)
			}
			if tc.note && !strings.Contains(string(out), "cp .env .env.test") {
				t.Errorf("the note does not say how to make a .env.test:\n%s", out)
			}
		})
	}
}
