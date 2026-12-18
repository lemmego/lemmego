package fs

import (
	"testing"

	"lemmego.org/config"
)

// A project with no filesystems configuration must still get a working local
// disk. Every read in resolve was previously an unguarded assertion, and the
// very first one — filesystems.disks asserted to config.M and indexed — is a
// single-value assertion on a nil, so an absent section panicked before any
// fallback could run.
func TestResolveWithoutAnyFilesystemsConfig(t *testing.T) {
	disk, err := resolve(config.New(config.M{"filesystems": nil}), "local")
	if err != nil {
		t.Fatalf("resolve() with no config error = %v", err)
	}
	if disk == nil {
		t.Fatal("resolve() returned no disk")
	}
}

func TestResolveUnknownDiskFallsBackToLocal(t *testing.T) {
	cfg := config.New(config.M{"filesystems": config.M{
		"disks": config.M{"local": config.M{"driver": "local", "path": "./storage"}},
	}})

	disk, err := resolve(cfg, "nowhere")
	if err != nil {
		t.Fatalf("resolve() error = %v", err)
	}
	if disk == nil {
		t.Fatal("resolve() returned no disk")
	}
}

func TestResolveLocalWithoutAPath(t *testing.T) {
	cfg := config.New(config.M{"filesystems": config.M{
		"disks": config.M{"local": config.M{"driver": "local"}},
	}})

	if _, err := resolve(cfg, "local"); err != nil {
		t.Fatalf("resolve() error = %v", err)
	}
}

// An unsupported driver is a mistake worth reporting, but as an error the
// caller can surface rather than a panic.
func TestResolveRejectsAnUnknownDriver(t *testing.T) {
	cfg := config.New(config.M{"filesystems": config.M{
		"disks": config.M{"weird": config.M{"driver": "ftp"}},
	}})

	_, err := resolve(cfg, "weird")
	if err == nil {
		t.Fatal("resolve() accepted an unsupported driver")
	}
}
