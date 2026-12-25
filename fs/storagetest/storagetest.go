// Package storagetest fakes an application's disks in tests.
//
//	disk := storagetest.Fake(a, "public")
//	a.Post("/avatar").ActingAs(user).Multipart(form).Send().AssertOK()
//	disk.AssertExists("avatars/" + user.AvatarName)
//	disk.AssertCount("avatars", 1)
//
// Fake puts an in-memory disk behind the named one for the rest of the test:
// everything that reaches the disk by name — c.Store, c.Disk, fs.Use, the
// media pipeline, a *fs.Disk resolved at boot — writes to memory instead, and
// the real disk is back when the test ends. Its URLs are deterministic, so a
// test can assert on them, and a temporary URL expires by the application's
// clock, so a.FreezeTime and a.Travel move it.
package storagetest

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"lemmego.org/app"
	"lemmego.org/clock"
	"lemmego.org/fs"
	"lemmego.org/fsys"
)

// BaseURL is where a fake disk's files are, by URL:
// BaseURL/<disk>/<path>, and with ?expires=<unix seconds> for a temporary
// one.
const BaseURL = "https://storage.test"

// FakeDisk is an in-memory stand-in for one of an application's disks.
type FakeDisk struct {
	t      testing.TB
	ctx    context.Context
	name   string
	memory *fsys.MemoryStorage
	clock  *clock.Clock
}

// Fake swaps an in-memory disk in behind the named disk of a's application
// and puts the real one back when the test ends. The application must have
// the fs provider and a disk of that name; a test fails at once otherwise.
//
// a is an *apptest.App, or anything else with the application, the test and
// a context carrying the application.
func Fake(a interface {
	App() app.App
	T() *testing.T
	Ctx() context.Context
}, disk string) *FakeDisk {
	t := a.T()
	t.Helper()
	fm, ok := app.Lookup[*fs.FileSystem](a.App())
	if !ok || fm == nil {
		t.Fatal("storagetest: the application has no file system to fake — register fs.Provider")
	}
	c := a.App().Clock()
	f := &FakeDisk{t: t, ctx: a.Ctx(), name: disk, memory: fsys.NewMemoryStorage(), clock: c}
	f.memory.Now = c.Now
	restore, err := fm.Swap(disk, &fakeDriver{FakeDisk: f})
	if err != nil {
		t.Fatalf("storagetest: %v", err)
	}
	t.Cleanup(restore)
	return f
}

// WithT is the same fake reporting its assertions to t — a subtest's, when
// several share one App.
func (f *FakeDisk) WithT(t testing.TB) *FakeDisk {
	view := *f
	view.t = t
	return &view
}

// Name is the disk the fake stands in for.
func (f *FakeDisk) Name() string { return f.name }

// Put stores a file on the fake disk, for a test that needs one there
// before the request.
func (f *FakeDisk) Put(path string, data []byte) {
	f.t.Helper()
	if err := f.memory.Write(context.Background(), path, bytes.NewReader(data)); err != nil {
		f.t.Fatalf("storagetest: putting %q: %v", path, err)
	}
}

// Get is the file's contents, failing the test when there is none.
func (f *FakeDisk) Get(path string) []byte {
	f.t.Helper()
	r, err := f.memory.Open(context.Background(), path)
	if err != nil {
		f.t.Fatalf("storagetest: %q is not on the %q disk; it holds %v", path, f.name, f.Paths(""))
	}
	defer r.Close()
	data, err := io.ReadAll(r)
	if err != nil {
		f.t.Fatalf("storagetest: reading %q: %v", path, err)
	}
	return data
}

// Paths lists the files under dir ("" for the whole disk), sorted.
func (f *FakeDisk) Paths(dir string) []string { return f.memory.Paths(dir) }

// AssertExists fails unless every path is a file on the disk.
func (f *FakeDisk) AssertExists(paths ...string) {
	f.t.Helper()
	for _, path := range paths {
		if _, err := f.memory.Stat(context.Background(), path); err != nil {
			f.t.Errorf("storagetest: %q is not on the %q disk; it holds %v", path, f.name, f.Paths(""))
		}
	}
}

// AssertMissing fails if any path is a file on the disk.
func (f *FakeDisk) AssertMissing(paths ...string) {
	f.t.Helper()
	for _, path := range paths {
		if _, err := f.memory.Stat(context.Background(), path); err == nil {
			f.t.Errorf("storagetest: %q is on the %q disk, and should not be", path, f.name)
		}
	}
}

// AssertCount fails unless dir ("" for the whole disk) holds want files,
// counting those in its subdirectories.
func (f *FakeDisk) AssertCount(dir string, want int) {
	f.t.Helper()
	if got := f.Paths(dir); len(got) != want {
		f.t.Errorf("storagetest: %q on the %q disk holds %d files, want %d: %v", dir, f.name, len(got), want, got)
	}
}

// AssertEmpty fails unless nothing at all is on the disk.
func (f *FakeDisk) AssertEmpty() {
	f.t.Helper()
	if got := f.Paths(""); len(got) != 0 {
		f.t.Errorf("storagetest: the %q disk holds %v, want nothing", f.name, got)
	}
}

// URL is what the fake disk answers as path's public URL:
// BaseURL/<disk>/<path>.
func (f *FakeDisk) URL(path string) string {
	return fsys.JoinURL(BaseURL+"/"+url.PathEscape(f.name), path)
}

// TemporaryURL is what the fake disk answers as a temporary URL minted now,
// by the application's clock, for ttl: URL(path)?expires=<unix seconds>.
func (f *FakeDisk) TemporaryURL(path string, ttl time.Duration) string {
	return f.temporaryURL(path, f.clock.Now().Add(ttl))
}

func (f *FakeDisk) temporaryURL(path string, expires time.Time) string {
	return f.URL(path) + "?expires=" + strconv.FormatInt(expires.Unix(), 10)
}

// Expired reports whether a temporary URL the fake minted has expired by the
// application's clock — for a test that travels past a link's life. It fails
// the test for a link the fake did not mint.
func (f *FakeDisk) Expired(link string) bool {
	f.t.Helper()
	parsed, err := url.Parse(link)
	if err != nil || !strings.HasPrefix(link, BaseURL+"/") {
		f.t.Fatalf("storagetest: %q is not a temporary URL from a fake disk", link)
	}
	expires, err := strconv.ParseInt(parsed.Query().Get("expires"), 10, 64)
	if err != nil {
		f.t.Fatalf("storagetest: %q carries no expiry", link)
	}
	return f.clock.Now().Unix() > expires
}

// fakeDriver is the memory disk with the fake's URLs.
type fakeDriver struct {
	*FakeDisk
}

func (d *fakeDriver) Open(ctx context.Context, path string) (io.ReadCloser, error) {
	return d.memory.Open(ctx, path)
}

func (d *fakeDriver) Write(ctx context.Context, path string, r io.Reader) error {
	return d.memory.Write(ctx, path, r)
}

func (d *fakeDriver) Delete(ctx context.Context, path string) error {
	return d.memory.Delete(ctx, path)
}

func (d *fakeDriver) Stat(ctx context.Context, path string) (fsys.FileInfo, error) {
	return d.memory.Stat(ctx, path)
}

func (d *fakeDriver) Copy(ctx context.Context, src, dst string) error {
	return d.memory.Copy(ctx, src, dst)
}

func (d *fakeDriver) Move(ctx context.Context, src, dst string) error {
	return d.memory.Move(ctx, src, dst)
}

func (d *fakeDriver) URL(_ context.Context, path string) (string, error) {
	return d.FakeDisk.URL(path), nil
}

func (d *fakeDriver) TemporaryURL(_ context.Context, path string, ttl time.Duration) (string, error) {
	if ttl <= 0 {
		return "", fmt.Errorf("storagetest: a temporary URL needs a positive lifetime, got %s", ttl)
	}
	return d.FakeDisk.TemporaryURL(path, ttl), nil
}

var (
	_ fsys.Driver         = (*fakeDriver)(nil)
	_ fsys.URLer          = (*fakeDriver)(nil)
	_ fsys.TemporaryURLer = (*fakeDriver)(nil)
)
