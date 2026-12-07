package cli

import (
	"archive/zip"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestPackagePluginCreatesDeterministicTrackedArchive(t *testing.T) {
	root, pluginDir := committedPluginFixture(t)
	chdirForTest(t, root)

	archive, digest, err := packagePlugin(pluginDir, "artifacts/billing.zip", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(digest) != 64 {
		t.Fatalf("SHA-256 digest has length %d: %q", len(digest), digest)
	}
	reader, err := zip.OpenReader(archive)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	var names []string
	for _, file := range reader.File {
		names = append(names, file.Name)
	}
	want := []string{"README.md", "go.mod", "lemmego.plugin.json", "provider.go"}
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Fatalf("archive entries = %v; want %v", names, want)
	}
	if _, _, err := packagePlugin(pluginDir, archive, false); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("packaging over an existing archive returned %v", err)
	}
	if _, digestAgain, err := packagePlugin(pluginDir, "artifacts/second.zip", false); err != nil || digestAgain != digest {
		t.Fatalf("second package digest = %q, %v; want %q", digestAgain, err, digest)
	}
}

func TestPackagePluginRejectsDirtySensitiveAndLinkedSources(t *testing.T) {
	t.Run("dirty tracked source", func(t *testing.T) {
		root, pluginDir := committedPluginFixture(t)
		chdirForTest(t, root)
		if err := os.WriteFile(filepath.Join(pluginDir, "README.md"), []byte("edited\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, _, err := packagePlugin(pluginDir, "out.zip", false); err == nil || !strings.Contains(err.Error(), "uncommitted") {
			t.Fatalf("dirty plugin package returned %v", err)
		}
	})

	t.Run("tracked secret path", func(t *testing.T) {
		root, pluginDir := committedPluginFixture(t)
		chdirForTest(t, root)
		if err := os.WriteFile(filepath.Join(pluginDir, ".env.production"), []byte("secret"), 0o600); err != nil {
			t.Fatal(err)
		}
		gitFixture(t, root, "add", "plugins/billing/.env.production")
		gitFixture(t, root, "commit", "-m", "add secret file")
		if _, _, err := packagePlugin(pluginDir, "out.zip", false); err == nil || !strings.Contains(err.Error(), "sensitive") {
			t.Fatalf("secret plugin package returned %v", err)
		}
	})

	t.Run("tracked symlink", func(t *testing.T) {
		root, pluginDir := committedPluginFixture(t)
		chdirForTest(t, root)
		target := filepath.Join(root, "target.txt")
		if err := os.WriteFile(target, []byte("outside"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(pluginDir, "link.txt")); err != nil {
			t.Fatal(err)
		}
		gitFixture(t, root, "add", "plugins/billing/link.txt")
		gitFixture(t, root, "commit", "-m", "add symlink")
		if _, _, err := packagePlugin(pluginDir, "out.zip", false); err == nil || !strings.Contains(err.Error(), "unsupported file type") {
			t.Fatalf("symlink plugin package returned %v", err)
		}
	})
}

func TestPluginArchivePathAndSensitivityRules(t *testing.T) {
	for _, name := range []string{"", "/absolute", "../escape", "a/../b", `a\\b`} {
		if err := validatePluginArchiveFileName(name); err == nil {
			t.Errorf("validatePluginArchiveFileName(%q) succeeded", name)
		}
	}
	for _, name := range []string{".env", ".env.local", "cert.pem", "private.key", "bundle.p12", "bundle.pfx"} {
		if !sensitivePluginArchiveFile(name) {
			t.Errorf("sensitivePluginArchiveFile(%q) = false", name)
		}
	}
	for _, name := range []string{".env.example", "README.md", "config/example.yaml"} {
		if sensitivePluginArchiveFile(name) {
			t.Errorf("sensitivePluginArchiveFile(%q) = true", name)
		}
	}
	if got, err := pluginArchiveOutputPath("", "billing"); err != nil || !strings.HasSuffix(got, filepath.Join(".lemmego", "plugin-artifacts", "billing.zip")) {
		t.Fatalf("default plugin archive path = %q, %v", got, err)
	}
	inside, err := pathWithin("/tmp/project", "/tmp/project/plugins/billing")
	if err != nil || !inside {
		t.Fatalf("pathWithin for child = %t, %v", inside, err)
	}
	inside, err = pathWithin("/tmp/project", "/tmp/project-sibling/file")
	if err != nil || inside {
		t.Fatalf("pathWithin for sibling = %t, %v", inside, err)
	}
	if !containsPluginArchiveFile([]pluginArchiveFile{{name: "go.mod"}}, "go.mod") || containsPluginArchiveFile(nil, "go.mod") {
		t.Fatal("containsPluginArchiveFile returned an unexpected result")
	}
}

func committedPluginFixture(t *testing.T) (string, string) {
	t.Helper()
	root := t.TempDir()
	pluginDir := filepath.Join(root, "plugins", "billing")
	if err := os.MkdirAll(pluginDir, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := PluginManifest{
		Schema: 1, ID: "billing", Name: "Billing", Developer: "Acme", DeveloperEmail: "plugins@example.com",
		GoModule: "example.com/acme/billing", MinFrameworkVersion: "v0" + ".2.0",
	}
	manifestJSON, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	writeFixtureFile(t, filepath.Join(root, "go.mod"), fmt.Sprintf("module example.com/app\n\ngo 1.27\n\nrequire lemmego.org %s\n", "v0"+".2.5"))
	writeFixtureFile(t, filepath.Join(pluginDir, pluginManifestName), string(manifestJSON)+"\n")
	writeFixtureFile(t, filepath.Join(pluginDir, "go.mod"), "module example.com/acme/billing\n\ngo 1.27\n")
	writeFixtureFile(t, filepath.Join(pluginDir, "provider.go"), "package billing\n")
	writeFixtureFile(t, filepath.Join(pluginDir, "README.md"), "# Billing\n")
	gitFixture(t, root, "init", "-q")
	gitFixture(t, root, "config", "user.email", "test@example.com")
	gitFixture(t, root, "config", "user.name", "Plugin CLI Test")
	gitFixture(t, root, "add", "go.mod", "plugins/billing")
	gitFixture(t, root, "commit", "-qm", "plugin fixture")
	return root, pluginDir
}

func writeFixtureFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func gitFixture(t *testing.T, directory string, args ...string) {
	t.Helper()
	command := exec.Command("git", args...)
	command.Dir = directory
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, output)
	}
}
