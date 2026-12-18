package fs

import (
	"errors"
	"strings"
	"testing"

	"lemmego.org/config"
	"lemmego.org/fsys"
)

// With nothing set, a project has the scaffold's two local disks under
// ./storage, and local is the default.
func TestConfigFromEnvDefaults(t *testing.T) {
	cfg := ConfigFromEnv(config.MapEnv(nil))
	if cfg.Default != "local" {
		t.Errorf("Default = %q", cfg.Default)
	}
	for name, want := range map[string]string{"local": "./storage/app/private", "public": "./storage/app/public"} {
		if disk := cfg.Disks[name]; disk.Driver != fsys.DRIVER_LOCAL || disk.Settings.Get("path") != want {
			t.Errorf("%s = %+v, want a local disk at %s", name, disk, want)
		}
	}
	if err := cfg.Validate(); err != nil {
		t.Errorf("Validate: %v", err)
	}
}

func TestConfigFromEnvReadsStoragePathAndTheDefaultDisk(t *testing.T) {
	cfg := ConfigFromEnv(config.MapEnv(map[string]string{"STORAGE_PATH": "/srv/app/storage/", "FILESYSTEM_DISK": "public"}))
	if cfg.Default != "public" || cfg.Disks["public"].Settings.Get("path") != "/srv/app/storage/app/public" {
		t.Errorf("config = %+v", cfg)
	}
}

// FILESYSTEM_DISK naming a disk nobody configured is a boot problem, not an
// upload that lands on some other disk.
func TestAnUnknownDefaultDiskIsAProblem(t *testing.T) {
	cfg := ConfigFromEnv(config.MapEnv(map[string]string{"FILESYSTEM_DISK": "s3"}))
	var problems config.Problems
	if err := cfg.Validate(); !errors.As(err, &problems) || problems[0].Key != "FILESYSTEM_DISK" || problems[0].Value != "s3" {
		t.Fatalf("Validate() = %v, want a FILESYSTEM_DISK problem", err)
	}
	if !strings.Contains(problems[0].Reason, "s3.DiskFromEnv") {
		t.Errorf("the problem does not say how to add the disk: %q", problems[0].Reason)
	}
}

// A disk whose driver nobody imported is refused at boot, rather than at the
// first upload.
func TestADiskWithAnUnregisteredDriverIsAProblem(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Disks["archive"] = fsys.Disk{Driver: "ftp"}
	err := cfg.Validate()
	if err == nil || !strings.Contains(err.Error(), `"ftp"`) {
		t.Fatalf("Validate() = %v, want a problem naming the ftp driver", err)
	}
}

// Asking for a disk that is not configured is an error naming the ones that
// are, rather than a local disk somewhere nobody chose.
func TestAnUnconfiguredDiskIsAnError(t *testing.T) {
	fm := NewFileSystem(nil)
	if _, err := fm.Disk("nowhere"); err == nil || !strings.Contains(err.Error(), "local, public") {
		t.Fatalf("Disk(nowhere) error = %v", err)
	}
	if disk, err := fm.Disk(); err != nil || disk.Driver() != fsys.DRIVER_LOCAL {
		t.Fatalf("Disk() = %v, %v; want the default local disk", disk, err)
	}
}
