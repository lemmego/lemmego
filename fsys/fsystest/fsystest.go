// Package fsystest is the contract every storage driver keeps, as a test a
// driver's own package runs:
//
//	func TestContract(t *testing.T) {
//	    fsystest.Driver(t, func(t *testing.T) fsys.Driver { return mydriver.New(t.TempDir()) })
//	}
//
// It checks the four methods of fsys.Driver and whichever optional
// capabilities the driver has, the way *fs.Disk relies on them.
package fsystest

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"lemmego.org/fsys"
)

// Open returns an empty disk for one subtest.
type Open func(t *testing.T) fsys.Driver

// Driver runs the contract against disks from open.
func Driver(t *testing.T, open Open) {
	t.Run("a written file reads back", func(t *testing.T) { roundTrip(t, open(t)) })
	t.Run("a write replaces the file", func(t *testing.T) { replace(t, open(t)) })
	t.Run("a missing file is ErrNotExist", func(t *testing.T) { missing(t, open(t)) })
	t.Run("deleting a missing file is not an error", func(t *testing.T) { deleteMissing(t, open(t)) })
	t.Run("a failing reader leaves the old file", func(t *testing.T) { failedWrite(t, open(t)) })
	t.Run("a cancelled context stops the call", func(t *testing.T) { cancelled(t, open(t)) })
	t.Run("capabilities", func(t *testing.T) { capabilities(t, open(t)) })
}

func write(t *testing.T, d fsys.Driver, path, body string) {
	t.Helper()
	if err := d.Write(context.Background(), path, strings.NewReader(body)); err != nil {
		t.Fatalf("Write(%q): %v", path, err)
	}
}

func read(t *testing.T, d fsys.Driver, path string) string {
	t.Helper()
	r, err := d.Open(context.Background(), path)
	if err != nil {
		t.Fatalf("Open(%q): %v", path, err)
	}
	defer r.Close()
	data, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("reading %q: %v", path, err)
	}
	return string(data)
}

func roundTrip(t *testing.T, d fsys.Driver) {
	body := strings.Repeat("lemmego ", 1<<14) // 128 KiB, more than one buffer
	write(t, d, "nested/dir/file.txt", body)
	if got := read(t, d, "nested/dir/file.txt"); got != body {
		t.Fatalf("read back %d bytes, want %d", len(got), len(body))
	}
	info, err := d.Stat(context.Background(), "nested/dir/file.txt")
	if err != nil {
		t.Fatal(err)
	}
	if info.Size != int64(len(body)) {
		t.Errorf("Stat size %d, want %d", info.Size, len(body))
	}
	if info.ModTime.IsZero() {
		t.Error("Stat has no modification time")
	}
	if err := d.Delete(context.Background(), "nested/dir/file.txt"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Stat(context.Background(), "nested/dir/file.txt"); !errors.Is(err, fsys.ErrNotExist) {
		t.Fatalf("Stat after Delete: %v, want ErrNotExist", err)
	}
}

func replace(t *testing.T, d fsys.Driver) {
	write(t, d, "a.txt", "first, and longer")
	write(t, d, "a.txt", "second")
	if got := read(t, d, "a.txt"); got != "second" {
		t.Fatalf("read %q after a second write, want %q", got, "second")
	}
}

func missing(t *testing.T, d fsys.Driver) {
	if _, err := d.Open(context.Background(), "nope.txt"); !errors.Is(err, fsys.ErrNotExist) {
		t.Errorf("Open of a missing file: %v, want ErrNotExist", err)
	}
	if _, err := d.Stat(context.Background(), "nope.txt"); !errors.Is(err, fsys.ErrNotExist) {
		t.Errorf("Stat of a missing file: %v, want ErrNotExist", err)
	}
}

func deleteMissing(t *testing.T, d fsys.Driver) {
	if err := d.Delete(context.Background(), "never/written.txt"); err != nil {
		t.Fatalf("Delete of a missing file: %v", err)
	}
}

func failedWrite(t *testing.T, d fsys.Driver) {
	write(t, d, "kept.txt", "before")
	broken := io.MultiReader(strings.NewReader("partial"), iotest.ErrReader(errors.New("client went away")))
	if err := d.Write(context.Background(), "kept.txt", broken); err == nil {
		t.Fatal("a write from a failing reader succeeded")
	}
	if got := read(t, d, "kept.txt"); got != "before" {
		t.Fatalf("after a failed write the file reads %q, want the old %q", got, "before")
	}
}

func cancelled(t *testing.T, d fsys.Driver) {
	write(t, d, "c.txt", "x")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := d.Write(ctx, "d.txt", strings.NewReader("y")); err == nil {
		t.Error("Write on a cancelled context succeeded")
	}
	if r, err := d.Open(ctx, "c.txt"); err == nil {
		// A driver may open lazily and fail on the first read instead.
		_, err = io.ReadAll(r)
		r.Close()
		if err == nil {
			t.Error("Open and read on a cancelled context succeeded")
		}
	}
}

func capabilities(t *testing.T, d fsys.Driver) {
	ctx := context.Background()
	if c, ok := d.(fsys.Copier); ok {
		write(t, d, "src.txt", "copied")
		if err := c.Copy(ctx, "src.txt", "copies/dst.txt"); err != nil {
			t.Fatalf("Copy: %v", err)
		}
		if got := read(t, d, "copies/dst.txt"); got != "copied" {
			t.Errorf("copy reads %q", got)
		}
		if got := read(t, d, "src.txt"); got != "copied" {
			t.Errorf("source after copy reads %q", got)
		}
		if err := c.Copy(ctx, "absent.txt", "x.txt"); !errors.Is(err, fsys.ErrNotExist) {
			t.Errorf("Copy of a missing file: %v, want ErrNotExist", err)
		}
	}
	if m, ok := d.(fsys.Mover); ok {
		write(t, d, "from.txt", "moved")
		if err := m.Move(ctx, "from.txt", "moved/to.txt"); err != nil {
			t.Fatalf("Move: %v", err)
		}
		if got := read(t, d, "moved/to.txt"); got != "moved" {
			t.Errorf("moved file reads %q", got)
		}
		if _, err := d.Stat(ctx, "from.txt"); !errors.Is(err, fsys.ErrNotExist) {
			t.Errorf("source after move: %v, want ErrNotExist", err)
		}
	}
	if u, ok := d.(fsys.TemporaryURLer); ok {
		link, err := u.TemporaryURL(ctx, "a b.txt", time.Minute)
		if err != nil {
			t.Fatalf("TemporaryURL: %v", err)
		}
		if link == "" || !bytes.Contains([]byte(link), []byte("a%20b.txt")) {
			t.Errorf("TemporaryURL %q does not name the escaped path", link)
		}
	}
}
