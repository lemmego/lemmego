package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"net/url"
)

func TestMarketplaceProxyPreservesProjectGoProxy(t *testing.T) {
	t.Setenv("GOPROXY", "https://proxy.example,direct")
	marketplace, _ := url.Parse("https://marketplace.example")
	command, err := runGoWithMarketplaceProxy(false, marketplace, "list", "-m")
	if err != nil {
		t.Fatal(err)
	}
	want := "https://marketplace.example/proxy,https://proxy.example,direct"
	if got := environmentValue(command.Env, "GOPROXY"); got != want {
		t.Fatalf("plugin GOPROXY = %q; want %q", got, want)
	}
	if got := environmentValue(command.Env, "GOWORK"); got != "off" {
		t.Fatalf("plugin GOWORK = %q; want off", got)
	}

	t.Setenv("GOPROXY", "off")
	if _, err := runGoWithMarketplaceProxy(false, marketplace, "get", "example.com/plugin@v1.0.0"); err == nil || !strings.Contains(err.Error(), "GOPROXY=off") {
		t.Fatalf("GOPROXY=off returned %v", err)
	}
	if got := environmentValue([]string{"OTHER=value", "GOPROXY=one", "GOPROXY=two"}, "GOPROXY"); got != "one" {
		t.Fatalf("environmentValue = %q", got)
	}
	updated := replaceEnvironmentValue([]string{"GOPROXY=old", "OTHER=value", "GOPROXY=duplicate"}, "GOPROXY", "new")
	if got := environmentValue(updated, "GOPROXY"); got != "new" || strings.Count(strings.Join(updated, "\n"), "GOPROXY=") != 1 {
		t.Fatalf("replaceEnvironmentValue = %#v", updated)
	}
}

func TestPluginGoSourceUsesNormalPrivateModuleConfiguration(t *testing.T) {
	t.Setenv("GOPROXY", "https://private-proxy.example,direct")
	t.Setenv("GOPRIVATE", "git.example.com/*")
	t.Setenv("GONOSUMDB", "git.example.com/*")

	command, err := runGoForPluginSource("go", nil, "git.example.com/acme/plugin", "mod", "download", "-json", "git.example.com/acme/plugin@v1.2.3")
	if err != nil {
		t.Fatal(err)
	}
	if got := environmentValue(command.Env, "GOPROXY"); got != "https://private-proxy.example,direct" {
		t.Fatalf("direct plugin GOPROXY = %q; want the project's configured proxy", got)
	}
	if got := environmentValue(command.Env, "GOPRIVATE"); got != "git.example.com/*" {
		t.Fatalf("direct plugin GOPRIVATE = %q; want the project's private module patterns", got)
	}
	if got := environmentValue(command.Env, "GONOSUMDB"); got != "git.example.com/*" {
		t.Fatalf("direct plugin GONOSUMDB = %q; want the project's checksum policy", got)
	}
}

func TestPluginSourceRejectsUnknownSource(t *testing.T) {
	if _, err := runGoForPluginSource("unknown", nil, "example.com/plugin", "get", "example.com/plugin@v1.2.3"); err == nil || !strings.Contains(err.Error(), "source must be go or marketplace") {
		t.Fatalf("unknown plugin source error = %v", err)
	}
}

func TestPluginMarketplaceSourceUsesApprovalProxy(t *testing.T) {
	t.Setenv("GOPROXY", "https://proxy.example,direct")
	marketplace, _ := url.Parse("https://marketplace.example")
	command, err := runGoForPluginSource("marketplace", marketplace, "example.com/acme/plugin", "mod", "download")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := environmentValue(command.Env, "GOPROXY"), "https://marketplace.example/proxy,https://proxy.example,direct"; got != want {
		t.Fatalf("Marketplace plugin GOPROXY = %q; want %q", got, want)
	}
	if got := environmentValue(command.Env, "GONOSUMDB"); got != "example.com/acme/plugin" {
		t.Fatalf("Marketplace plugin GONOSUMDB = %q; want the approved artifact module", got)
	}
}

func TestPluginMarketplaceSourceRequiresMarketplaceURL(t *testing.T) {
	if _, err := runGoForPluginSource("marketplace", nil, "example.com/plugin", "get"); err == nil || !strings.Contains(err.Error(), "requires a valid marketplace URL") {
		t.Fatalf("missing Marketplace URL error = %v", err)
	}
}

func TestPluginRemoveUpdatesGoModuleAndGeneratedProviderState(t *testing.T) {
	root := mcpProject(t)
	chdirForTest(t, root)
	writeFixtureFile(t, filepath.Join(root, "bootstrap", "providers.go"), "package bootstrap\n// plugins.LinkedProviders()\n")
	writeFixtureFile(t, filepath.Join(root, "go.mod"), "module example.com/app\n\ngo 1.27\n\nrequire (\n\tlemmego.org v0.1.0\n\texample.com/acme/billing v1"+".2.3\n)\n")
	if err := writePluginSet(map[string]string{"billing": "example.com/acme/billing"}); err != nil {
		t.Fatal(err)
	}
	if err := pluginRemove.RunE(pluginRemove, []string{"billing"}); err != nil {
		t.Fatal(err)
	}
	set, err := readPluginSet()
	if err != nil || len(set) != 0 {
		t.Fatalf("plugin set after removal = %#v, %v", set, err)
	}
	if _, found, err := moduleRequirement("example.com/acme/billing"); err != nil || found {
		t.Fatalf("removed module requirement remains: found=%t err=%v", found, err)
	}
	generated, err := os.ReadFile(filepath.Join(root, "internal", "plugins", "linked_plugins.go"))
	if err != nil || strings.Contains(string(generated), "example.com/acme/billing") {
		t.Fatalf("generated provider list after removal = %q, %v", generated, err)
	}
}

func TestPluginRemoveRefusesMissingAndLinkedPlugins(t *testing.T) {
	root := mcpProject(t)
	chdirForTest(t, root)
	if err := pluginRemove.RunE(pluginRemove, []string{"missing"}); err == nil || !strings.Contains(err.Error(), "not installed") {
		t.Fatalf("missing plugin removal returned %v", err)
	}
	writeFixtureFile(t, filepath.Join(root, "go.mod"), "module example.com/app\n\ngo 1.27\n\nrequire example.com/acme/billing v1"+".2.3\n")
	if err := writePluginSet(map[string]string{"billing": "example.com/acme/billing"}); err != nil {
		t.Fatal(err)
	}
	if err := writePluginLinks(map[string]localPluginLink{"billing": {Path: "../billing"}}); err != nil {
		t.Fatal(err)
	}
	if err := pluginRemove.RunE(pluginRemove, []string{"billing"}); err == nil || !strings.Contains(err.Error(), "local override") {
		t.Fatalf("linked plugin removal returned %v", err)
	}
}

func TestRestorePluginInstallRevertsFilesAndProviderState(t *testing.T) {
	root := mcpProject(t)
	chdirForTest(t, root)
	writeFixtureFile(t, filepath.Join(root, "bootstrap", "providers.go"), "package bootstrap\n// plugins.LinkedProviders()\n")
	originalMod := []byte("module example.com/app\n\ngo 1.27\n")
	if err := os.WriteFile("go.mod", originalMod, 0o644); err != nil {
		t.Fatal(err)
	}
	state, err := captureGoModuleFiles()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("go.mod", []byte("module example.com/changed\n\ngo 1.27\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writePluginSet(map[string]string{"partial": "example.com/acme/partial"}); err != nil {
		t.Fatal(err)
	}
	if err := restorePluginInstall(state, map[string]string{}); err != nil {
		t.Fatal(err)
	}
	gotMod, err := os.ReadFile("go.mod")
	if err != nil || string(gotMod) != string(originalMod) {
		t.Fatalf("go.mod after rollback = %q, %v", gotMod, err)
	}
	set, err := readPluginSet()
	if err != nil || len(set) != 0 {
		t.Fatalf("plugin set after rollback = %#v, %v", set, err)
	}
}
