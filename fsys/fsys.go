// Package fsys is the storage driver contract: the four operations every
// backend has, the optional ones some backends add, and the registry a disk's
// configuration selects a driver from.
//
// An application rarely touches this package. It reads and writes through
// lemmego.org/fs, whose *fs.Disk builds a driver on first use and adds what a
// driver need not: whole-file reads and writes, existence checks, copies and
// moves where the backend has none, public and temporary URLs. This package is
// what a driver author implements, and it is the standard library only, so
// that describing a disk links no cloud SDK.
package fsys

import (
	"context"
	"errors"
	"io"
	iofs "io/fs"
	"time"
)

const (
	DRIVER_MEMORY = "memory"
	DRIVER_LOCAL  = "local"
	DRIVER_GCS    = "gcs"
	DRIVER_S3     = "s3"
)

// Driver is a storage backend.
//
// Four methods, each taking the caller's context so that a cancelled request
// or a deadline reaches the backend's own request: an S3 PUT abandoned with
// the HTTP request that started it, rather than left running after the client
// has gone. Everything else a disk offers is built on these four, or on an
// optional capability below that a driver adds when its backend does it
// better — a server-side copy, a presigned URL.
//
// Paths are slash-separated and relative to the disk's root ("avatars/1.png").
// *fs.Disk cleans and checks them before a driver sees one, so a driver may
// rely on never being handed "../" or a leading slash; one that is used on its
// own should still refuse a path that leaves its root, as the local driver
// does.
type Driver interface {
	// Open returns the file's contents for reading. A missing file is an
	// error wrapping ErrNotExist.
	Open(ctx context.Context, path string) (io.ReadCloser, error)

	// Write stores everything r yields at path, replacing any file there,
	// and creating whatever a backend needs above it (a local directory).
	// It reads r to the end or until an error, and never buffers the whole
	// of it unless the backend cannot do otherwise; a reader that fails
	// leaves no partial file behind where the backend allows that.
	Write(ctx context.Context, path string, r io.Reader) error

	// Delete removes the file at path. Removing a file that is not there is
	// not an error — which is what object stores do anyway, and what lets
	// cleanup after a failed write run without asking first.
	Delete(ctx context.Context, path string) error

	// Stat describes the file at path. A missing file is an error wrapping
	// ErrNotExist.
	Stat(ctx context.Context, path string) (FileInfo, error)
}

// FileInfo describes a stored file.
type FileInfo struct {
	// Path is the file's path on the disk, as it was asked for.
	Path string
	// Size is the length of the file in bytes.
	Size int64
	// ModTime is when the file was last written, as the backend records it.
	ModTime time.Time
	// ContentType is the media type the backend stored with the file, or ""
	// when it keeps none (a local disk).
	ContentType string
}

var (
	// ErrNotExist is what a missing file's error wraps. It is io/fs's, so
	// errors.Is(err, os.ErrNotExist) and errors.Is(err, fs.ErrNotExist)
	// both hold for it.
	ErrNotExist = iofs.ErrNotExist

	// ErrUnsupported is what an error wraps when a disk cannot do what was
	// asked — a public URL for a disk nothing serves, say. It is the
	// standard library's, so errors.Is(err, errors.ErrUnsupported) holds.
	ErrUnsupported = errors.ErrUnsupported
)

// URLer is a driver that knows a file's public URL: a local disk served over
// HTTP, or a bucket with a public or CDN base. It answers without I/O.
type URLer interface {
	URL(ctx context.Context, path string) (string, error)
}

// TemporaryURLer is a driver that can mint a link to a file that stops
// working after ttl — a presigned GET on S3-compatible storage and GCS. It
// signs locally, with no request to the backend.
//
// A driver without one still gets temporary URLs from *fs.Disk, through the
// framework's signed storage route, when the application has an APP_URL and
// an APP_KEY.
type TemporaryURLer interface {
	TemporaryURL(ctx context.Context, path string, ttl time.Duration) (string, error)
}

// Copier is a driver that copies without the bytes passing through the
// process: a server-side copy on an object store, a file copy on a disk.
// Without one, *fs.Disk copies by reading and writing.
type Copier interface {
	Copy(ctx context.Context, src, dst string) error
}

// Mover is a driver that moves a file in one operation — a rename on a local
// disk. Without one, *fs.Disk copies and then deletes.
type Mover interface {
	Move(ctx context.Context, src, dst string) error
}
