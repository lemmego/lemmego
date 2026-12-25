package fs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	iofs "io/fs"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"lemmego.org/fsys"
	"lemmego.org/signedurl"
)

// Disk is one configured disk.
//
// It is a proxy for its driver: the driver — an S3 session, a GCS client
// with its credentials — is built the first time the disk does something, not
// when the application boots, so a configuration naming ten disks costs a
// process that touches one of them nothing for the other nine. A driver that
// fails to build is tried again on the next call rather than remembered as
// broken, since the usual cause is something the operator can fix (a key
// file, a credential) without a restart.
//
// Every method takes the caller's context, which reaches the driver's own
// request: a cancelled HTTP request cancels the S3 call it started.
//
// Paths are slash-separated and relative to the disk ("avatars/1.png"). A
// leading slash is dropped; a path with "..", "." or an empty segment in it
// is refused before any driver sees it, the same on every backend.
type Disk struct {
	name   string
	config fsys.Disk
	fs     *FileSystem

	mu     sync.Mutex
	driver atomic.Pointer[driverSlot]
}

type driverSlot struct{ driver fsys.Driver }

// Name is the disk's name in the configuration.
func (d *Disk) Name() string { return d.name }

// Driver names the disk's driver — "local", "s3" — as configured. It
// builds nothing.
func (d *Disk) Driver() string { return d.config.Driver }

// Backend is the disk's driver, built now if this is the first use, for what
// the disk does not offer — the S3 client of an *s3.S3Storage, say.
func (d *Disk) Backend() (fsys.Driver, error) {
	if slot := d.driver.Load(); slot != nil {
		return slot.driver, nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if slot := d.driver.Load(); slot != nil {
		return slot.driver, nil
	}
	driver, err := d.config.Open()
	if err != nil {
		return nil, fmt.Errorf("fs: building the %q disk: %w", d.name, err)
	}
	if driver == nil {
		return nil, fmt.Errorf("fs: the %q disk's driver %q built nothing", d.name, d.config.Driver)
	}
	d.driver.Store(&driverSlot{driver: driver})
	return driver, nil
}

// Built reports whether the disk's driver has been built — whether anything
// has used the disk yet.
func (d *Disk) Built() bool { return d.driver.Load() != nil }

// swap replaces the disk's driver and returns the one it had (nil if it was
// never built). It is how a test fake stands in for a disk.
func (d *Disk) swap(driver fsys.Driver) fsys.Driver {
	d.mu.Lock()
	defer d.mu.Unlock()
	var previous fsys.Driver
	if slot := d.driver.Load(); slot != nil {
		previous = slot.driver
	}
	if driver == nil {
		d.driver.Store(nil)
	} else {
		d.driver.Store(&driverSlot{driver: driver})
	}
	return previous
}

// ErrInvalidPath is what a path that is empty, absolute after its leading
// slash, or that contains ".", ".." or an empty segment is refused with.
var ErrInvalidPath = errors.New("fs: invalid path")

// clean is p as a disk path, or ErrInvalidPath.
func clean(p string) (string, error) {
	trimmed := strings.TrimPrefix(p, "/")
	if trimmed == "" || trimmed == "." || !iofs.ValidPath(trimmed) {
		return "", fmt.Errorf("%w %q: a disk path is relative and slash-separated, with no \".\", \"..\" or empty segment", ErrInvalidPath, p)
	}
	return trimmed, nil
}

func (d *Disk) prepare(p string) (fsys.Driver, string, error) {
	cleaned, err := clean(p)
	if err != nil {
		return nil, "", err
	}
	driver, err := d.Backend()
	if err != nil {
		return nil, "", err
	}
	return driver, cleaned, nil
}

// Read opens the file for reading; close what it returns. A missing file is
// an error wrapping fsys.ErrNotExist (and so os.ErrNotExist).
func (d *Disk) Read(ctx context.Context, path string) (io.ReadCloser, error) {
	driver, path, err := d.prepare(path)
	if err != nil {
		return nil, err
	}
	return driver.Open(ctx, path)
}

// Get reads the whole file.
func (d *Disk) Get(ctx context.Context, path string) ([]byte, error) {
	r, err := d.Read(ctx, path)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	return io.ReadAll(r)
}

// Write stores what r yields at path, streaming it to the backend.
func (d *Disk) Write(ctx context.Context, path string, r io.Reader) error {
	driver, path, err := d.prepare(path)
	if err != nil {
		return err
	}
	return driver.Write(ctx, path, r)
}

// Put stores data at path.
func (d *Disk) Put(ctx context.Context, path string, data []byte) error {
	return d.Write(ctx, path, bytes.NewReader(data))
}

// Delete removes the file. Removing one that is not there is not an error.
func (d *Disk) Delete(ctx context.Context, path string) error {
	driver, path, err := d.prepare(path)
	if err != nil {
		return err
	}
	return driver.Delete(ctx, path)
}

// Stat describes the file. A missing file is an error wrapping
// fsys.ErrNotExist.
func (d *Disk) Stat(ctx context.Context, path string) (fsys.FileInfo, error) {
	driver, path, err := d.prepare(path)
	if err != nil {
		return fsys.FileInfo{}, err
	}
	return driver.Stat(ctx, path)
}

// Exists reports whether a file is at path.
func (d *Disk) Exists(ctx context.Context, path string) (bool, error) {
	_, err := d.Stat(ctx, path)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, fsys.ErrNotExist) {
		return false, nil
	}
	return false, err
}

// Size is the file's length in bytes, from its metadata — a stat, a HEAD —
// without reading it.
func (d *Disk) Size(ctx context.Context, path string) (int64, error) {
	info, err := d.Stat(ctx, path)
	if err != nil {
		return 0, err
	}
	return info.Size, nil
}

// Copy copies src to dst on this disk: server-side when the driver can
// (fsys.Copier), by reading and writing otherwise.
func (d *Disk) Copy(ctx context.Context, src, dst string) error {
	driver, src, err := d.prepare(src)
	if err != nil {
		return err
	}
	if dst, err = clean(dst); err != nil {
		return err
	}
	if copier, ok := driver.(fsys.Copier); ok {
		return copier.Copy(ctx, src, dst)
	}
	r, err := driver.Open(ctx, src)
	if err != nil {
		return err
	}
	defer r.Close()
	return driver.Write(ctx, dst, r)
}

// Move moves src to dst on this disk: in one operation when the driver can
// (fsys.Mover), as a copy and a delete otherwise.
func (d *Disk) Move(ctx context.Context, src, dst string) error {
	driver, cleanSrc, err := d.prepare(src)
	if err != nil {
		return err
	}
	cleanDst, err := clean(dst)
	if err != nil {
		return err
	}
	if mover, ok := driver.(fsys.Mover); ok {
		return mover.Move(ctx, cleanSrc, cleanDst)
	}
	if err := d.Copy(ctx, cleanSrc, cleanDst); err != nil {
		return err
	}
	return driver.Delete(ctx, cleanSrc)
}

// URL is the file's permanent public address: APP_URL and the prefix a
// served local disk is mounted at, or a bucket's public or CDN base (the
// disk's "url" setting). It does no I/O. A disk nothing serves publicly —
// a private bucket, the local disk that is not mounted — answers an error
// wrapping fsys.ErrUnsupported that says what to set, rather than a
// filesystem path or a link that will not work.
func (d *Disk) URL(ctx context.Context, path string) (string, error) {
	driver, path, err := d.prepare(path)
	if err != nil {
		return "", err
	}
	urler, ok := driver.(fsys.URLer)
	if !ok {
		return "", fmt.Errorf("fs: the %q disk (driver %q) has no public URLs; use TemporaryURL: %w",
			d.name, d.config.Driver, fsys.ErrUnsupported)
	}
	return urler.URL(ctx, path)
}

// TemporaryURL is a link to the file that stops working after ttl.
//
// A driver that signs its own links (fsys.TemporaryURLer: S3-compatible
// storage, GCS) presigns one, locally and without a request. Any other disk —
// local, memory, a driver of your own — gets a link to the framework's signed
// storage route (APP_URL + /storage/signed/<disk>/<path>), signed with
// APP_KEY and expiring by the application's clock; fs.Provider serves it.
// With no APP_URL or APP_KEY that is an error saying which is missing.
func (d *Disk) TemporaryURL(ctx context.Context, path string, ttl time.Duration) (string, error) {
	if ttl <= 0 {
		return "", fmt.Errorf("fs: a temporary URL needs a positive lifetime, got %s", ttl)
	}
	driver, path, err := d.prepare(path)
	if err != nil {
		return "", err
	}
	if signer, ok := driver.(fsys.TemporaryURLer); ok {
		return signer.TemporaryURL(ctx, path, ttl)
	}
	return d.fs.signedURL(ctx, d.name, path, ttl)
}

// signedURL is a link to the signed storage route for path on disk.
func (fm *FileSystem) signedURL(ctx context.Context, disk, path string, ttl time.Duration) (string, error) {
	cfg := fm.configuration()
	switch {
	case cfg.URL == "":
		return "", fmt.Errorf("fs: the %q disk signs no links of its own, and a link to the signed storage route needs the application's URL (APP_URL): %w", disk, fsys.ErrUnsupported)
	case cfg.Key == "":
		return "", fmt.Errorf("fs: the %q disk signs no links of its own, and a link to the signed storage route is signed with APP_KEY, which is not set: %w", disk, signedurl.ErrNoSecret)
	}
	link := fsys.JoinURL(strings.TrimRight(cfg.URL, "/")+cfg.signedPrefix(), disk+"/"+path)
	return signedurl.Sign(link, []byte(cfg.Key), fm.now(ctx).Add(ttl))
}
