package fs

import (
	"fmt"
	"slices"
	"strings"

	"lemmego.org/config"
	"lemmego.org/fsys"
)

// Config is the application's disks and the one Disk() returns when it is
// given no name. The fs provider resolves it in the configure phase and
// publishes it as *fs.Config.
type Config struct {
	// Default names the disk Disk() opens: FILESYSTEM_DISK, default local.
	Default string
	// Disks are the configured disks by name.
	Disks map[string]fsys.Disk

	// URL is the application's address, which temporary URLs to the signed
	// storage route are built on. fs.Provider fills it from APP_URL.
	URL string
	// Key signs those URLs. fs.Provider fills it from APP_KEY.
	Key string `secret:"true"`
	// SignedPrefix is where the signed storage route is mounted:
	// "/storage/signed/" when empty.
	SignedPrefix string
}

// DefaultSignedPrefix is where the signed storage route is mounted unless
// Config.SignedPrefix says otherwise.
const DefaultSignedPrefix = "/storage/signed/"

// signedPrefix is SignedPrefix with its slashes made regular.
func (c *Config) signedPrefix() string {
	prefix := c.SignedPrefix
	if prefix == "" {
		prefix = DefaultSignedPrefix
	}
	return "/" + strings.Trim(prefix, "/") + "/"
}

// SignedRoute is the signed storage route's pattern prefix, as the router
// mounts it: "/storage/signed/".
func (c *Config) SignedRoute() string { return c.signedPrefix() }

// DefaultConfig is the layout a scaffolded project has, two local disks
// split by whether what is on them may be served:
//
//	storage/
//	  app/
//	    private/   <- local, the default; never served
//	    public/    <- public; what fs.Provider serves at /storage/
//
// The split is the security property: one disk rooted at storage would
// serve uploads from a directory that also holds the logs, the sessions and,
// in a SQLite project, the database.
func DefaultConfig() Config { return configFor("./storage", "local") }

func configFor(root, defaultDisk string) Config {
	root = strings.TrimRight(root, "/")
	if root == "" {
		root = "/"
	}
	return Config{
		Default: defaultDisk,
		Disks: map[string]fsys.Disk{
			"local":  fsys.LocalDisk(root + "/app/private"),
			"public": fsys.LocalDisk(root + "/app/public"),
		},
	}
}

// ConfigFromEnv reads the disks from STORAGE_PATH, where the two local disks
// are rooted (default ./storage; make it absolute in a deployment, or a
// binary started from anywhere but the project writes uploads somewhere
// else), and FILESYSTEM_DISK, the default disk's name.
//
// A cloud disk is not read here, because describing one would mean linking
// its SDK: add it in the provider's Configure hook, where its driver package
// is imported anyway —
//
//	&fs.Provider{Configure: func(cfg *fs.Config, c *app.ConfigContext) {
//	    cfg.Disks["s3"] = s3.DiskFromEnv(c.Env(), "AWS")
//	}}
func ConfigFromEnv(env *config.Env) Config {
	return configFor(env.String("STORAGE_PATH", "./storage"), env.String("FILESYSTEM_DISK", "local"))
}

// Validate reports a default naming no configured disk, and a disk whose
// driver nobody registered — a missing blank import of lemmego.org/fsys/s3,
// usually — which would otherwise fail at the first upload.
func (c *Config) Validate() error {
	var problems config.Problems
	names := make([]string, 0, len(c.Disks))
	for name := range c.Disks {
		names = append(names, name)
	}
	slices.Sort(names)

	if _, ok := c.Disks[c.Default]; !ok {
		problems = append(problems, config.Problem{Key: "FILESYSTEM_DISK", Value: c.Default,
			Reason: fmt.Sprintf("names no configured disk (have: %s); a cloud disk is added in the fs provider's Configure hook, as cfg.Disks[\"s3\"] = s3.DiskFromEnv(c.Env(), \"AWS\")",
				strings.Join(names, ", "))})
	}
	for _, name := range names {
		disk := c.Disks[name]
		if !disk.Registered() {
			problems = append(problems, config.Problem{Reason: fmt.Sprintf(
				"disk %q uses driver %q, which is not registered (have: %s); a driver registers itself when its package is imported, as _ \"lemmego.org/fsys/%s\"",
				name, disk.Driver, strings.Join(fsys.Drivers(), ", "), disk.Driver)})
		}
	}
	if len(problems) == 0 {
		return nil
	}
	return problems
}
