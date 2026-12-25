package fs

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"lemmego.org/clock"
	"lemmego.org/fsys"
)

// bareDriver has only the four methods every driver has, so a disk over it
// must do the rest itself.
type bareDriver struct{ inner *fsys.MemoryStorage }

func (d bareDriver) Open(ctx context.Context, p string) (io.ReadCloser, error) {
	return d.inner.Open(ctx, p)
}
func (d bareDriver) Write(ctx context.Context, p string, r io.Reader) error {
	return d.inner.Write(ctx, p, r)
}
func (d bareDriver) Delete(ctx context.Context, p string) error { return d.inner.Delete(ctx, p) }
func (d bareDriver) Stat(ctx context.Context, p string) (fsys.FileInfo, error) {
	return d.inner.Stat(ctx, p)
}

var bareBuilds atomic.Int32

func init() {
	fsys.Register("fs-test-bare", func(fsys.Settings) (fsys.Driver, error) {
		bareBuilds.Add(1)
		return bareDriver{inner: fsys.NewMemoryStorage()}, nil
	})
	fsys.Register("fs-test-broken", func(fsys.Settings) (fsys.Driver, error) {
		return nil, errors.New("no credentials")
	})
}

func bareDisk(t *testing.T) (*FileSystem, *Disk) {
	t.Helper()
	fm := NewFileSystem(&Config{Default: "bare", URL: "https://example.com", Key: "k",
		Disks: map[string]fsys.Disk{"bare": {Driver: "fs-test-bare"}}})
	disk, err := fm.Disk()
	if err != nil {
		t.Fatal(err)
	}
	return fm, disk
}

// A disk over a driver with only the four methods still reads whole files,
// answers Exists and Size, copies and moves.
func TestADiskFillsInWhatItsDriverLacks(t *testing.T) {
	ctx := context.Background()
	_, disk := bareDisk(t)
	if err := disk.Put(ctx, "a/b.txt", []byte("hello")); err != nil {
		t.Fatal(err)
	}
	if got, err := disk.Get(ctx, "a/b.txt"); err != nil || string(got) != "hello" {
		t.Fatalf("Get() = %q, %v", got, err)
	}
	if ok, err := disk.Exists(ctx, "a/b.txt"); !ok || err != nil {
		t.Fatalf("Exists() = %v, %v", ok, err)
	}
	if ok, err := disk.Exists(ctx, "a/missing.txt"); ok || err != nil {
		t.Fatalf("Exists(missing) = %v, %v; want false, nil", ok, err)
	}
	if size, err := disk.Size(ctx, "a/b.txt"); size != 5 || err != nil {
		t.Fatalf("Size() = %d, %v", size, err)
	}
	if err := disk.Copy(ctx, "a/b.txt", "c/d.txt"); err != nil {
		t.Fatal(err)
	}
	if err := disk.Move(ctx, "c/d.txt", "e/f.txt"); err != nil {
		t.Fatal(err)
	}
	if ok, _ := disk.Exists(ctx, "c/d.txt"); ok {
		t.Error("Move left the source")
	}
	if got, _ := disk.Get(ctx, "e/f.txt"); string(got) != "hello" {
		t.Errorf("moved file reads %q", got)
	}
	if _, err := disk.URL(ctx, "a/b.txt"); !errors.Is(err, fsys.ErrUnsupported) {
		t.Errorf("URL() on a driver with none = %v, want ErrUnsupported", err)
	}
}

// Every path is checked the same way whatever the driver: a leading slash is
// dropped, and "..", "." and empty segments are refused before the driver
// sees them.
func TestPathsAreCheckedBeforeTheDriverSeesThem(t *testing.T) {
	ctx := context.Background()
	_, disk := bareDisk(t)
	if err := disk.Put(ctx, "/avatars/1.png", []byte("x")); err != nil {
		t.Fatal(err)
	}
	if ok, _ := disk.Exists(ctx, "avatars/1.png"); !ok {
		t.Fatal("a leading slash was not dropped")
	}
	for _, bad := range []string{"", "/", ".", "../etc/passwd", "avatars/../../x", "a//b", "a/./b", "a/"} {
		if err := disk.Put(ctx, bad, []byte("x")); !errors.Is(err, ErrInvalidPath) {
			t.Errorf("Put(%q) = %v, want ErrInvalidPath", bad, err)
		}
	}
}

// A driver that fails to build is tried again on the next call, and is not
// built at all until a disk is used.
func TestADriverIsBuiltOnFirstUseAndRetriedAfterAFailure(t *testing.T) {
	bareBuilds.Store(0)
	fm := NewFileSystem(&Config{Default: "bare", Disks: map[string]fsys.Disk{
		"bare": {Driver: "fs-test-bare"}, "broken": {Driver: "fs-test-broken"},
	}})
	disk, _ := fm.Disk()
	if disk.Built() || bareBuilds.Load() != 0 {
		t.Fatal("the driver was built before the disk was used")
	}
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() { _, _ = disk.Exists(context.Background(), "x") })
	}
	wg.Wait()
	if n := bareBuilds.Load(); n != 1 {
		t.Fatalf("16 concurrent first uses built the driver %d times, want once", n)
	}
	broken, _ := fm.Disk("broken")
	for range 2 {
		if _, err := broken.Exists(context.Background(), "x"); err == nil || !strings.Contains(err.Error(), `building the "broken" disk: no credentials`) {
			t.Fatalf("Exists() on a disk whose driver fails = %v", err)
		}
	}
	if broken.Built() {
		t.Fatal("a failed build was remembered as a driver")
	}
}

// An unknown disk names the configured ones.
func TestAnUnknownDiskNamesTheConfiguredOnes(t *testing.T) {
	fm := NewFileSystem(nil)
	if _, err := fm.Disk("s3"); err == nil || !strings.Contains(err.Error(), "have: local, public") {
		t.Fatalf("Disk(s3) = %v", err)
	}
}

// A disk whose driver cannot sign links gets temporary URLs to the signed
// storage route, expiring by the file system's clock; ServeSigned serves them
// until then.
func TestATemporaryURLFallsBackToTheSignedRoute(t *testing.T) {
	ctx := context.Background()
	fm, disk := bareDisk(t)
	c := clock.New()
	c.Freeze(time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC))
	fm.WithClock(c)
	if err := disk.Put(ctx, "r.csv", []byte("1,2")); err != nil {
		t.Fatal(err)
	}
	link, err := disk.TemporaryURL(ctx, "r.csv", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(link, "https://example.com/storage/signed/bare/r.csv?expires=1798192800&signature=") {
		t.Fatalf("TemporaryURL() = %s", link)
	}
	handler := fm.ServeSigned()
	serve := func() int {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, strings.TrimPrefix(link, "https://example.com"), nil))
		return w.Code
	}
	if code := serve(); code != http.StatusOK {
		t.Fatalf("a fresh link answered %d", code)
	}
	c.Travel(time.Hour + time.Second)
	if code := serve(); code != http.StatusForbidden {
		t.Fatalf("an expired link answered %d, want 403", code)
	}
	if _, err := disk.TemporaryURL(ctx, "r.csv", 0); err == nil {
		t.Fatal("a temporary URL with no lifetime was minted")
	}
}

// A driver that signs its own links is asked for one.
func TestATemporaryURLIsTheDriversWhenItCanSign(t *testing.T) {
	fm := NewFileSystem(&Config{Default: "signs", Disks: map[string]fsys.Disk{"signs": {Driver: "fs-test-bare"}}})
	if _, err := fm.Swap("signs", signingDriver{bareDriver{inner: fsys.NewMemoryStorage()}}); err != nil {
		t.Fatal(err)
	}
	disk, _ := fm.Disk()
	link, err := disk.TemporaryURL(context.Background(), "a.png", time.Minute)
	if err != nil || link != "https://bucket.test/a.png?ttl=60" {
		t.Fatalf("TemporaryURL() = %q, %v", link, err)
	}
}

type signingDriver struct{ bareDriver }

func (signingDriver) TemporaryURL(_ context.Context, p string, ttl time.Duration) (string, error) {
	return "https://bucket.test/" + p + "?ttl=" + strconv.Itoa(int(ttl.Seconds())), nil
}

// Swap stands a driver in for a disk — for every holder of the *Disk — and
// its restore puts back what was there, built or not.
func TestSwapAndRestore(t *testing.T) {
	ctx := context.Background()
	_, disk := bareDisk(t)
	fm := disk.fs
	if err := disk.Put(ctx, "real.txt", []byte("r")); err != nil {
		t.Fatal(err)
	}
	restore, err := fm.Swap("bare", fsys.NewMemoryStorage())
	if err != nil {
		t.Fatal(err)
	}
	if ok, _ := disk.Exists(ctx, "real.txt"); ok {
		t.Fatal("the swapped-in driver sees the real disk's file")
	}
	restore()
	if ok, _ := disk.Exists(ctx, "real.txt"); !ok {
		t.Fatal("restore did not put the real driver back")
	}
	if _, err := fm.Swap("nope", fsys.NewMemoryStorage()); err == nil {
		t.Fatal("swapping an unknown disk succeeded")
	}
}
