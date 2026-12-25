package storagetest_test

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"lemmego.org/app"
	"lemmego.org/apptest"
	"lemmego.org/fs"
	"lemmego.org/fs/storagetest"
	providersfs "lemmego.org/providers/fs"
)

var png = []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")

func newApp(t *testing.T) *apptest.App {
	return apptest.New(t,
		apptest.WithEnv(map[string]string{"APP_URL": "https://example.com", "APP_KEY": "storagetest-key", "STORAGE_PATH": t.TempDir()}),
		apptest.WithProviders(&providersfs.Provider{PublicDisk: "public", PublicEntireDisk: true}),
		apptest.WithRoutes(func(a app.App) {
			a.Router().Post("/avatar", func(c app.Context) error {
				stored, err := c.Store("avatar", "public", "avatars", app.StoreAs("ada"), app.FileTypes("image/*"))
				if err != nil {
					return err
				}
				return c.JSON(app.M{"path": stored.Path, "url": stored.URL})
			})
			a.Router().Get("/export", func(c app.Context) error {
				disk, err := c.Disk("local")
				if err != nil {
					return err
				}
				if err := disk.Put(c, "exports/r.csv", []byte("1,2")); err != nil {
					return err
				}
				link, err := disk.TemporaryURL(c, "exports/r.csv", 15*time.Minute)
				if err != nil {
					return err
				}
				return c.JSON(app.M{"link": link})
			})
		}),
	)
}

// An upload stored through c.Store lands on the fake, not on the disk, and
// the fake's URL is deterministic.
func TestAnUploadLandsOnTheFake(t *testing.T) {
	a := newApp(t)
	disk := storagetest.Fake(a, "public")
	a.Post("/avatar").File("avatar", "me.png", png).Send().
		AssertStatus(http.StatusOK).
		AssertJSONPath("path", "avatars/ada.png").
		AssertJSONPath("url", "https://storage.test/public/avatars/ada.png")
	disk.AssertExists("avatars/ada.png")
	disk.AssertMissing("avatars/someone-else.png")
	disk.AssertCount("avatars", 1)
	disk.AssertCount("", 1)
	if got := disk.Get("avatars/ada.png"); string(got) != string(png) {
		t.Fatalf("the fake holds %q", got)
	}
	if got := disk.URL("avatars/ada.png"); got != "https://storage.test/public/avatars/ada.png" {
		t.Fatalf("URL() = %q", got)
	}
}

// A temporary URL from the fake expires by the application's clock.
func TestATemporaryURLFollowsTheAppClock(t *testing.T) {
	a := newApp(t)
	a.FreezeTime(time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC))
	disk := storagetest.Fake(a, "local")
	resp := a.Get("/export").Send().AssertStatus(http.StatusOK)
	want := disk.TemporaryURL("exports/r.csv", 15*time.Minute)
	if want != "https://storage.test/local/exports/r.csv?expires=1798190100" {
		t.Fatalf("TemporaryURL() = %q", want)
	}
	resp.AssertJSONPath("link", want)
	if disk.Expired(want) {
		t.Fatal("a fresh link has expired")
	}
	a.Travel(16 * time.Minute)
	if !disk.Expired(want) {
		t.Fatal("the link outlived its 15 minutes on the application's clock")
	}
}

// Code holding the *fs.Disk from before the fake — resolved at boot, say —
// writes to the fake too.
func TestADiskResolvedBeforeTheFakeUsesIt(t *testing.T) {
	a := newApp(t)
	held, err := fs.Use(a.Ctx(), "public")
	if err != nil {
		t.Fatal(err)
	}
	disk := storagetest.Fake(a, "public")
	if err := held.Put(context.Background(), "x.txt", []byte("x")); err != nil {
		t.Fatal(err)
	}
	disk.AssertExists("x.txt")
}

// The real disk is back when the test that faked it ends.
func TestTheRealDiskIsBackAfterTheTest(t *testing.T) {
	a := newApp(t)
	fm, _ := app.Lookup[*fs.FileSystem](a.App())
	held, _ := fm.Disk("public")
	t.Run("faked", func(t *testing.T) {
		inner := apptest.New(t, apptest.WithProviders(&providersfs.Provider{}))
		storagetest.Fake(inner, "public")
	})
	// A fake on another App does not touch this one.
	if err := held.Put(context.Background(), "y.txt", []byte("y")); err != nil {
		t.Fatal(err)
	}
	if link, _ := held.URL(context.Background(), "y.txt"); !strings.HasPrefix(link, "https://example.com/storage/") {
		t.Fatalf("URL() = %q, want the real one", link)
	}
}

// A failed assertion says what the disk holds.
func TestAFailedAssertionListsTheFiles(t *testing.T) {
	a := newApp(t)
	disk := storagetest.Fake(a, "public")
	disk.Put("avatars/1.png", png)
	rec := &recorder{T: t}
	disk.WithT(rec).AssertExists("avatars/2.png")
	if !strings.Contains(rec.msg, "avatars/1.png") {
		t.Fatalf("failure %q does not list what is there", rec.msg)
	}
	rec = &recorder{T: t}
	disk.WithT(rec).AssertCount("avatars", 2)
	if !strings.Contains(rec.msg, "holds 1 files, want 2") {
		t.Fatalf("failure %q", rec.msg)
	}
}

type recorder struct {
	*testing.T
	msg string
}

func (r *recorder) Errorf(format string, args ...any) {
	r.msg = strings.TrimSpace(fmtSprintf(format, args...))
}
func (r *recorder) Helper() {}

var fmtSprintf = func(format string, args ...any) string { return fmt.Sprintf(format, args...) }
