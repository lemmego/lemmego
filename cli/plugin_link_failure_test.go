package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// linkFailureProject is a Lemmego project with a valid local plugin checkout,
// ready for a link that a test then makes fail at one particular step.
func linkFailureProject(t *testing.T, pluginGoMod string) (root, pluginDir string) {
	t.Helper()
	root = mcpProject(t)
	chdirForTest(t, root)
	writeFixtureFile(t, filepath.Join(root, "bootstrap", "providers.go"), "package bootstrap\n// plugins.LinkedProviders()\n")
	pluginDir = filepath.Join(root, "local-plugin")
	manifest := PluginManifest{
		Schema: 1, ID: "local-plugin", Name: "Local Plugin", Developer: "Acme", DeveloperEmail: "plugins@example.com",
		GoModule: "example.com/acme/local-plugin", MinFrameworkVersion: "v0" + ".1.0",
	}
	data, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	writeFixtureFile(t, filepath.Join(pluginDir, pluginManifestName), string(data))
	if pluginGoMod == "" {
		pluginGoMod = "module " + manifest.GoModule + "\n\ngo 1.27\n"
	}
	writeFixtureFile(t, filepath.Join(pluginDir, "go.mod"), pluginGoMod)
	return root, pluginDir
}

func assertLinkStateUnchanged(t *testing.T, root string, goMod []byte) {
	t.Helper()
	got, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil || string(got) != string(goMod) {
		t.Fatalf("go.mod after failed command = %q, %v; want %q", got, err, goMod)
	}
	links, err := readPluginLinks()
	if err != nil || len(links) != 0 {
		t.Fatalf("plugin links after failed command = %#v, %v", links, err)
	}
	set, err := readPluginSet()
	if err != nil || len(set) != 0 {
		t.Fatalf("plugin set after failed command = %#v, %v", set, err)
	}
}

func makeReadOnlyDir(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	if probe, err := os.CreateTemp(dir, "probe-*"); err == nil {
		_ = probe.Close()
		_ = os.Remove(probe.Name())
		t.Skip("directory permissions are not enforced for this user")
	}
}

func TestPluginLinkRollsBackEachFailedStep(t *testing.T) {
	for _, test := range []struct {
		name        string
		pluginGoMod string
		prepare     func(t *testing.T, root string)
		want        string
	}{
		{
			name: "workspace cannot be updated",
			prepare: func(t *testing.T, root string) {
				writeFixtureFile(t, filepath.Join(root, "go.work"), "not a workspace file\n")
			},
			want: "adding the application module to go.work",
		},
		{
			name:        "plugin module cannot join the workspace",
			pluginGoMod: "module example.com/acme/local-plugin\n\ngo 1.27\n\nnot a directive\n",
			want:        "adding local module to Go workspace",
		},
		{
			name: "plugin links cannot be written",
			prepare: func(t *testing.T, root string) {
				makeReadOnlyDir(t, filepath.Join(root, ".lemmego"))
			},
			want: "permission denied",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			root, pluginDir := linkFailureProject(t, test.pluginGoMod)
			if test.prepare != nil {
				test.prepare(t, root)
			}
			goMod, err := os.ReadFile(filepath.Join(root, "go.mod"))
			if err != nil {
				t.Fatal(err)
			}
			workspace, workspaceErr := os.ReadFile(filepath.Join(root, "go.work"))

			err = pluginLink.RunE(pluginLink, []string{pluginDir})
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("plugin link error = %v; want it to mention %q", err, test.want)
			}
			assertLinkStateUnchanged(t, root, goMod)
			gotWorkspace, gotErr := os.ReadFile(filepath.Join(root, "go.work"))
			if os.IsNotExist(workspaceErr) != os.IsNotExist(gotErr) || string(gotWorkspace) != string(workspace) {
				t.Fatalf("go.work after failed link = %q, %v; want %q, %v", gotWorkspace, gotErr, workspace, workspaceErr)
			}
		})
	}
}

func TestPluginLinkStopsBeforeChangesWhenStateCannotBeCaptured(t *testing.T) {
	root, pluginDir := linkFailureProject(t, "")
	if err := os.Mkdir(filepath.Join(root, "go.work"), 0o755); err != nil {
		t.Fatal(err)
	}
	goMod, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	if err := pluginLink.RunE(pluginLink, []string{pluginDir}); err == nil {
		t.Fatal("plugin link succeeded although go.work could not be snapshotted")
	}
	assertLinkStateUnchanged(t, root, goMod)
}

// unlinkFailureProject links the local plugin successfully, so each test
// starts from the state a real unlink would see.
func unlinkFailureProject(t *testing.T) (root, pluginDir string) {
	t.Helper()
	root, pluginDir = linkFailureProject(t, "")
	if err := pluginLink.RunE(pluginLink, []string{pluginDir}); err != nil {
		t.Fatal(err)
	}
	return root, pluginDir
}

func snapshotProjectFiles(t *testing.T, root string) map[string]string {
	t.Helper()
	files := map[string]string{}
	for _, name := range []string{"go.mod", "go.work", ".lemmego/plugins.json", ".lemmego/plugins.local.json"} {
		data, err := os.ReadFile(filepath.Join(root, name))
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		files[name] = string(data)
	}
	return files
}

func TestPluginUnlinkRollsBackEachFailedStep(t *testing.T) {
	for _, test := range []struct {
		name    string
		prepare func(t *testing.T, root string)
		want    string
	}{
		{
			name: "workspace cannot be edited",
			prepare: func(t *testing.T, root string) {
				writeFixtureFile(t, filepath.Join(root, "go.work"), "not a workspace file\n")
			},
			want: "removing local Go workspace module",
		},
		{
			name: "previous requirement cannot be restored",
			prepare: func(t *testing.T, root string) {
				links, err := readPluginLinks()
				if err != nil {
					t.Fatal(err)
				}
				link := links["local-plugin"]
				link.HadPrevious, link.PreviousVersion = true, "v1 corrupt"
				links["local-plugin"] = link
				if err := writePluginLinks(links); err != nil {
					t.Fatal(err)
				}
			},
			want: "restoring plugin module requirement",
		},
		{
			name: "plugin set cannot be written",
			prepare: func(t *testing.T, root string) {
				makeReadOnlyDir(t, filepath.Join(root, ".lemmego"))
			},
			want: "permission denied",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			root, _ := unlinkFailureProject(t)
			test.prepare(t, root)
			before := snapshotProjectFiles(t, root)

			err := pluginUnlink.RunE(pluginUnlink, []string{"local-plugin"})
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("plugin unlink error = %v; want it to mention %q", err, test.want)
			}
			after := snapshotProjectFiles(t, root)
			for name, content := range before {
				if after[name] != content {
					t.Errorf("%s after failed unlink = %q; want %q", name, after[name], content)
				}
			}
		})
	}
}

func TestPluginUnlinkStopsBeforeChangesWhenStateCannotBeCaptured(t *testing.T) {
	root, _ := unlinkFailureProject(t)
	if err := os.Remove(filepath.Join(root, "go.sum")); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "go.work.sum"), 0o755); err != nil {
		t.Fatal(err)
	}
	before := snapshotProjectFiles(t, root)
	if err := pluginUnlink.RunE(pluginUnlink, []string{"local-plugin"}); err == nil {
		t.Fatal("plugin unlink succeeded although go.work.sum could not be snapshotted")
	}
	if after := snapshotProjectFiles(t, root); after[".lemmego/plugins.local.json"] != before[".lemmego/plugins.local.json"] {
		t.Fatalf("plugin links changed although unlink stopped before acting: %q", after[".lemmego/plugins.local.json"])
	}
}

func TestPluginUnlinkFallsBackToTheLocalManifestForAnUnregisteredModule(t *testing.T) {
	root, pluginDir := unlinkFailureProject(t)
	if err := writePluginSet(map[string]string{}); err != nil {
		t.Fatal(err)
	}
	if err := pluginUnlink.RunE(pluginUnlink, []string{"local-plugin"}); err != nil {
		t.Fatalf("unlink using the local manifest: %v", err)
	}
	if _, found, err := moduleRequirement("example.com/acme/local-plugin"); err != nil || found {
		t.Fatalf("plugin requirement after unlink exists=%t, err=%v", found, err)
	}
	workspace, err := os.ReadFile(filepath.Join(root, "go.work"))
	if err != nil || strings.Contains(string(workspace), pluginDir) {
		t.Fatalf("go.work after unlink = %q, %v", workspace, err)
	}
}

func TestPluginUnlinkRefusesAnUnregisteredModuleWithoutItsCheckout(t *testing.T) {
	root, pluginDir := unlinkFailureProject(t)
	if err := writePluginSet(map[string]string{}); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(pluginDir); err != nil {
		t.Fatal(err)
	}
	before := snapshotProjectFiles(t, root)
	err := pluginUnlink.RunE(pluginUnlink, []string{"local-plugin"})
	if err == nil || !strings.Contains(err.Error(), "local checkout is unavailable") {
		t.Fatalf("unlink without module or checkout returned %v", err)
	}
	if after := snapshotProjectFiles(t, root); after["go.mod"] != before["go.mod"] {
		t.Fatalf("go.mod changed although unlink refused: %q", after["go.mod"])
	}
}

func TestFileSnapshotsReportUnreadableAndUnrestorablePaths(t *testing.T) {
	root := t.TempDir()
	notADirectory := filepath.Join(root, "file")
	writeFixtureFile(t, notADirectory, "x")
	if _, err := captureFileSnapshot(filepath.Join(notADirectory, "child")); err == nil {
		t.Error("snapshot below a regular file did not report its stat error")
	}
	if _, err := captureFileSnapshot(root); err == nil {
		t.Error("snapshot of a directory did not report its read error")
	}

	missing := filepath.Join(root, "missing")
	snapshot, err := captureFileSnapshot(missing)
	if err != nil || snapshot.exists {
		t.Fatalf("snapshot of a missing file = %#v, %v", snapshot, err)
	}
	writeFixtureFile(t, filepath.Join(missing, "occupied"), "x")
	if err := snapshot.Restore(); err == nil {
		t.Error("restoring absence over a non-empty directory did not report its error")
	}
}

func TestSyncLinkedPluginsRequiresTheApplicationsLemmegoVersion(t *testing.T) {
	for _, test := range []struct {
		name  string
		goMod string
		want  string
	}{
		{name: "no requirement", goMod: "module example.com/app\n\ngo 1.27\n", want: "cannot determine the application's Lemmego version"},
		{name: "unreadable go.mod", goMod: "module example.com/app\n\nnot a directive\n", want: "reading application module requirements"},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, pluginDir := linkFailureProject(t, "")
			if err := writePluginSet(map[string]string{"local-plugin": "example.com/acme/local-plugin"}); err != nil {
				t.Fatal(err)
			}
			if err := writePluginLinks(map[string]localPluginLink{"local-plugin": {Path: pluginDir}}); err != nil {
				t.Fatal(err)
			}
			writeFixtureFile(t, "go.mod", test.goMod)
			if err := syncLinkedPlugins(); err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("sync error = %v; want it to mention %q", err, test.want)
			}
		})
	}
}
