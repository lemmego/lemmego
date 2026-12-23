package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidateDestinationRejectsUnsafePaths(t *testing.T) {
	for _, dirname := range []string{"", ".", "..", "../outside", "/tmp/project"} {
		if _, err := validateDestination(dirname); err == nil {
			t.Errorf("expected %q to be rejected", dirname)
		}
	}
}

func TestValidateDestinationContentsDetectsHiddenFiles(t *testing.T) {
	root := t.TempDir()
	destination := filepath.Join(root, "project")
	if err := os.Mkdir(destination, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(destination, ".gitignore"), nil, 0644); err != nil {
		t.Fatal(err)
	}

	if _, err := validateDestinationContents(destination); err == nil {
		t.Fatal("expected hidden file to make destination non-empty")
	}
}

func TestValidateDestinationRejectsSymlink(t *testing.T) {
	root := t.TempDir()
	link := filepath.Join(root, "project")
	if err := os.Symlink(root, link); err != nil {
		t.Fatal(err)
	}
	oldWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(oldWD)
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}

	if _, err := validateDestination("project"); err == nil {
		t.Fatal("expected symlink destination to be rejected")
	}
}

// The CLI generates from the scaffold in its own binary and nothing else. It
// once downloaded a scaffold from another repository into
// ~/.cache/lemmego/scaffold and preferred that copy, and kept the code, the
// cache-clean command and LEMMEGO_SCAFFOLD_SOURCE after it stopped reading
// it. A scaffold left in that directory changes nothing, and the command is
// gone.
func TestTheScaffoldComesFromTheBinaryAlone(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	cached := filepath.Join(home, ".cache", "lemmego", "scaffold", "_scaffold")
	embedded, err := scaffoldEmbedFS.ReadFile("_scaffold/base/Makefile")
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{"base", "stubs"} {
		if err := os.MkdirAll(filepath.Join(cached, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(cached, "base", "Makefile"), []byte("cached:\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cached, "stubs", "versions.json"), []byte(`{"lemmego.org":"v0.0.1"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	root := t.TempDir()
	if err := ScaffoldProject(ProjectConfig{
		Name: "app", ModuleName: "example.com/app", Preset: PresetMVC,
		Frontend: FrontendGoTemplates, ORM: OrmLemmego, SQLDriver: SQLSQLite,
	}, root); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(root, "Makefile")); err != nil || string(got) != string(embedded) {
		t.Errorf("the project's Makefile is not the embedded one (%v):\n%s", err, got)
	}
	if goMod, _ := os.ReadFile(filepath.Join(root, "go.mod")); strings.Contains(string(goMod), "v0.0.1") {
		t.Errorf("go.mod took the cached pin:\n%s", goMod)
	}

	registerOnce.Do(registerCommands)
	for _, command := range rootCmd.Commands() {
		if command.Name() == "cache-clean" {
			t.Error("lemmego still has a cache-clean command, and there is no cache to clean")
		}
	}
}
