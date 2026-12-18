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
	"sync"

	"lemmego.org/config"
	"lemmego.org/fsys"
)

// FileSystem manages multiple file system disks and provides access to different
// storage backends through a unified interface. It handles disk resolution,
// caching, and configuration-based storage driver selection.
type FileSystem struct {
	disks map[string]fsys.FS   // Cache of initialized file system instances
	cfg   config.Configuration // The application's configuration, read for filesystems.*
	mu    sync.RWMutex
}

// NewFileSystem creates a FileSystem that builds its disks from cfg — the
// configuration of the application it belongs to, under filesystems.default
// and filesystems.disks. A nil cfg is an application with no filesystems
// configuration, which still gets a working local disk.
func NewFileSystem(cfg config.Configuration) *FileSystem {
	if cfg == nil {
		cfg = config.New()
	}
	return &FileSystem{disks: map[string]fsys.FS{}, cfg: cfg}
}

func (fm *FileSystem) Disk(diskName ...string) (fsys.FS, error) {
	var name string

	if len(diskName) > 0 {
		name = diskName[0]
	} else {
		name = fm.configuration().String("filesystems.default")
		if name == "" {
			name = config.MustEnv("FILESYSTEM_DISK", "local")
		}
	}

	if name == "" {
		return nil, errors.New("default disk could not be found")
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
	disk, err := resolve(fm.configuration(), name)
	if err != nil {
		return nil, err
	}
	fm.disks[name] = disk
	return disk, nil
}

// configuration tolerates a FileSystem built as a zero value rather than by
// NewFileSystem.
func (fm *FileSystem) configuration() config.Configuration {
	if fm.cfg == nil {
		return config.New()
	}
	return fm.cfg
}

// defaultLocalPath is where a local disk stores files when the configuration
// does not say. A project with no filesystems configuration still gets a
// working local disk rather than a panic.
const defaultLocalPath = "./storage"

// resolve builds the named disk.
//
// Every configuration read here is guarded, so an application with no
// filesystems section, or an S3 disk missing a key, gets an error the caller
// can report rather than a panic on the first upload.
func resolve(cfg config.Configuration, name string) (fsys.FS, error) {
	disks := cfg.Section("filesystems.disks")
	conf, _ := disks[name].(config.M)

	// An unconfigured disk falls back to local storage. Returning an error
	// instead would break the common case of a project that never configured
	// filesystems and never uploads anything.
	driver, _ := conf["driver"].(string)
	if driver == "" {
		driver = "local"
	}

	// Every string under the disk's configuration is handed to the driver,
	// which reads the keys it knows. This package therefore needs to know
	// nothing about what a driver wants — which is what lets the cloud
	// drivers live in their own packages and keep their SDKs out of here.
	settings := fsys.Settings{}
	for key, value := range conf {
		if text, ok := value.(string); ok {
			settings[key] = text
		}
	}
	if driver == fsys.DRIVER_LOCAL && settings.Get("path") == "" {
		settings["path"] = defaultLocalPath
	}

	disk, err := fsys.Open(driver, settings)
	if err != nil {
		return nil, fmt.Errorf("fs: building the %q disk: %w", name, err)
	}
	return disk, nil
}
