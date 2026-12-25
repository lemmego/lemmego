package fs

import (
	"bytes"
	"context"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"lemmego.org/app"
	"lemmego.org/fsys"
)

// lazyBuilds counts the disks the "lazy-probe" driver has built.
var lazyBuilds atomic.Int32

func init() {
	fsys.Register("lazy-probe", func(fsys.Settings) (fsys.Driver, error) {
		lazyBuilds.Add(1)
		return fsys.NewMemoryStorage(), nil
	})
}

func bootWith(t *testing.T, env map[string]string, provider *Provider, routes ...func(app.Router)) app.AppEngine {
	t.Helper()
	base := map[string]string{"APP_NAME": "urls-test", "APP_ENV": "test", "APP_URL": "https://example.com",
		"APP_KEY": "test-key-for-signed-storage-links", "STORAGE_PATH": t.TempDir(), "FILESYSTEM_DISK": ""}
	for key, value := range env {
		base[key] = value
	}
	a := app.Configure(app.WithEnv(base))
	a.WithProviders([]app.Provider{provider})
	for _, route := range routes {
		route(a.Router())
	}
	if err := a.Boot(); err != nil {
		t.Fatal(err)
	}
	return a
}

// Disks are built on first use: booting an application with many configured
// disks builds none of them, and the first call on one builds that one only.
func TestDisksAreBuiltOnFirstUseNotAtBoot(t *testing.T) {
	lazyBuilds.Store(0)
	a := bootWith(t, nil, &Provider{Configure: func(cfg *Config, _ *app.ConfigContext) {
		for _, name := range []string{"one", "two", "three", "four", "five", "six", "seven", "eight"} {
			cfg.Disks[name] = fsys.Disk{Driver: "lazy-probe"}
		}
	}})
	if n := lazyBuilds.Load(); n != 0 {
		t.Fatalf("boot built %d disks, want none", n)
	}
	disk, err := a.FileSystem().Disk("three")
	if err != nil {
		t.Fatal(err)
	}
	if n := lazyBuilds.Load(); n != 0 {
		t.Fatalf("resolving a disk built %d, want none until it is used", n)
	}
	for range 3 {
		if err := disk.Put(context.Background(), "a.txt", []byte("x")); err != nil {
			t.Fatal(err)
		}
	}
	if n := lazyBuilds.Load(); n != 1 {
		t.Fatalf("using one disk three times built %d disks, want 1", n)
	}
}

// A served local disk's files have public URLs: APP_URL, the prefix it is
// mounted at, the escaped path. Part of a disk served has URLs for that part
// only, and a disk nothing serves has none.
func TestAServedLocalDiskHasPublicURLs(t *testing.T) {
	ctx := context.Background()
	a := bootWith(t, nil, &Provider{PublicDisk: "public", PublicEntireDisk: true})
	public, _ := a.FileSystem().Disk("public")
	if got, err := public.URL(ctx, "avatars/a b.png"); err != nil || got != "https://example.com/storage/avatars/a%20b.png" {
		t.Fatalf("URL() = %q, %v", got, err)
	}
	private, _ := a.FileSystem().Disk("local")
	if _, err := private.URL(ctx, "contracts/1.pdf"); !errors.Is(err, fsys.ErrUnsupported) {
		t.Fatalf("URL() on the unserved disk = %v, want ErrUnsupported", err)
	}

	partly := bootWith(t, nil, &Provider{PublicDisk: "public", Public: []string{"avatars"}, PublicPrefix: "/files/"})
	disk, _ := partly.FileSystem().Disk("public")
	if got, err := disk.URL(ctx, "avatars/1.png"); err != nil || got != "https://example.com/files/avatars/1.png" {
		t.Fatalf("URL() under a served directory = %q, %v", got, err)
	}
	if _, err := disk.URL(ctx, "exports/1.csv"); !errors.Is(err, fsys.ErrUnsupported) {
		t.Fatalf("URL() outside the served directories = %v, want ErrUnsupported", err)
	}
}

// A local disk's temporary URL is a link to the signed storage route that
// serves the file until it expires by the application's clock, and refuses a
// link that was altered.
func TestALocalTemporaryURLIsServedUntilItExpires(t *testing.T) {
	ctx := context.Background()
	a := bootWith(t, nil, &Provider{})
	a.Clock().Freeze(time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC))
	disk, _ := a.FileSystem().Disk("local")
	if err := disk.Put(ctx, "exports/report 1.csv", []byte("a,b\n1,2\n")); err != nil {
		t.Fatal(err)
	}
	link, err := disk.TemporaryURL(ctx, "exports/report 1.csv", 15*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := url.Parse(link)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Host != "example.com" || parsed.EscapedPath() != "/storage/signed/local/exports/report%201.csv" ||
		parsed.Query().Get("expires") != "1798190100" || parsed.Query().Get("signature") == "" {
		t.Fatalf("temporary URL = %s", link)
	}
	get := func(target string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		a.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, target, nil))
		return w
	}
	path := parsed.RequestURI()
	if w := get(path); w.Code != http.StatusOK || w.Body.String() != "a,b\n1,2\n" ||
		!strings.HasPrefix(w.Header().Get("Content-Type"), "text/csv") || w.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("GET %s = %d %q %v", path, w.Code, w.Body.String(), w.Header())
	}
	if w := get(strings.Replace(path, "report%201", "report%202", 1)); w.Code != http.StatusForbidden {
		t.Fatalf("a link to another file with the same signature answered %d, want 403", w.Code)
	}
	a.Clock().Travel(16 * time.Minute)
	if w := get(path); w.Code != http.StatusForbidden {
		t.Fatalf("an expired link answered %d, want 403", w.Code)
	}
}

// With no APP_KEY a disk that cannot sign its own links says what is missing
// rather than minting one nobody can verify.
func TestATemporaryURLWithoutAnAppKeyIsAnError(t *testing.T) {
	a := bootWith(t, map[string]string{"APP_KEY": ""}, &Provider{})
	disk, _ := a.FileSystem().Disk("local")
	if _, err := disk.TemporaryURL(context.Background(), "a.txt", time.Minute); err == nil || !strings.Contains(err.Error(), "APP_KEY") {
		t.Fatalf("TemporaryURL() = %v, want an error naming APP_KEY", err)
	}
}

// c.Store through the provider: the upload lands on the public disk under a
// name from its content, and the answer carries its public URL.
func TestStoreWritesAnUploadToTheDisk(t *testing.T) {
	var stored app.Stored
	root := t.TempDir()
	a := bootWith(t, map[string]string{"STORAGE_PATH": root}, &Provider{PublicDisk: "public", PublicEntireDisk: true},
		func(r app.Router) {
			r.Post("/avatar", func(c app.Context) error {
				var err error
				stored, err = c.Store("avatar", "public", "avatars", app.MaxSize(1<<20), app.FileTypes("image/*"))
				if err != nil {
					return err
				}
				return c.JSON(app.M{"url": stored.URL})
			})
		})
	png := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	part, _ := form.CreateFormFile("avatar", "me.png")
	_, _ = part.Write(png)
	_ = form.Close()
	request := httptest.NewRequest(http.MethodPost, "/avatar", &body)
	request.Header.Set("Content-Type", form.FormDataContentType())
	w := httptest.NewRecorder()
	a.Handler().ServeHTTP(w, request)
	if w.Code != http.StatusOK {
		t.Fatalf("POST /avatar = %d %s", w.Code, w.Body.String())
	}
	if !strings.HasPrefix(stored.URL, "https://example.com/storage/avatars/") || !strings.HasSuffix(stored.Path, ".png") {
		t.Fatalf("Stored = %+v", stored)
	}
	got, err := os.ReadFile(filepath.Join(root, "app", "public", filepath.FromSlash(stored.Path)))
	if err != nil || !bytes.Equal(got, png) {
		t.Fatalf("on disk: %q, %v", got, err)
	}
	// And the public mount serves it back.
	served := httptest.NewRecorder()
	a.Handler().ServeHTTP(served, httptest.NewRequest(http.MethodGet, "/storage/"+stored.Path, nil))
	if served.Code != http.StatusOK || served.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("GET /storage/%s = %d %v", stored.Path, served.Code, served.Header())
	}
	data, _ := io.ReadAll(served.Body)
	if !bytes.Equal(data, png) {
		t.Fatalf("served %q", data)
	}
}
