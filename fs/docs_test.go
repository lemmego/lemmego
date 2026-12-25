package fs_test

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"lemmego.org/app"
	"lemmego.org/apptest"
	"lemmego.org/fs"
	"lemmego.org/fs/storagetest"
	"lemmego.org/fsys"
	"lemmego.org/fsys/fsystest"
	"lemmego.org/media"
)

// The File System page, compiled: every call it shows, with the arguments it
// shows them with. Nothing here runs; the compiler is the check.
var (
	_ = documentedHandler
	_ = documentedContextCalls
	_ = documentedTest
	_ = documentedDriver
)

func documentedHandler(c app.Context) error {
	disk, err := c.Disk("public")
	if err != nil {
		return err
	}
	_ = disk.Put(c, "avatars/42.jpg", []byte("x"))
	stored, err := c.Store("avatar", "public", "avatars",
		app.MaxSize(2<<20), app.FileTypes("image/png", "image/jpeg", "image/webp"), app.StoreAs("user-42"))
	_, _, _, _, _, _ = stored.Disk, stored.Path, stored.URL, stored.Size, stored.ContentType, stored.ClientName
	_, _ = c.StoreFile(nil, "public", "gallery")
	_, _ = disk.TemporaryURL(c, "exports/2026-12.csv", 15*time.Minute)
	_, _ = media.New(media.Options{Store: disk})
	return err
}

func documentedContextCalls(ctx context.Context) {
	disk, _ := fs.Use(ctx, "s3")
	_, _ = disk.Get(ctx, "a")
	_ = disk.Write(ctx, "a", strings.NewReader("streamed"))
	var r io.ReadCloser
	r, _ = disk.Read(ctx, "a")
	_ = r
	_, _ = disk.Exists(ctx, "a")
	_, _ = disk.Size(ctx, "a")
	var info fsys.FileInfo
	info, _ = disk.Stat(ctx, "a")
	_ = info
	_ = disk.Delete(ctx, "a")
	_ = disk.Copy(ctx, "a", "b")
	_ = disk.Move(ctx, "a", "b")
	_, _ = disk.URL(ctx, "a")
	_, _ = fs.URL(ctx, "public", "a")
	_, _ = fs.TemporaryURL(ctx, "s3", "a", time.Minute)
	var _ app.Disk = disk
}

func documentedTest(t *testing.T, a *apptest.App, png []byte) {
	disk := storagetest.Fake(a, "public")
	a.Post("/settings/avatar").File("avatar", "me.png", png).Field("caption", "Me").Send()
	disk.AssertExists("avatars/42.png")
	disk.AssertMissing("avatars/old.png")
	disk.AssertCount("avatars", 1)
	disk.AssertEmpty()
	_ = disk.URL("avatars/42.png")
	link := disk.TemporaryURL("a", time.Minute)
	_ = disk.Expired(link)
	_ = disk.Get("avatars/42.png")
	disk.Put("x", png)
}

func documentedDriver(t *testing.T) {
	fsystest.Driver(t, func(t *testing.T) fsys.Driver { return fsys.NewMemoryStorage() })
	var (
		_ fsys.Copier         = (*fsys.MemoryStorage)(nil)
		_ fsys.Mover          = (*fsys.MemoryStorage)(nil)
		_ fsys.URLer          = (*fsys.LocalStorage)(nil)
		_ fsys.TemporaryURLer = nil
	)
}
