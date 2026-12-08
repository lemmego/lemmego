package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const installTestModule = "example.com/acme/billing"
const installTestVersion = "v1" + ".2.3"

func TestPluginAddInstallsGoModuleByDefault(t *testing.T) {
	root, pluginDir, goModPath, zipPath := pluginInstallFixture(t)
	chdirForTest(t, root)
	installFakeGoCommand(t, pluginDir, installTestModule, installTestVersion, goModPath, zipPath)
	setPluginAddFlags(t, "", "https://marketplace.example")
	t.Setenv("GOPROXY", "https://proxy.example,direct")
	var output bytes.Buffer
	setPluginAddOutput(t, &output)

	if err := pluginAdd.RunE(pluginAdd, []string{installTestModule + "@" + installTestVersion}); err != nil {
		t.Fatalf("plugin add error = %v", err)
	}
	if !strings.Contains(output.String(), "Added billing at "+installTestVersion+".") {
		t.Fatalf("plugin add output = %q", output.String())
	}
	set, err := readPluginSet()
	if err != nil || set["billing"] != installTestModule {
		t.Fatalf("installed plugin set = %#v, %v", set, err)
	}
	goMod, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil || !strings.Contains(string(goMod), installTestModule+" "+installTestVersion) {
		t.Fatalf("go.mod after installation = %q, %v", goMod, err)
	}
}

func TestPluginAddMarketplaceSourceRejectsUnverifiedModule(t *testing.T) {
	root, pluginDir, goModPath, zipPath := pluginInstallFixture(t)
	chdirForTest(t, root)
	installFakeGoCommand(t, pluginDir, installTestModule, installTestVersion, goModPath, zipPath)
	setPluginAddFlags(t, "marketplace", "https://marketplace.example")
	oldContext := pluginAdd.Context()
	pluginAdd.SetContext(context.Background())
	t.Cleanup(func() { pluginAdd.SetContext(oldContext) })
	modHash := strings.Repeat("0", 64)
	zipBody, err := os.ReadFile(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	zipHash := sha256Hex(zipBody)
	marketplace := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/marketplace/plugin-releases/resolve" || r.URL.Query().Get("module") != installTestModule || r.URL.Query().Get("version") != installTestVersion {
			t.Errorf("unexpected approval request: %s %s", r.Method, r.URL.String())
		}
		_, _ = fmt.Fprintf(w, `{"release":{"module":%q,"version":%q,"mod_sha256":%q,"zip_sha256":%q}}`, installTestModule, installTestVersion, modHash, zipHash)
	}))
	defer marketplace.Close()
	oldClient := marketplaceHTTPClient
	marketplaceHTTPClient = marketplace.Client()
	t.Cleanup(func() { marketplaceHTTPClient = oldClient })
	setPluginAddFlags(t, "marketplace", marketplace.URL)

	err = pluginAdd.RunE(pluginAdd, []string{installTestModule + "@" + installTestVersion})
	if err == nil || !strings.Contains(err.Error(), "go.mod does not match the approved Marketplace release") {
		t.Fatalf("plugin add error = %v; want artifact verification failure", err)
	}
	if _, err := os.Stat(filepath.Join(root, ".lemmego", "plugins.json")); !os.IsNotExist(err) {
		t.Fatalf("plugin registry exists after rejected artifact: %v", err)
	}
}

func TestPluginAddMarketplaceSourceRejectsInvalidURLAndUnapprovedRelease(t *testing.T) {
	root := mcpProject(t)
	writeFixtureFile(t, filepath.Join(root, "bootstrap", "providers.go"), "package bootstrap\n// plugins.LinkedProviders()\n")
	chdirForTest(t, root)
	oldContext := pluginAdd.Context()
	pluginAdd.SetContext(context.Background())
	t.Cleanup(func() { pluginAdd.SetContext(oldContext) })

	t.Run("invalid URL", func(t *testing.T) {
		setPluginAddFlags(t, "marketplace", "http://marketplace.example")
		err := pluginAdd.RunE(pluginAdd, []string{installTestModule + "@" + installTestVersion})
		if err == nil || !strings.Contains(err.Error(), "marketplace URL must use HTTPS") {
			t.Fatalf("plugin add error = %v; want Marketplace HTTPS URL error", err)
		}
	})

	t.Run("unapproved release", func(t *testing.T) {
		marketplace := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.NotFound(w, r)
		}))
		defer marketplace.Close()
		oldClient := marketplaceHTTPClient
		marketplaceHTTPClient = marketplace.Client()
		t.Cleanup(func() { marketplaceHTTPClient = oldClient })
		setPluginAddFlags(t, "marketplace", marketplace.URL)
		err := pluginAdd.RunE(pluginAdd, []string{installTestModule + "@" + installTestVersion})
		if err == nil || !strings.Contains(err.Error(), "is not approved") {
			t.Fatalf("plugin add error = %v; want Marketplace approval error", err)
		}
	})
}

func pluginInstallFixture(t *testing.T) (root, pluginDir, goModPath, zipPath string) {
	t.Helper()
	root = mcpProject(t)
	writeFixtureFile(t, filepath.Join(root, "bootstrap", "providers.go"), "package bootstrap\n// plugins.LinkedProviders()\n")
	pluginDir = filepath.Join(root, "module-cache", "billing")
	manifest, err := json.Marshal(PluginManifest{
		Schema: 1, ID: "billing", Name: "Billing", Developer: "Acme", DeveloperEmail: "plugins@example.com",
		GoModule: installTestModule, MinFrameworkVersion: "v0" + ".1.0",
	})
	if err != nil {
		t.Fatal(err)
	}
	writeFixtureFile(t, filepath.Join(pluginDir, pluginManifestName), string(manifest))
	goModPath = filepath.Join(pluginDir, "go.mod")
	writeFixtureFile(t, goModPath, "module "+installTestModule+"\n\ngo 1.27\n")
	zipPath = filepath.Join(pluginDir, "billing.zip")
	writeFixtureFile(t, zipPath, "downloaded plugin archive")
	return root, pluginDir, goModPath, zipPath
}

func installFakeGoCommand(t *testing.T, pluginDir, module, version, goModPath, zipPath string) {
	t.Helper()
	binDir := t.TempDir()
	goName := "go"
	if runtime.GOOS == "windows" {
		goName += ".exe"
	}
	fakeSource := filepath.Join(binDir, "fake_go.go")
	fakeBinary := filepath.Join(binDir, goName)
	writeFixtureFile(t, fakeSource, `package main
import (
    "encoding/json"
    "fmt"
    "os"
)
func main() {
    args := os.Args[1:]
    switch {
    case len(args) >= 3 && args[0] == "mod" && args[1] == "download" && args[2] == "-json":
        _ = json.NewEncoder(os.Stdout).Encode(map[string]string{
            "Dir": os.Getenv("LEMMEGO_FAKE_PLUGIN_DIR"),
            "Version": os.Getenv("LEMMEGO_FAKE_PLUGIN_VERSION"),
            "GoMod": os.Getenv("LEMMEGO_FAKE_PLUGIN_GOMOD"),
            "Zip": os.Getenv("LEMMEGO_FAKE_PLUGIN_ZIP"),
        })
    case len(args) >= 1 && args[0] == "get":
        file, err := os.OpenFile("go.mod", os.O_APPEND|os.O_WRONLY, 0)
        if err != nil { fmt.Fprintln(os.Stderr, err); os.Exit(2) }
        _, err = fmt.Fprintf(file, "\nrequire %s %s\n", os.Getenv("LEMMEGO_FAKE_PLUGIN_MODULE"), os.Getenv("LEMMEGO_FAKE_PLUGIN_VERSION"))
        if closeErr := file.Close(); err == nil { err = closeErr }
        if err != nil { fmt.Fprintln(os.Stderr, err); os.Exit(2) }
    case len(args) >= 3 && args[0] == "list" && args[1] == "-m" && args[2] == "-json":
        _ = json.NewEncoder(os.Stdout).Encode(map[string]string{
            "Dir": os.Getenv("LEMMEGO_FAKE_PLUGIN_DIR"),
            "Version": os.Getenv("LEMMEGO_FAKE_PLUGIN_VERSION"),
        })
    case len(args) >= 3 && args[0] == "mod" && args[1] == "edit" && args[2] == "-json":
        fmt.Print("{\"Require\":[{\"Path\":\"lemmego.org\",\"Version\":\"v0.1.0\"}]}\n")
    default:
        fmt.Fprintln(os.Stderr, "unexpected fake go command", args)
        os.Exit(2)
    }
}
`)
	goBinary, err := exec.LookPath("go")
	if err != nil {
		t.Fatal(err)
	}
	build := exec.Command(goBinary, "build", "-o", fakeBinary, fakeSource)
	build.Dir = binDir
	build.Env = append(os.Environ(), "GOWORK=off")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build fake go command: %v\n%s", err, output)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("LEMMEGO_FAKE_PLUGIN_DIR", pluginDir)
	t.Setenv("LEMMEGO_FAKE_PLUGIN_MODULE", module)
	t.Setenv("LEMMEGO_FAKE_PLUGIN_VERSION", version)
	t.Setenv("LEMMEGO_FAKE_PLUGIN_GOMOD", goModPath)
	t.Setenv("LEMMEGO_FAKE_PLUGIN_ZIP", zipPath)
}

func setPluginAddFlags(t *testing.T, source, marketplace string) {
	t.Helper()
	oldSource, _ := pluginAdd.Flags().GetString("source")
	oldMarketplace, _ := pluginAdd.Flags().GetString("marketplace")
	t.Cleanup(func() {
		_ = pluginAdd.Flags().Set("source", oldSource)
		_ = pluginAdd.Flags().Set("marketplace", oldMarketplace)
	})
	if source != "" {
		if err := pluginAdd.Flags().Set("source", source); err != nil {
			t.Fatal(err)
		}
	}
	if err := pluginAdd.Flags().Set("marketplace", marketplace); err != nil {
		t.Fatal(err)
	}
}

func setPluginAddOutput(t *testing.T, output io.Writer) {
	t.Helper()
	oldOutput := pluginAdd.OutOrStdout()
	pluginAdd.SetOut(output)
	t.Cleanup(func() { pluginAdd.SetOut(oldOutput) })
}
