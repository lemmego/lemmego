// Package provider wires a [media.Manager] into a lemmego application.
//
// It lives in a subpackage for the reason lemmego/log recorded: app
// reaches db and therefore a SQL driver, so a root package that offered
// the provider would charge every consumer for the framework in order to
// resize an image. The root imports the standard library and
// golang.org/x/image, and a test asserts it.
package provider

import (
	"errors"
	"fmt"

	"lemmego.org/app"
	"lemmego.org/config"
	"lemmego.org/fs"

	"lemmego.org/media"
)

// Provider builds a [media.Manager] over one of the application's disks and
// registers it in the container. The disk and the limits are
// *provider.Config, read from MEDIA_*.
type Provider struct {
	// Configure changes the configuration after it is read from MEDIA_* and
	// before it is validated:
	//
	//	&mediaprovider.Provider{Configure: func(cfg *mediaprovider.Config, c *app.ConfigContext) {
	//	    cfg.Disk = "public"
	//	}}
	//
	// What a hook sets beats the environment. That is the other way round
	// from the Disk, MaxPixels, MaxBytes and Quality fields this replaces,
	// which MEDIA_DISK and the rest overrode: a hook that wants MEDIA_DISK to
	// win sets the disk only when c.Env().Has("MEDIA_DISK") is false.
	Configure func(cfg *Config, c *app.ConfigContext)

	// StoreFor replaces the disk lookup entirely, for an application whose
	// media lives somewhere its FileSystem does not describe. It is a
	// function rather than a value because providers run before the
	// container is populated — the mistake auth.Opts.SocialStore shipped as
	// a value and had to correct a release later.
	StoreFor func(a app.App) (media.Store, error)
}

var (
	_ app.Provider = (*Provider)(nil)

	// The claim the whole Store interface rests on, stated rather than
	// discovered: a disk — the core's app.Disk, and so fs's *fs.Disk —
	// satisfies media.Store with no adapter, so an application hands over
	// the disk it already has and the root package imports no storage.
	_ media.Store = (app.Disk)(nil)
)

// LoadConfig resolves the application's *provider.Config in the configure
// phase, and refuses a disk the application's *fs.Config does not have.
func (p *Provider) LoadConfig(c *app.ConfigContext) {
	cfg := app.ResolveConfig(c, "media", ConfigFromEnv, p.Configure)
	if p.StoreFor != nil || cfg.Disk == "" {
		return
	}
	if disks, ok := app.ConfigOf[fs.Config](c); ok {
		if _, ok := disks.Disks[cfg.Disk]; !ok {
			c.Problem("media", config.Problem{Key: "MEDIA_DISK", Value: cfg.Disk,
				Reason: "names no configured disk; renditions would have nowhere to go"})
		}
	}
}

// Provide registers the manager.
//
// A disk that cannot be resolved fails the boot. The alternative is an
// application that serves upload forms and discovers at the first upload that
// it has nowhere to put the file — and by then somebody has typed a post.
func (p *Provider) Provide(a *app.ProviderContext) error {
	cfg, err := app.RequireConfig[Config](a, "media")
	if err != nil {
		return err
	}
	store, err := p.store(a, cfg.Disk)
	if err != nil {
		return err
	}

	manager, err := media.New(media.Options{
		Store:     store,
		MaxPixels: cfg.MaxPixels,
		MaxBytes:  cfg.MaxBytes,
		Quality:   cfg.Quality,
	})
	if err != nil {
		return err
	}

	if err := a.Register(manager); err != nil {
		return err
	}
	return nil
}

func (p *Provider) store(a app.App, name string) (media.Store, error) {
	if p.StoreFor != nil {
		store, err := p.StoreFor(a)
		if err != nil {
			return nil, fmt.Errorf("media: building the store: %w", err)
		}
		if store == nil {
			return nil, errors.New("media: StoreFor returned no store")
		}
		return store, nil
	}

	manager := a.FileSystem()
	if manager == nil {
		return nil, errors.New("media: the application has no FileSystem, so " +
			"there is no disk to write renditions to — add providers/fs " +
			"to the providers, or set StoreFor")
	}

	var disk media.Store
	var err error
	if name == "" {
		// A disk satisfies media.Store structurally, which is the whole
		// reason the interface is shaped the way it is: no adapter, and the
		// root package imports no storage. Resolving it builds no driver;
		// the disk's first write does.
		disk, err = manager.Disk()
	} else {
		disk, err = manager.Disk(name)
	}
	if err != nil {
		return nil, fmt.Errorf("media: resolving the %q disk: %w", name, err)
	}
	return disk, nil
}

// Needs orders media after the file system provider, whose disks its
// LoadConfig checks MEDIA_DISK against and whose disk renditions are
// written to. Optional, because StoreFor can supply a store of its own.
func (p *Provider) Needs() []app.Key {
	return []app.Key{app.KeyOf[*fs.FileSystem]().Optional()}
}
