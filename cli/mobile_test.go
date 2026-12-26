package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestBuildMobileManifestDiscoversSelectedPackages(t *testing.T) {
	workspace := t.TempDir()
	appRoot := filepath.Join(workspace, "app")
	alphaRoot := filepath.Join(workspace, "alpha")
	guardRoot := filepath.Join(workspace, "guard")
	writeMobileFixture(t, alphaRoot, `{"schema":1,"id":"attendance","entry":"mobile/index.tsx","permissions":["attendance.view"],"routes":[{"id":"attendance.today","path":"attendance/today","title":"Attendance","permission":"attendance.view"}]}`)
	writeMobileFixture(t, guardRoot, `{"schema":1,"id":"guard_operations","entry":"mobile/index.tsx","requires":["attendance"],"permissions":["guard_operations.work"],"routes":[{"id":"guard_operations.field","path":"guard-operations/field","title":"Field Operations","permission":"guard_operations.work"}],"native":{"modules":["expo-camera"],"expoPlugins":["mobile/withCamera.js"],"iosInfoPlist":{"NSCameraUsageDescription":"Capture evidence."},"androidPermissions":["android.permission.CAMERA"]}}`)

	got, err := buildMobileManifest([]frontendPackage{
		{ImportPath: "github.com/fieldbubble/guard_operations", Dir: guardRoot, Module: frontendGoModule{Path: "github.com/fieldbubble/guard_operations"}},
		{ImportPath: "github.com/fieldbubble/attendance", Dir: alphaRoot, Module: frontendGoModule{Path: "github.com/fieldbubble/attendance"}},
		{ImportPath: "encoding/json", Standard: true},
		{ImportPath: "github.com/thirdparty/library", Dir: filepath.Join(workspace, "no-manifest")},
	}, appRoot)
	if err != nil {
		t.Fatal(err)
	}
	if got.Schema != 1 || len(got.Modules) != 2 {
		t.Fatalf("manifest header/modules = schema %d, %#v", got.Schema, got.Modules)
	}
	attendance, guard := got.Modules[0], got.Modules[1]
	if attendance.ID != "attendance" || attendance.Root != "../alpha" {
		t.Fatalf("first contribution = %#v; want attendance rooted at ../alpha", attendance)
	}
	if guard.ID != "guard_operations" || guard.Root != "../guard" || guard.Entry != "mobile/index.tsx" {
		t.Fatalf("guard contribution = %#v", guard)
	}
	if len(guard.Requires) != 1 || guard.Requires[0] != "attendance" || len(guard.Routes) != 1 || guard.Routes[0].ID != "guard_operations.field" {
		t.Fatalf("guard routes/dependencies = %#v", guard)
	}
	if len(guard.Native.ExpoPlugins) != 1 || guard.Native.ExpoPlugins[0] != "mobile/withCamera.js" || guard.Native.IOSInfoPlist["NSCameraUsageDescription"] != "Capture evidence." {
		t.Fatalf("guard native configuration = %#v", guard.Native)
	}
}

func TestBuildMobileManifestAcceptsRequiredGoModuleWithoutMobileUI(t *testing.T) {
	workspace := t.TempDir()
	guardRoot := filepath.Join(workspace, "guard")
	writeMobileFixture(t, guardRoot, `{"schema":1,"id":"guard_operations","entry":"mobile/index.tsx","requires":["scheduling"]}`)
	got, err := buildMobileManifest([]frontendPackage{
		{ImportPath: "example.com/guard_operations", Dir: guardRoot, Module: frontendGoModule{Path: "example.com/guard_operations"}},
		{ImportPath: "example.com/scheduling", Dir: filepath.Join(workspace, "scheduling"), Module: frontendGoModule{Path: "example.com/scheduling"}},
	}, filepath.Join(workspace, "app"))
	if err != nil {
		t.Fatalf("required Go module without a mobile contribution was rejected: %v", err)
	}
	if len(got.Modules) != 1 || got.Modules[0].ID != "guard_operations" {
		t.Fatalf("mobile contributions = %#v", got.Modules)
	}
}

func TestBuildMobileManifestRejectsMissingRequiredModule(t *testing.T) {
	root := t.TempDir()
	writeMobileFixture(t, root, `{"schema":1,"id":"guard_operations","entry":"mobile/index.tsx","requires":["attendance"]}`)
	_, err := buildMobileManifest([]frontendPackage{{ImportPath: "github.com/fieldbubble/guard_operations", Dir: root}}, root)
	if err == nil {
		t.Fatal("expected a missing selected dependency to fail mobile sync")
	}
}

func TestBuildMobileManifestRejectsDuplicateRouteIDs(t *testing.T) {
	workspace := t.TempDir()
	oneRoot := filepath.Join(workspace, "one")
	twoRoot := filepath.Join(workspace, "two")
	writeMobileFixture(t, oneRoot, `{"schema":1,"id":"one","entry":"mobile/index.tsx","routes":[{"id":"shared.route","path":"one","title":"One"}]}`)
	writeMobileFixture(t, twoRoot, `{"schema":1,"id":"two","entry":"mobile/index.tsx","routes":[{"id":"shared.route","path":"two","title":"Two"}]}`)
	_, err := buildMobileManifest([]frontendPackage{
		{ImportPath: "example/one", Dir: oneRoot},
		{ImportPath: "example/two", Dir: twoRoot},
	}, workspace)
	if err == nil {
		t.Fatal("expected duplicate route identifiers to fail mobile sync")
	}
}

func TestBuildMobileManifestRejectsEntryOutsideModule(t *testing.T) {
	workspace := t.TempDir()
	moduleRoot := filepath.Join(workspace, "module")
	writeMobileFixture(t, moduleRoot, `{"schema":1,"id":"unsafe","entry":"../app/secret.tsx"}`)
	_, err := buildMobileManifest([]frontendPackage{{ImportPath: "example/unsafe", Dir: moduleRoot}}, filepath.Join(workspace, "app"))
	if err == nil {
		t.Fatal("expected an entry path outside the module to fail mobile sync")
	}
}

func TestSyncMobileWritesDeterministicSelectedManifest(t *testing.T) {
	workspace := t.TempDir()
	appRoot := filepath.Join(workspace, "app")
	moduleRoot := filepath.Join(workspace, "attendance")
	writeMobileFixture(t, moduleRoot, `{"schema":1,"id":"attendance","entry":"mobile/index.tsx"}`)
	oldRunCommand := runGoCommand
	t.Cleanup(func() { runGoCommand = oldRunCommand })
	runGoCommand = func(dirPath, command string, args ...string) ([]byte, error) {
		if dirPath != appRoot || command != "go" || len(args) != 4 || args[0] != "list" || args[1] != "-deps" || args[2] != "-json" || args[3] != "./cmd/app" {
			t.Fatalf("unexpected package discovery command: dir=%q command=%q args=%q", dirPath, command, args)
		}
		packages, err := json.Marshal(frontendPackage{ImportPath: "github.com/fieldbubble/attendance", Dir: moduleRoot})
		if err != nil {
			return nil, err
		}
		return append(packages, '\n'), nil
	}
	if err := syncMobileAt(appRoot); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(appRoot, mobileGeneratedPath)
	first, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := syncMobileAt(appRoot); err != nil {
		t.Fatal(err)
	}
	second, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(first) != string(second) {
		t.Fatalf("generated mobile manifest changed between identical syncs:\n%s\n%s", first, second)
	}
	var got mobileBuildManifest
	if err := json.Unmarshal(first, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Modules) != 1 || got.Modules[0].Root != "../attendance" {
		t.Fatalf("generated modules = %#v", got.Modules)
	}
}

func writeMobileFixture(t *testing.T, root, manifest string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(root, "mobile"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"index.tsx", "withCamera.js"} {
		if err := os.WriteFile(filepath.Join(root, "mobile", name), []byte("export {};\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, mobileManifestName), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
}
