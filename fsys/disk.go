package fsys

// Disk is one configured disk: the driver that opens it and the settings
// that driver reads — path for local, bucket, region, key, secret and
// endpoint for s3, and so on. Every driver reads "url", the base a file's
// public URL is built on: APP_URL and the prefix a served local disk is
// mounted at, or a bucket's public or CDN address.
//
// It is plain data, so a disk can be described here, in this
// standard-library-only package, without linking the SDK of the driver that
// will open it. Reading one from the environment is the driver package's job
// (s3.DiskFromEnv, gcs.DiskFromEnv) or the application's.
type Disk struct {
	Driver   string
	Settings Settings
}

// LocalDisk is a local disk rooted at path.
func LocalDisk(path string) Disk {
	return Disk{Driver: DRIVER_LOCAL, Settings: Settings{"path": path, "root": path}}
}

// Open builds the disk with its driver, which must be registered.
func (d Disk) Open() (Driver, error) {
	return Open(d.Driver, d.Settings)
}

// Registered reports whether the disk's driver is registered, so a
// configuration naming one nobody imported can be refused at boot rather
// than at the first upload.
func (d Disk) Registered() bool {
	mu.RLock()
	defer mu.RUnlock()
	_, ok := builders[d.Driver]
	return ok
}
