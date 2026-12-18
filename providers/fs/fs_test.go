package fs

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"lemmego.org/app"
	"lemmego.org/config"
)

func newProviderTestApp(filesystems config.M) app.AppEngine {
	return app.Configure(app.WithConfig(config.M{
		"app": config.M{
			"name": "provider-test", "port": 1490, "env": "test",
		},
		"filesystems": filesystems,
	}))
}

func TestProviderRegistersConcreteAndApplicationFilesystem(t *testing.T) {
	path := t.TempDir()
	filesystems := config.M{"disks": config.M{"local": config.M{"driver": "local", "path": path}}}
	provider := &Provider{}
	a := newProviderTestApp(filesystems)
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
	filesystems := config.M{"disks": config.M{"local": config.M{"driver": "local", "path": path}}}

	withoutPublic := newProviderTestApp(filesystems)
	withoutPublic.WithProviders([]app.Provider{&Provider{}})
	if err := withoutPublic.Boot(); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	withoutPublic.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/storage/avatars/pic.txt", nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("unconfigured public storage returned %d", w.Code)
	}

	withPublic := newProviderTestApp(filesystems)
	withPublic.WithProviders([]app.Provider{&Provider{Public: []string{"avatars"}}})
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
	a := newProviderTestApp(config.M{"disks": config.M{
		"assets": config.M{"driver": "local", "path": path},
	}})
	a.WithProviders([]app.Provider{&Provider{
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
