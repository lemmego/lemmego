package mcp

import (
	"context"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"testing"
)

func withBuildInfo(t *testing.T, deps []*debug.Module, ok bool) {
	t.Helper()
	previous := readBuildInfo
	readBuildInfo = func() (*debug.BuildInfo, bool) { return &debug.BuildInfo{Deps: deps}, ok }
	t.Cleanup(func() { readBuildInfo = previous })
}

func TestModuleForPicksTheLongestMatchingModule(t *testing.T) {
	deps := []*debug.Module{
		nil,
		{Path: "lemmego.org", Version: "v0.3.4"},
		{Path: "lemmego.org/mail", Version: "v9.9.9", Replace: &debug.Module{Path: "../mail"}},
		{Path: "lemmego.orgx", Version: "v1.0.0"},
	}
	for pkg, want := range map[string]moduleSource{
		"lemmego.org/cache":       {Path: "lemmego.org", Version: "v0.3.4"},
		"lemmego.org":             {Path: "lemmego.org", Version: "v0.3.4"},
		"lemmego.org/mail/resend": {Path: "lemmego.org/mail", Version: "v9.9.9", Replace: "../mail"},
		// A shared prefix is not a module boundary.
		"lemmego.orgx/thing":  {Path: "lemmego.orgx", Version: "v1.0.0"},
		"lemmego.organic/pkg": {},
		"example.com/other":   {},
	} {
		if got := moduleFor(deps, pkg); got != want {
			t.Errorf("moduleFor(%q) = %+v, want %+v", pkg, got, want)
		}
	}
}

func TestPinnedVersionReadsTheRequirement(t *testing.T) {
	gomod := []byte("module example.com/app\n\ngo 1.27\n\nrequire (\n\tlemmego.org v0.3.4\n\tgithub.com/spf13/cobra v1.9.1\n)\n")
	if got := pinnedVersion(gomod, "lemmego.org"); got != "v0.3.4" {
		t.Errorf("pinnedVersion = %q", got)
	}
	if got := pinnedVersion(gomod, "lemmego.org/mail"); got != "" {
		t.Errorf("an unrequired module reported %q", got)
	}
	for _, broken := range []string{"not a go.mod {{", "module x\nrequire (\n\tlemmego.org\n"} {
		if got := pinnedVersion([]byte(broken), "lemmego.org"); got != "" {
			t.Errorf("an unparseable go.mod reported %q", got)
		}
	}
}

func TestModuleSourceSaysWhereTheAPIComesFrom(t *testing.T) {
	for _, test := range []struct {
		source moduleSource
		want   string
	}{
		{moduleSource{}, ""},
		{moduleSource{Version: "v0.3.4"}, "v0.3.4"},
		{moduleSource{Version: "v0.3.4", Replace: "../lemmego"}, "v0.3.4 (replaced by ../lemmego)"},
		{moduleSource{Version: "(devel)"}, "(devel) from a local checkout"},
		{moduleSource{Version: "(devel)", Pinned: "v0.3.4"}, "(devel) from a local checkout; go.mod pins v0.3.4"},
		{moduleSource{Version: "(devel)", Pinned: "v0.3.4", Workspace: "/src/go.work"},
			"(devel) from the go.work at /src/go.work; go.mod pins v0.3.4"},
		{moduleSource{Version: "(devel)", Workspace: "/src/go.work"}, "(devel) from the go.work at /src/go.work"},
	} {
		if got := test.source.String(); got != test.want {
			t.Errorf("%+v.String() = %q, want %q", test.source, got, test.want)
		}
	}
}

func TestResolveModuleAddsThePinOnlyForAWorkspaceModule(t *testing.T) {
	project := t.TempDir()
	if err := os.WriteFile(filepath.Join(project, "go.mod"),
		[]byte("module example.com/app\n\ngo 1.27\n\nrequire lemmego.org v0.3.4\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(project)
	previous := goWork
	goWork = func(dir string) string { return filepath.Join(dir, "go.work") }
	t.Cleanup(func() { goWork = previous })

	withBuildInfo(t, []*debug.Module{{Path: "lemmego.org", Version: "(devel)"}}, true)
	got := resolveModule("lemmego.org/mail")
	if got.Pinned != "v0.3.4" || got.Workspace != filepath.Join(project, "go.work") || !got.FromWorkspace() {
		t.Fatalf("resolveModule = %+v", got)
	}
	if moduleVersion("lemmego.org/mail") != got.String() {
		t.Error("moduleVersion and resolveModule disagree")
	}

	// A released module needs neither lookup.
	withBuildInfo(t, []*debug.Module{{Path: "lemmego.org", Version: "v0.3.4"}}, true)
	if got := resolveModule("lemmego.org/mail"); got != (moduleSource{Path: "lemmego.org", Version: "v0.3.4"}) {
		t.Fatalf("resolveModule = %+v", got)
	}

	withBuildInfo(t, nil, false)
	if got := resolveModule("lemmego.org/mail"); got != (moduleSource{}) {
		t.Fatalf("resolveModule without build info = %+v", got)
	}
}

func TestGoWorkAsksTheGoCommand(t *testing.T) {
	project := t.TempDir()
	if err := os.WriteFile(filepath.Join(project, "go.work"), []byte("go 1.27\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOWORK", "")
	if got := goWork(project); got != filepath.Join(project, "go.work") {
		resolved, _ := filepath.EvalSymlinks(filepath.Join(project, "go.work"))
		if got != resolved {
			t.Errorf("goWork = %q", got)
		}
	}
	t.Setenv("GOWORK", "off")
	if got := goWork(project); got != "off" && got != "" {
		t.Errorf("goWork with GOWORK=off = %q", got)
	}
	if got := goWork(filepath.Join(project, "missing")); got != "" {
		t.Errorf("goWork in a missing directory = %q", got)
	}
}

// End to end: a project whose go.work supplies lemmego.org from this
// checkout. The API comes from the checkout, and the tool says so and names
// the release go.mod pins instead of printing a bare "(devel)".
func TestModuleAPISaysWhenAWorkspaceOverridesThePin(t *testing.T) {
	checkout, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	project := t.TempDir()
	for name, content := range map[string]string{
		"go.mod":  "module example.com/app\n\ngo 1.27\n\nrequire lemmego.org v0.3.4\n",
		"go.work": "go 1.27\n\nuse (\n\t.\n\t" + checkout + "\n)\n",
	} {
		if err := os.WriteFile(filepath.Join(project, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(project)
	t.Setenv("GOWORK", "")
	withBuildInfo(t, []*debug.Module{{Path: "lemmego.org", Version: "(devel)"}}, true)

	result, out, err := (&Server{}).moduleAPI(context.Background(), nil,
		moduleAPIInput{Module: "mail", Symbol: "IsPermanent"})
	if err != nil || result.IsError {
		t.Fatalf("module-api = %s, %v", toolText(result), err)
	}
	text := toolText(result)
	for _, want := range []string{
		"lemmego.org/mail @ (devel) from the go.work at ",
		"go.mod pins v0.3.4",
		"this is the API of the local checkout, not of v0.3.4",
		"func IsPermanent(err error) bool",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("module-api output is missing %q:\n%s", want, text)
		}
	}
	if out.Version != "(devel)" || out.Pinned != "v0.3.4" || !strings.HasSuffix(out.Workspace, "go.work") {
		t.Errorf("structured output = %+v", out)
	}
}

func TestModuleAPIWithoutAModuleOrAVersion(t *testing.T) {
	result, _, err := (&Server{}).moduleAPI(context.Background(), nil, moduleAPIInput{Module: "  "})
	if err != nil || !result.IsError || !strings.Contains(toolText(result), "no module given") {
		t.Fatalf("module-api with no module = %s, %v", toolText(result), err)
	}

	// No build info to read a version from: the API is still shown, under
	// the bare package name.
	withBuildInfo(t, nil, false)
	result, out, err := (&Server{}).moduleAPI(context.Background(), nil, moduleAPIInput{Module: "mail"})
	if err != nil || result.IsError {
		t.Fatalf("module-api = %s, %v", toolText(result), err)
	}
	if text := toolText(result); !strings.HasPrefix(text, "lemmego.org/mail\n\n") || out.Version != "" {
		t.Fatalf("module-api without a version = %q (%+v)", text[:min(len(text), 80)], out)
	}
}
