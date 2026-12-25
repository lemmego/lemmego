package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

// `lemmego generate` and its --check run in a project and report it up to
// date when nothing is stale; outside a module they say so.
func TestGenerateCommand(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/gen\n\ngo 1.27\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, check := range []bool{false, true} {
		var out bytes.Buffer
		cmd := &cobra.Command{}
		cmd.SetOut(&out)
		if err := runGenerate(cmd, dir, check, nil); err != nil {
			t.Fatalf("check=%v: %v", check, err)
		}
		if !strings.Contains(out.String(), "up to date") {
			t.Errorf("check=%v printed %q", check, out.String())
		}
	}
	if err := runGenerate(&cobra.Command{}, dir, false, []string{"nope"}); err == nil || !strings.Contains(err.Error(), "no generator is named nope") {
		t.Errorf("an unknown generator: %v", err)
	}
	if err := runGenerate(&cobra.Command{}, t.TempDir(), true, nil); err == nil || !strings.Contains(err.Error(), "no go.mod") {
		t.Errorf("outside a module: %v", err)
	}
}

// `lemmego gen jobs` runs the jobs generator alone; in a project without
// internal/jobs it has nothing to write.
func TestGenJobsCommand(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/gen\n\ngo 1.27\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&out)
	if err := runGenerate(cmd, dir, true, []string{"jobs"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "up to date (1 generators") {
		t.Errorf("printed %q", out.String())
	}
	registerOnce.Do(registerCommands)
	if genJobsCmd.Parent() != genCmd {
		t.Error("gen jobs is not registered under gen")
	}
}
