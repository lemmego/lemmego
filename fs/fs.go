// Package fs provides file system abstraction for the Lemmego framework.
//
// It offers a unified interface for file operations across different storage
// backends including local filesystem, AWS S3, Google Cloud Storage, and others.
// The package manages multiple disk configurations and provides automatic
// resolution of storage drivers based on configuration.
package fs

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"lemmego.org/fsys"
)

// FileSystem manages multiple file system disks and provides access to different
// storage backends through a unified interface. It handles disk resolution,
// caching, and configuration-based storage driver selection.
type FileSystem struct {
	disks map[string]fsys.FS // Cache of initialized file system instances
	cfg   *Config            // The application's disks
	mu    sync.RWMutex
}

// NewFileSystem creates a FileSystem that opens the disks cfg describes. A nil
// cfg is DefaultConfig: the local and public disks under ./storage.
func NewFileSystem(cfg *Config) *FileSystem {
	if cfg == nil {
		defaults := DefaultConfig()
		cfg = &defaults
	}
	return &FileSystem{disks: map[string]fsys.FS{}, cfg: cfg}
}

// Disk opens the named disk, or the default one when no name is given, and
// keeps it for the next call.
func (fm *FileSystem) Disk(diskName ...string) (fsys.FS, error) {
	cfg := fm.configuration()
	name := cfg.Default
	if len(diskName) > 0 {
		name = diskName[0]
	}
	if name == "" {
		return nil, errors.New("fs: no disk named and no default disk configured")
	}

	fm.mu.RLock()
	disk, ok := fm.disks[name]
	fm.mu.RUnlock()
	if ok {
		return disk, nil
	}

	fm.mu.Lock()
	defer fm.mu.Unlock()
	if fm.disks == nil {
		fm.disks = make(map[string]fsys.FS)
	}
	if disk, ok := fm.disks[name]; ok {
		return disk, nil
	}
	disk, err := resolve(cfg, name)
	if err != nil {
		return nil, err
	}
	fm.disks[name] = disk
	return disk, nil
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

// resolve builds the named disk. A name the configuration does not describe
// is an error naming the ones it does, rather than a local disk somewhere the
// caller did not choose.
func resolve(cfg *Config, name string) (fsys.FS, error) {
	disk, ok := cfg.Disks[name]
	if !ok {
		names := make([]string, 0, len(cfg.Disks))
		for configured := range cfg.Disks {
			names = append(names, configured)
		}
		slices.Sort(names)
		return nil, fmt.Errorf("fs: no disk named %q is configured (have: %s)", name, strings.Join(names, ", "))
	}
	opened, err := disk.Open()
	if err != nil {
		return nil, fmt.Errorf("fs: building the %q disk: %w", name, err)
	}
	return opened, nil
}
