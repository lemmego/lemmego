package fs

import (
	"fmt"
	"log/slog"
	"maps"
	"path/filepath"
	"strings"

	"lemmego.org/app"
	"lemmego.org/fs"
	"lemmego.org/fsys"
)

// Config is fs.Config, named here so a Configure hook reads as
// func(cfg *fs.Config, c *app.ConfigContext) beside &fs.Provider{}.
type Config = fs.Config

type Provider struct {
	// Configure changes the disks after they are read from STORAGE_PATH and
	// FILESYSTEM_DISK and before they are validated — which is where a cloud
	// disk is added, since describing one here would link its SDK:
	//
	//	&fs.Provider{Configure: func(cfg *fs.Config, c *app.ConfigContext) {
	//	    cfg.Disks["s3"] = s3.DiskFromEnv(c.Env(), "AWS")
	//	}}
	//
	// The result is published as *fs.Config.
	Configure func(cfg *fs.Config, c *app.ConfigContext)

	fm *fs.FileSystem

	// Public names the directories inside the default disk that may be
	// served over HTTP, mounted under PublicPrefix.
	//
	// Empty — the default — serves nothing. An application that has not said
	// which of its uploads are public does not get the rest published because
	// a provider guessed: the same disk usually holds the logs, the sessions
	// and, in a SQLite project, the database.
	Public []string

	// PublicPrefix is where Public is mounted. Defaults to "/storage/", which
	// is what a path stored as "/storage/avatars/x.png" expects.
	PublicPrefix string

	// PublicDisk is the disk Public is read from. Empty means the default
	// disk.
	//
	// A served local disk's files have public URLs — APP_URL plus
	// PublicPrefix plus the path — which is what Disk.URL and c.Store's
	// Stored.URL answer for it.
	PublicDisk string

	// PublicEntireDisk serves all of PublicDisk rather than the directories
	// in Public, and is correct only for a disk rooted somewhere that holds
	// nothing private — a disk at storage/app/public, with the logs, the
	// sessions and the database outside it. Prefer it to listing directories:
	// it puts the boundary in the filesystem instead of in a slice that a
	// later edit can widen.
	PublicEntireDisk bool
}

// LoadConfig resolves the application's *fs.Config in the configure phase,
// and refuses a PublicDisk that names no configured disk.
func (fss *Provider) LoadConfig(c *app.ConfigContext) {
	cfg := app.ResolveConfig(c, "fs", fs.ConfigFromEnv, fss.Configure)
	// A local disk's directory is the project's, so it is resolved against
	// the application's root, as every other project-relative path is.
	for name, disk := range cfg.Disks {
		if disk.Driver != fsys.DRIVER_LOCAL {
			continue
		}
		settings := maps.Clone(disk.Settings)
		if settings == nil {
			settings = fsys.Settings{}
		}
		if settings["path"] == "" {
			settings["path"] = "./storage"
		}
		for _, key := range []string{"path", "root"} {
			if settings[key] != "" {
				settings[key] = c.App().Path(settings[key])
			}
		}
		disk.Settings = settings
		cfg.Disks[name] = disk
	}
	if fss.PublicDisk != "" {
		if _, ok := cfg.Disks[fss.PublicDisk]; !ok {
			c.Problem("fs", fmt.Errorf("fs.Provider.PublicDisk names %q, which is not a configured disk", fss.PublicDisk))
		}
	}

	// Temporary URLs to the signed storage route are built on the
	// application's URL and signed with its key.
	if cfg.URL == "" {
		cfg.URL = c.App().URL
	}
	if cfg.Key == "" {
		cfg.Key = c.App().Key
	}
	fss.publishServedURL(cfg, c.App().URL)
}

// publishServedURL gives the local disk this provider serves its public URL:
// the "url" setting the local driver builds a file's URL on, APP_URL plus
// PublicPrefix — limited to the directories in Public unless the entire disk
// is served. A disk whose configuration already names a URL keeps it.
func (fss *Provider) publishServedURL(cfg *fs.Config, appURL string) {
	if len(fss.Public) == 0 && !fss.PublicEntireDisk {
		return
	}
	name := fss.PublicDisk
	if name == "" {
		name = cfg.Default
	}
	disk, ok := cfg.Disks[name]
	if !ok || disk.Driver != fsys.DRIVER_LOCAL || disk.Settings.Get("url") != "" || appURL == "" {
		return
	}
	settings := maps.Clone(disk.Settings)
	if settings == nil {
		settings = fsys.Settings{}
	}
	settings["url"] = strings.TrimRight(appURL, "/") + "/" + strings.Trim(fss.prefix(), "/")
	if !fss.PublicEntireDisk {
		settings["url_dirs"] = strings.Join(fss.Public, ",")
	}
	disk.Settings = settings
	cfg.Disks[name] = disk
}

func (fss *Provider) prefix() string {
	if fss.PublicPrefix == "" {
		return "/storage/"
	}
	return fss.PublicPrefix
}

func (fss *Provider) Provide(a *app.ProviderContext) error {
	slog.Debug("Registering FS")
	cfg, err := app.RequireConfig[fs.Config](a, "fs")
	if err != nil {
		return err
	}
	// Every configured disk is a *fs.Disk from here on, and none of them has
	// a driver yet: an S3 session, a GCS client, is built when its disk is
	// first used, so boot does not grow with the disks configured.
	fm := fs.NewFileSystem(cfg).WithClock(a.Clock())
	fss.fm = fm
	// Under the concrete type, for anything that wants fs itself...
	if err := a.Register(fm); err != nil {
		return err
	}
	// ...and under the core's interface, which is what App.FileSystem()
	// and c.Disk resolve. The adapter exists because FileSystem.Disk returns
	// *fs.Disk and the core's returns its own app.Disk: Go needs the method
	// signatures to match exactly for interface satisfaction, so a return
	// type of *fs.Disk does not satisfy one of app.Disk even though every
	// value it returns does. One method, and it keeps the storage drivers out
	// of every package that imports app.
	if _, err := a.RegisterIfAbsent[app.FileSystem](disks{fm}); err != nil {
		return err
	}

	// The signed storage route answers the temporary URLs of disks that sign
	// none of their own (local, memory, a driver without presigning). It is
	// more specific than the public mount, so it wins under /storage/.
	if cfg.URL != "" && cfg.Key != "" {
		a.Router().Handle("GET "+cfg.SignedRoute(), fm.ServeSigned())
	}

	if len(fss.Public) > 0 || fss.PublicEntireDisk {
		prefix := fss.prefix()
		// A subtree pattern, so one route covers every file beneath it. It is
		// more specific than the framework's "/{path...}" catch-all, so it
		// wins whichever order they are registered in — and until something
		// claims it, a request for a stored file is answered by the 404 page,
		// which is how a stored image renders as a broken one.
		a.Router().Handle("GET "+prefix, fm.Serve(fs.ServeOptions{
			Prefix:     prefix,
			Dirs:       fss.Public,
			Disk:       fss.PublicDisk,
			EntireDisk: fss.PublicEntireDisk,
		}))
		// At info, with the resolved root, because the commonest way for this
		// to be wrong is a relative disk path and a process whose working
		// directory is not the project: the files are written and served from
		// wherever the process happens to be standing, and the symptom is a
		// 404 among the 404s. A single binary under systemd with no
		// WorkingDirectory set is exactly that case.
		fss.logServedRoot(cfg, prefix)
	}

	return nil
}

// disks adapts fs to the app.FileSystem seam. See Provide.
type disks struct {
	fm *fs.FileSystem
}

func (d disks) Disk(name ...string) (app.Disk, error) {
	return d.fm.Disk(name...)
}

// Compile-time proof that the adapter still satisfies the seam it is
// registered under. The signature is the whole subtlety here, so a
// declaration is the right place to catch it going wrong.
var _ app.FileSystem = disks{}

func Get(a app.App) *fs.FileSystem {
	return app.Get[*fs.FileSystem](a)
}

// logServedRoot says where stored files are being served from.
func (fss *Provider) logServedRoot(cfg *fs.Config, prefix string) {
	name := fss.PublicDisk
	if name == "" {
		name = cfg.Default
	}
	disk := cfg.Disks[name]

	// Absolute, which is the entire point of logging it: the commonest way
	// for serving to be wrong is a relative disk path and a process whose
	// working directory is not the project — the files are written and
	// served from wherever the process happens to be standing, and the
	// symptom is a 404 among the 404s. It is read from the configuration,
	// so logging it builds no driver.
	root := disk.Settings.Get("path")
	if absolute, err := filepath.Abs(root); err == nil && root != "" {
		root = absolute
	}
	slog.Info("Serving stored files",
		"prefix", prefix, "disk", name, "driver", disk.Driver,
		"root", root, "dirs", fss.Public, "entire_disk", fss.PublicEntireDisk)
}

// Provides declares the file system this provider registers.
func (p *Provider) Provides() []app.Key {
	return []app.Key{app.KeyOf[*fs.FileSystem]()}
}
