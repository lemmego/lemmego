// Package fs is the application's storage: named disks over the drivers in
// lemmego.org/fsys — a local directory, S3-compatible buckets, GCS, memory —
// with public and temporary URLs, and a fake for tests in fs/storagetest.
//
// A handler reaches a disk through the request:
//
//	disk, err := c.Disk("s3")
//	err = disk.Put(c, "exports/report.csv", data)
//	link, err := disk.TemporaryURL(c, "exports/report.csv", 15*time.Minute)
//
// and stores an upload with c.Store("avatar", "public", "avatars"). Code that
// holds a context rather than a request uses fs.Use(ctx, "s3").
package fs

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"lemmego.org/app"
	"lemmego.org/clock"
	"lemmego.org/fsys"
)

// FileSystem is the application's disks by name.
//
// Every configured disk is a *Disk from the start, and none of them has a
// driver until it is first used (see Disk), so building a FileSystem costs a
// map of small structs however many disks are configured — boot does not grow
// with the configuration, and an S3 disk a process never touches never
// creates an S3 session.
type FileSystem struct {
	cfg   *Config
	disks map[string]*Disk
	clock *clock.Clock
}

// NewFileSystem creates a FileSystem over the disks cfg describes. A nil cfg
// is DefaultConfig: the local and public disks under ./storage.
func NewFileSystem(cfg *Config) *FileSystem {
	if cfg == nil {
		defaults := DefaultConfig()
		cfg = &defaults
	}
	fm := &FileSystem{cfg: cfg, disks: make(map[string]*Disk, len(cfg.Disks))}
	for name, disk := range cfg.Disks {
		fm.disks[name] = &Disk{name: name, config: disk, fs: fm}
	}
	return fm
}

// WithClock has temporary URLs expire by c — the application's clock, which
// a test can freeze or move — rather than by the system's.
func (fm *FileSystem) WithClock(c *clock.Clock) *FileSystem {
	fm.clock = c
	return fm
}

func (fm *FileSystem) now(ctx context.Context) time.Time {
	if fm.clock != nil {
		return fm.clock.Now()
	}
	return app.Now(ctx)
}

// Disk returns the named disk, or the default one when no name is given. It
// builds no driver: that happens when the disk is first used.
func (fm *FileSystem) Disk(diskName ...string) (*Disk, error) {
	cfg := fm.configuration()
	name := cfg.Default
	if len(diskName) > 0 && diskName[0] != "" {
		name = diskName[0]
	}
	if name == "" {
		return nil, errors.New("fs: no disk named and no default disk configured")
	}
	if disk, ok := fm.disks[name]; ok {
		return disk, nil
	}
	return nil, fmt.Errorf("fs: no disk named %q is configured (have: %s)", name, strings.Join(fm.Names(), ", "))
}

// Names lists the configured disks, sorted.
func (fm *FileSystem) Names() []string {
	return slices.Sorted(maps.Keys(fm.disks))
}

// Swap puts driver behind the named disk and returns a function that puts
// back what was there. It is what fs/storagetest's fake is built on, and is
// for tests: every holder of the *Disk sees the swap at once.
func (fm *FileSystem) Swap(name string, driver fsys.Driver) (restore func(), err error) {
	disk, err := fm.Disk(name)
	if err != nil {
		return nil, err
	}
	previous := disk.swap(driver)
	return func() { disk.swap(previous) }, nil
}

// configuration tolerates a FileSystem built as a zero value rather than by
// NewFileSystem, or with a nil configuration.
func (fm *FileSystem) configuration() *Config {
	if fm.cfg == nil {
		cfg := DefaultConfig()
		return &cfg
	}
	return fm.cfg
}

// Use returns the named disk (the default with no name) of the application
// ctx belongs to — a request's context, a job's, anything built from
// app.WithApp — for code that holds a context rather than a request:
//
//	disk, err := fs.Use(ctx, "s3")
func Use(ctx context.Context, name ...string) (*Disk, error) {
	a, ok := app.FromContext(ctx)
	if !ok {
		return nil, errors.New("fs: the context belongs to no application, so it has no disks")
	}
	fm, ok := app.Lookup[*FileSystem](a)
	if !ok || fm == nil {
		return nil, errors.New("fs: the application has no file system; register fs.Provider")
	}
	return fm.Disk(name...)
}

// URL is the public URL of path on the named disk; see Disk.URL.
func URL(ctx context.Context, disk, path string) (string, error) {
	d, err := Use(ctx, disk)
	if err != nil {
		return "", err
	}
	return d.URL(ctx, path)
}

// TemporaryURL is a link to path on the named disk that works for ttl; see
// Disk.TemporaryURL.
func TemporaryURL(ctx context.Context, disk, path string, ttl time.Duration) (string, error) {
	d, err := Use(ctx, disk)
	if err != nil {
		return "", err
	}
	return d.TemporaryURL(ctx, path, ttl)
}
