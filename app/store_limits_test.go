package app

import (
	"bytes"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"

	"lemmego.org/config"
	"lemmego.org/shared"
)

func storeContextWith(t *testing.T, env map[string]string, filename string, contents []byte) (*Ctx, *memDisk) {
	t.Helper()
	disk := newMemDisk("public")
	a := Configure(WithEnv(env))
	registerTestService[FileSystem](t, a, memFileSystem{disk: disk})
	return NewContext(a, httptest.NewRecorder(), multipartRequest(t, filename, contents)), disk
}

var (
	storeSVG  = []byte(`<?xml version="1.0"?><svg xmlns="http://www.w3.org/2000/svg"><script>alert(document.cookie)</script></svg>`)
	storeText = []byte("just some notes, nothing more")
	storePDF  = []byte("%PDF-1.7\n%\xe2\xe3\xcf\xd3\n1 0 obj\n<<>>\nendobj\n")
)

func refused(t *testing.T, err error, field string) {
	t.Helper()
	var invalid shared.ValidationErrors
	if !errors.As(err, &invalid) || len(invalid[field]) == 0 {
		t.Fatalf("err = %v, want a validation error under %q", err, field)
	}
}

// With no rules on the call, c.Store refuses what the application's upload
// limits refuse: anything over 10 MB, and anything but JPEG, PNG, GIF, WebP
// and PDF — an SVG, which can carry script, among them.
func TestStoreAppliesTheUploadDefaults(t *testing.T) {
	for _, tc := range []struct {
		name string
		body []byte
	}{
		{"svg", storeSVG},
		{"text", storeText},
		{"html", []byte("<html><script>alert(1)</script>")},
		{"over 10MB", append(append([]byte(nil), storePNG...), bytes.Repeat([]byte{0}, 10<<20)...)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, disk := storeContextWith(t, nil, "x.png", tc.body)
			_, err := c.Store("file", "", "uploads")
			refused(t, err, "file")
			if len(disk.files) != 0 {
				t.Fatalf("a refused upload was written: %v", disk.files)
			}
		})
	}
	for _, body := range [][]byte{storePNG, storePDF} {
		c, _ := storeContextWith(t, nil, "x", body)
		if _, err := c.Store("file", "", "uploads"); err != nil {
			t.Fatalf("a default type was refused: %v", err)
		}
	}
}

// UPLOAD_MAX_SIZE and UPLOAD_ALLOWED_TYPES change the defaults.
func TestStoreReadsTheUploadLimitsFromTheEnvironment(t *testing.T) {
	env := map[string]string{"UPLOAD_MAX_SIZE": "1KB", "UPLOAD_ALLOWED_TYPES": "text/plain, image/*"}
	c, _ := storeContextWith(t, env, "notes.txt", storeText)
	if _, err := c.Store("file", "", "uploads"); err != nil {
		t.Fatalf("a configured type was refused: %v", err)
	}
	c, _ = storeContextWith(t, env, "x.pdf", storePDF)
	_, err := c.Store("file", "", "uploads")
	refused(t, err, "file")
	c, _ = storeContextWith(t, env, "x.png", append(append([]byte(nil), storePNG...), bytes.Repeat([]byte{0}, 2<<10)...))
	_, err = c.Store("file", "", "uploads")
	refused(t, err, "file")
}

// MaxSize and FileTypes on a call replace the limits, higher or lower, and
// AnyType lifts the type rule.
func TestStoreOptionsOverrideTheUploadLimits(t *testing.T) {
	big := append(append([]byte(nil), storePNG...), bytes.Repeat([]byte{0}, 11<<20)...)
	c, _ := storeContextWith(t, nil, "x.png", big)
	if _, err := c.Store("file", "", "uploads", MaxSize(20<<20)); err != nil {
		t.Fatalf("MaxSize raising the limit was refused: %v", err)
	}
	c, _ = storeContextWith(t, nil, "x.png", append(append([]byte(nil), storePNG...), bytes.Repeat([]byte{0}, 4<<10)...))
	_, err := c.Store("file", "", "uploads", MaxSize(1<<10))
	refused(t, err, "file")

	c, _ = storeContextWith(t, nil, "notes.txt", storeText)
	if _, err := c.Store("file", "", "uploads", FileTypes("text/plain")); err != nil {
		t.Fatalf("FileTypes widening the types was refused: %v", err)
	}
	c, _ = storeContextWith(t, nil, "x.pdf", storePDF)
	_, err = c.Store("file", "", "uploads", FileTypes("image/*"))
	refused(t, err, "file")

	c, disk := storeContextWith(t, nil, "page.html", []byte("<html><body>hi</body></html>"))
	stored, err := c.Store("file", "", "uploads", AnyType())
	if err != nil {
		t.Fatalf("AnyType refused HTML: %v", err)
	}
	if !strings.HasSuffix(stored.Path, ".html") || len(disk.files) != 1 {
		t.Fatalf("stored %+v", stored)
	}
}

// An unreadable limit stops the boot with the rest of the configuration's
// problems, which config:check reports.
func TestInvalidUploadLimitsAreConfigurationProblems(t *testing.T) {
	for env, key := range map[string]string{"ten megabytes": "UPLOAD_MAX_SIZE", "image": "UPLOAD_ALLOWED_TYPES", "*/*": "UPLOAD_ALLOWED_TYPES", "0": "UPLOAD_MAX_SIZE"} {
		a := Configure(WithEnv(map[string]string{key: env}))
		err := a.Boot()
		var problems config.Problems
		if !errors.As(err, &problems) || !strings.Contains(err.Error(), key) {
			t.Errorf("%s=%q: Boot() = %v, want a configuration problem naming %s", key, env, err, key)
		}
	}
}

func TestBytesReadsSizes(t *testing.T) {
	for in, want := range map[string]int64{"1048576": 1 << 20, "10MB": 10 << 20, "512kb": 512 << 10, "1.5GB": 3 << 29, "2 MiB": 2 << 20, "64K": 64 << 10, "100B": 100} {
		if got, err := config.Bytes(in); err != nil || got != want {
			t.Errorf("Bytes(%q) = %d, %v, want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"", "MB", "-1MB", "ten", "10TB", "0"} {
		if _, err := config.Bytes(in); err == nil {
			t.Errorf("Bytes(%q) accepted", in)
		}
	}
}
