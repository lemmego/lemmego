package app

import (
	"context"
	"io"
	"time"
)

// Disk is one storage disk, as the core sees it: what c.Disk and
// App.FileSystem().Disk return, and what c.Store writes through.
//
// It is declared here rather than imported, and the reason is measured
// rather than stylistic: the disks live in lemmego.org/fs, over drivers in
// lemmego.org/fsys and its subpackages, and this package is imported by
// every application and module whether or not it ever stores a file. The
// method set is the standard library only, so fs's concrete *fs.Disk
// satisfies it structurally — nothing is converted or wrapped — and the core
// links no storage code at all. app/deps_test.go asserts that, because an
// interface declared in the wrong package is precisely how that would come
// back.
//
// Every method takes the caller's context, and a handler passes its *Ctx,
// which is one: a cancelled request cancels the S3 call it started. Code that
// wants the concrete disk — for its Stat, or its driver — uses fs.Use(ctx,
// name), which returns the same disk as *fs.Disk.
//
// Paths are slash-separated and relative to the disk ("avatars/1.png").
type Disk interface {
	// Name is the disk's name in the configuration.
	Name() string
	// Driver names the disk's driver: "local", "s3", "gcs", "memory".
	Driver() string

	// Read opens a file for reading; close what it returns. A missing file is
	// an error wrapping os.ErrNotExist.
	Read(ctx context.Context, path string) (io.ReadCloser, error)
	// Get reads a whole file.
	Get(ctx context.Context, path string) ([]byte, error)
	// Write stores what r yields at path, streaming it to the backend.
	Write(ctx context.Context, path string, r io.Reader) error
	// Put stores data at path.
	Put(ctx context.Context, path string, data []byte) error
	// Delete removes a file; removing one that is not there is not an error.
	Delete(ctx context.Context, path string) error
	// Exists reports whether a file is at path.
	Exists(ctx context.Context, path string) (bool, error)
	// Size is a file's length in bytes, without reading it.
	Size(ctx context.Context, path string) (int64, error)
	// Copy copies src to dst on this disk.
	Copy(ctx context.Context, src, dst string) error
	// Move moves src to dst on this disk.
	Move(ctx context.Context, src, dst string) error

	// URL is a file's permanent public URL, or an error saying the disk has
	// none (a private bucket, a local disk nothing serves).
	URL(ctx context.Context, path string) (string, error)
	// TemporaryURL is a link to a file that stops working after ttl: a
	// presigned URL on S3-compatible storage and GCS, a link to the signed
	// storage route otherwise.
	TemporaryURL(ctx context.Context, path string, ttl time.Duration) (string, error)
}

// FileSystem resolves a Disk by name, or the configured default when no name
// is given. It builds nothing: a disk's driver is built when it is first used.
//
// An implementation is registered under this interface by fs.Provider. An
// application that never registered it gets a nil FileSystem rather than a
// panic, and c.Disk and c.Store say so.
type FileSystem interface {
	Disk(name ...string) (Disk, error)
}
