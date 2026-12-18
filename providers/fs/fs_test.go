package fs

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"lemmego.org/app"
	"lemmego.org/fsys"
)

func newProviderTestApp() app.AppEngine {
	return app.Configure(app.WithEnv(map[string]string{
		"APP_NAME": "provider-test", "APP_ENV": "test", "FILESYSTEM_DISK": "", "STORAGE_PATH": "",
	}))
}

// disk is a Configure hook putting a local disk named name at path.
func disk(name, path string) func(*Config, *app.ConfigContext) {
	return func(cfg *Config, _ *app.ConfigContext) { cfg.Disks[name] = fsys.LocalDisk(path) }
}

func TestProviderRegistersConcreteAndApplicationFilesystem(t *testing.T) {
	path := t.TempDir()
	provider := &Provider{Configure: disk("local", path)}
	a := newProviderTestApp()
	a.WithProviders([]app.Provider{provider})
	if err := a.Boot(); err != nil {
		t.Fatal(err)
	}
	if Get(a) == nil {
		t.Fatal("provider did not register fs.FileSystem")
	}
	disk, err := a.FileSystem().Disk()
	if err != nil || disk == nil {
		t.Fatalf("application filesystem disk = %v, %v", disk, err)
	}
	if !a.Bootstrapped() {
		t.Fatal("application was not bootstrapped")
	}
}

func TestProviderPublishesOnlyConfiguredStorageRoutes(t *testing.T) {
	path := t.TempDir()

	withoutPublic := newProviderTestApp()
	withoutPublic.WithProviders([]app.Provider{&Provider{Configure: disk("local", path)}})
	if err := withoutPublic.Boot(); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	withoutPublic.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/storage/avatars/pic.txt", nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("unconfigured public storage returned %d", w.Code)
	}

	withPublic := newProviderTestApp()
	withPublic.WithProviders([]app.Provider{&Provider{Configure: disk("local", path), Public: []string{"avatars"}}})
	if err := os.MkdirAll(filepath.Join(path, "avatars"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "avatars", "pic.txt"), []byte("public"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "private.txt"), []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	w = httptest.NewRecorder()
	withPublic.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/storage/avatars/pic.txt", nil))
	if w.Code != http.StatusOK || w.Body.String() != "public" {
		t.Fatalf("public file response = %d %q", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	withPublic.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/storage/private.txt", nil))
	if w.Code != http.StatusNotFound || strings.Contains(w.Body.String(), "private") {
		t.Fatalf("private file was not refused: %d %q", w.Code, w.Body.String())
	}
}

func TestProviderCanServeAnEntireDedicatedPublicDisk(t *testing.T) {
	path := t.TempDir()
	a := newProviderTestApp()
	a.WithProviders([]app.Provider{&Provider{
		Configure:  disk("assets", path),
		PublicDisk: "assets", PublicPrefix: "/assets/", PublicEntireDisk: true,
	}})
	if err := os.WriteFile(filepath.Join(path, "icon.svg"), []byte("<svg/>"), 0600); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	a.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/assets/icon.svg", nil))
	if w.Code != http.StatusOK || w.Body.String() != "<svg/>" {
		t.Fatalf("dedicated disk response = %d %q", w.Code, w.Body.String())
	}
}

// A public disk nobody configured is refused with the rest of the
// configuration, before anything is served.
func TestAPublicDiskThatIsNotConfiguredIsAProblem(t *testing.T) {
	a := newProviderTestApp()
	a.WithProviders([]app.Provider{&Provider{PublicDisk: "assets", PublicEntireDisk: true}})
	err := a.Boot()
	if err == nil || !strings.Contains(err.Error(), `"assets"`) {
		t.Fatalf("Boot() = %v, want a problem naming the assets disk", err)
	}
}

// STORAGE_PATH roots the two local disks and FILESYSTEM_DISK picks the
// default, and both reach the FileSystem the application serves from.
func TestTheDisksComeFromTheEnvironment(t *testing.T) {
	root := t.TempDir()
	a := app.Configure(app.WithEnv(map[string]string{"STORAGE_PATH": root, "FILESYSTEM_DISK": "public"}))
	a.WithProviders([]app.Provider{&Provider{}})
	if err := a.Boot(); err != nil {
		t.Fatal(err)
	}
	disk, err := a.FileSystem().Disk()
	if err != nil {
		t.Fatal(err)
	}
	if err := disk.Write("probe.txt", []byte("here")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "app", "public", "probe.txt")); err != nil {
		t.Errorf("the default disk did not write under STORAGE_PATH/app/public: %v", err)
	}
}
