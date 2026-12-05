package cli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSyncFrontendWritesOnlyChangedManifests(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	packageDir := filepath.Join(root, "module")
	if err := os.MkdirAll(filepath.Join(packageDir, "frontend"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(packageDir, "frontend", "Page.tsx"), []byte("export default function Page() {}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(packageDir, frontendManifestName), []byte(`{"schema":1,"id":"module","framework":"react","pages":{"module/Page":"frontend/Page.tsx"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	old := runCommand
	t.Cleanup(func() { runCommand = old })
	runCommand = func(_ string, command string, args ...string) ([]byte, error) {
		if command != "go" || len(args) == 0 || args[0] != "list" {
			t.Fatalf("unexpected discovery command %s %v", command, args)
		}
		return []byte(`{"ImportPath":"example.test/module","Dir":"` + filepath.ToSlash(packageDir) + `"}`), nil
	}
	if err := syncFrontend(); err != nil {
		t.Fatalf("syncFrontend: %v", err)
	}
	outputPath := filepath.Join(root, frontendGeneratedPath)
	first, err := os.ReadFile(outputPath)
	if err != nil || !strings.Contains(string(first), `"id": "module"`) {
		t.Fatalf("generated manifest = %s, %v", first, err)
	}
	if err := syncFrontend(); err != nil {
		t.Fatalf("second syncFrontend: %v", err)
	}
	second, err := os.ReadFile(outputPath)
	if err != nil || string(first) != string(second) {
		t.Fatalf("idempotent manifest changed: %v", err)
	}
}

func TestFrontendSyncReportsDiscoveryAndManifestErrors(t *testing.T) {
	old := runCommand
	t.Cleanup(func() { runCommand = old })
	runCommand = func(string, string, ...string) ([]byte, error) {
		return nil, errors.New("go list failed")
	}
	if err := syncFrontend(); err == nil || !strings.Contains(err.Error(), "discovering Go packages") {
		t.Fatalf("discovery error = %v", err)
	}
	if _, err := decodeFrontendPackages([]byte("{")); err == nil {
		t.Fatal("malformed package stream was accepted")
	}
	if err := validateFrontendManifest(frontendManifest{Schema: 1, ID: "module", Framework: "solid"}, t.TempDir()); err == nil {
		t.Fatal("unsupported frontend framework was accepted")
	}
	if _, err := buildFrontendManifest([]frontendPackage{{ImportPath: "std", Standard: true}}); err != nil {
		t.Fatalf("standard package should be skipped: %v", err)
	}
}

func TestFrontendDiscoveryHelpersRecognizeProjectInputs(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	if hasLemmegoFrontendPackage() || hasFrontendManifestFiles() {
		t.Fatal("empty project unexpectedly has frontend contributions")
	}
	if err := os.WriteFile("package.json", []byte(`{"dependencies":{"@lemmego/vite":"1.0.0"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if !hasLemmegoFrontendPackage() {
		t.Fatal("package.json contribution was not detected")
	}
	if err := os.MkdirAll("module", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join("module", frontendManifestName), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !hasFrontendManifestFiles() {
		t.Fatal("module manifest was not detected")
	}
	// With a project but no frontend markers, this is an intentional no-op.
	if err := os.Remove("package.json"); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join("module", frontendManifestName)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("go.mod", []byte("module example.test/app\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir("cmd", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join("cmd", "app"), 0o755); err != nil {
		t.Fatal(err)
	}
	syncFrontendIfProject()
}
