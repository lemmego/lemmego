package app

import (
	"bytes"
	"errors"
	"net/http/httptest"
	"path"
	"regexp"
	"strings"
	"testing"

	"lemmego.org/shared"
)

var storePNG = []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")

func storeContext(t *testing.T, disk *memDisk, filename string, contents []byte) *Ctx {
	t.Helper()
	a := Configure()
	registerTestService[FileSystem](t, a, memFileSystem{disk: disk})
	return NewContext(a, httptest.NewRecorder(), multipartRequest(t, filename, contents))
}

// The stored name is random with the extension of what the bytes are, never
// what the client called the file; the answer says where it went, and the
// file goes to the disk as the upload itself — a seekable file the driver can
// read in parts — rather than a copy read into memory.
func TestStoreNamesTheFileFromItsContent(t *testing.T) {
	disk := newMemDisk("public")
	disk.baseURL = "https://example.com/storage"
	c := storeContext(t, disk, "payload.php", storePNG)

	stored, err := c.Store("file", "public", "/avatars/")
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^avatars/[0-9a-f]{32}\.png$`).MatchString(stored.Path) {
		t.Fatalf("stored at %q, want avatars/<random>.png", stored.Path)
	}
	if stored.Disk != "public" || stored.ContentType != "image/png" || stored.Size != int64(len(storePNG)) ||
		stored.ClientName != "payload.php" || stored.URL != "https://example.com/storage/"+stored.Path {
		t.Fatalf("Stored = %+v", stored)
	}
	if got := disk.files[stored.Path]; !bytes.Equal(got, storePNG) {
		t.Fatalf("disk holds %q", got)
	}
	if len(disk.writers) != 1 || !strings.Contains(disk.writers[0], "multipart") && !strings.Contains(disk.writers[0], "os.File") {
		t.Fatalf("the disk was handed %v, want the multipart file itself", disk.writers)
	}
}

// StoreAs is the server's name, with the sniffed extension added when it has
// none; a name with a path in it is refused.
func TestStoreAsNamesTheFile(t *testing.T) {
	disk := newMemDisk("public")
	c := storeContext(t, disk, "x.png", storePNG)
	stored, err := c.Store("file", "", "avatars", StoreAs("user-7"))
	if err != nil {
		t.Fatal(err)
	}
	if stored.Path != "avatars/user-7.png" || stored.URL != "" {
		t.Fatalf("Stored = %+v, want avatars/user-7.png with no URL on a disk that has none", stored)
	}
	c = storeContext(t, newMemDisk("public"), "x.png", storePNG)
	if _, err := c.Store("file", "", "avatars", StoreAs("../etc/passwd")); err == nil {
		t.Fatal("StoreAs with a path in it was accepted")
	}
}

// A rule that fails, and a missing file, are validation errors under the
// field's name — what a handler returns as a 422 — and nothing is written.
func TestStoreValidates(t *testing.T) {
	for _, tc := range []struct {
		name  string
		field string
		opts  []StoreOption
		body  []byte
	}{
		{"too large", "file", []StoreOption{MaxSize(4)}, storePNG},
		{"wrong type", "file", []StoreOption{FileTypes("image/jpeg", "application/pdf")}, storePNG},
		{"wrong family", "file", []StoreOption{FileTypes("video/*")}, storePNG},
		{"html under .png", "file", []StoreOption{FileTypes("image/*")}, []byte("<html><script>alert(1)</script>")},
		{"no file", "avatar", nil, storePNG},
	} {
		t.Run(tc.name, func(t *testing.T) {
			disk := newMemDisk("public")
			c := storeContext(t, disk, "x.png", tc.body)
			_, err := c.Store(tc.field, "", "avatars", tc.opts...)
			var invalid shared.ValidationErrors
			if !errors.As(err, &invalid) || len(invalid[tc.field]) == 0 {
				t.Fatalf("err = %v, want validation errors under %q", err, tc.field)
			}
			if len(disk.files) != 0 {
				t.Fatalf("a refused upload was written: %v", disk.files)
			}
		})
	}
	disk := newMemDisk("public")
	c := storeContext(t, disk, "x.png", storePNG)
	if _, err := c.Store("file", "", "avatars", MaxSize(1<<20), FileTypes("image/*")); err != nil {
		t.Fatalf("an upload within the rules was refused: %v", err)
	}
}

// StoreFile stores a file in hand, under the same rules.
func TestStoreFileStoresAHeader(t *testing.T) {
	disk := newMemDisk("public")
	c := storeContext(t, disk, "x.png", storePNG)
	_, header, err := c.FormFile("file")
	if err != nil {
		t.Fatal(err)
	}
	stored, err := c.StoreFile(header, "", "gallery")
	if err != nil || path.Dir(stored.Path) != "gallery" || path.Ext(stored.Path) != ".png" {
		t.Fatalf("StoreFile = %+v, %v", stored, err)
	}
}

// A sniffed type is named with the extension people expect, not the first
// the system's MIME table sorts to: on macOS that was .jfif for a JPEG,
// .conf for plain text and .m4v for an MP4.
func TestStoredFilesHaveTheUsualExtension(t *testing.T) {
	for contentType, want := range map[string]string{
		"image/jpeg": ".jpg", "image/png": ".png", "image/gif": ".gif", "image/webp": ".webp",
		"application/pdf": ".pdf", "text/plain; charset=utf-8": ".txt", "text/html; charset=utf-8": ".html",
		"video/mp4": ".mp4", "audio/mpeg": ".mp3", "application/zip": ".zip", "text/csv": ".csv",
		"application/octet-stream": ".bin",
	} {
		if got := extensionFor(contentType); got != want {
			t.Errorf("extensionFor(%q) = %q, want %q", contentType, got, want)
		}
	}
}
