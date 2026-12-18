---
title: File System
type: docs
prev: docs/broadcast/
next: docs/media/
weight: 130
sidebar:
  open: true
---

Your application needs somewhere to put uploaded files. On your laptop that is
a folder; in production it is usually S3 or Google Cloud Storage, because a
container's own disk does not survive a deploy.

You do not want that difference spread through your code. So you write against
a **disk** — a named place to put files — and configure what each one actually
is. `Put` and `Get` work the same either way, and moving from local storage to
S3 is a configuration change rather than a rewrite:

```go
disk, err := a.FileSystem().Disk("public")
if err != nil {
    return err
}
err = disk.Write("avatars/42.jpg", data)
```

A project starts with a `local` disk pointed at `storage/`, and you add others
as you need them.

## Architecture

```
Application Code
      |
      v
+------------------+
|  fs.FileSystem   |  <-- Multi-disk manager (fs)
+------------------+
      |
      v
+------------------+
|  fsys.FS         |  <-- Unified interface
+------------------+
      |
      +-- LocalStorage   (local filesystem)
      +-- S3Storage      (Amazon S3)
      +-- GCSStorage     (Google Cloud Storage)
      +-- MemoryStorage  (in-memory, for testing)
```

## FS Interface

All providers implement a common interface:

```go
type FS interface {
    Driver() string
    Read(path string) (io.ReadCloser, error)
    Write(path string, contents []byte) error
    Delete(path string) error
    Exists(path string) (bool, error)
    Rename(oldPath, newPath string) error
    Copy(sourcePath, destinationPath string) error
    CreateDirectory(path string) error
    GetUrl(path string) (string, error)
    Open(path string) (*os.File, error)
    Upload(file multipart.File, header *multipart.FileHeader, dir string) (*os.File, error)
}
```

## Framework Integration

### Provider

The filesystem is registered via the `fs.Provider` in `bootstrap/providers.go`:

```go
func LoadProviders() []app.Provider {
    return []app.Provider{
        &fs.Provider{},
    }
}
```

### Access

```go
filesys := a.Services().MustGet[*fs.FileSystem]()

// Get a specific disk
disk, err := filesys.Disk("s3")
disk, err := filesys.Disk() // Returns default disk (from FILESYSTEM_DISK env)
```

## Usage

```go
disk, _ := filesys.Disk("local")

// Write
disk.Write("uploads/report.pdf", data)

// Read
reader, _ := disk.Read("uploads/report.pdf")
defer reader.Close()

// Check existence
exists, _ := disk.Exists("uploads/report.pdf")

// Delete
disk.Delete("uploads/report.pdf")

// Get URL
url, _ := disk.GetUrl("uploads/report.pdf")

// Upload from request
disk.Upload(file, header, "avatars")
```

## Getting a file's size

When you need a file's size — to show it next to a download link, or to
refuse an export that is too large to email — call `app.FileSize` with the
disk and the path:

```go
disk, err := a.FileSystem().Disk("s3")
if err != nil {
    return err
}
size, err := app.FileSize(disk, "exports/2026-12.csv.gz")
if err != nil {
    return err // os.ErrNotExist, or the driver's own error
}
```

You don't have to read the file to get its size. Every built-in driver
answers from metadata:

| Driver | How the size is found |
|---|---|
| `local` | a stat of the file |
| `memory` | the length of the stored bytes |
| `s3` | a `HEAD` request for the object |
| `gcs` | the object's attributes |

A disk that reports its size this way satisfies `app.Sizer`, an interface
with one method, `Size(path string) (int64, error)`. If you wrote your own
disk and it has no such method, `app.FileSize` still works: it reads the
file through `Read` and counts the bytes, which costs a full download on a
remote disk. Add a `Size` method to your disk to avoid that.

A missing file is an error, not a size of zero, so check the error before you
show the number.

## Configuration

The fs provider reads its configuration, `fs.Config`, once before anything
starts. It holds the disks by name and which one is the default:

| Env variable | Default | What it sets |
|---|---|---|
| `FILESYSTEM_DISK` | `local` | the disk `Disk()` opens |
| `STORAGE_PATH` | `./storage` | where the two local disks live: `local` at `<path>/app/private` and `public` at `<path>/app/public` |

Make `STORAGE_PATH` absolute in a deployment, so a binary started from another
directory writes uploads to the same place.

A cloud disk is added in the provider's `Configure` hook, where its driver
package is imported anyway. `s3.DiskFromEnv` reads an S3-compatible disk from
the variables with the prefix you name — with `"AWS"`, `AWS_ACCESS_KEY_ID`,
`AWS_SECRET_ACCESS_KEY`, `AWS_DEFAULT_REGION` (default `us-east-1`),
`AWS_BUCKET` and `AWS_ENDPOINT`:

```go
// bootstrap/providers.go
import (
    "lemmego.org/app"
    "lemmego.org/fsys/s3"
    "lemmego.org/providers/fs"
)

&fs.Provider{Configure: func(cfg *fs.Config, c *app.ConfigContext) {
    cfg.Disks["s3"] = s3.DiskFromEnv(c.Env(), "AWS")
    // Cloudflare R2: R2_ACCESS_KEY_ID, R2_SECRET_ACCESS_KEY, R2_BUCKET, R2_ENDPOINT
    cfg.Disks["r2"] = s3.DiskFromEnv(c.Env(), "R2")
}}
```

An endpoint switches the disk to path-style addressing, which MinIO and R2
need. `gcs.DiskFromEnv(c.Env(), "GCS")` reads `GCS_PROJECT_ID`, `GCS_BUCKET`
and `GCS_KEY_FILE` the same way. A disk is an `fsys.Disk{Driver, Settings}`,
so you can also write one out by hand.

`FILESYSTEM_DISK` naming no configured disk, and a disk whose driver is not
registered, stop the boot with every other configuration problem rather than
failing at the first upload. Read the resolved value with
`app.Lookup[*fs.Config](a)`.

## A cloud disk needs its driver imported

A driver registers itself from an `init` in its own package, the way a
`database/sql` driver does, so the one that serves your disk has to be
imported somewhere. Calling `s3.DiskFromEnv` imports it. If you describe the
disk by hand as an `fsys.Disk{Driver: "s3", ...}`, add a blank import:

```go
// bootstrap/providers.go
import (
    _ "lemmego.org/fsys/s3"  // or fsys/gcs
)
```

`lemmego new --disk s3` writes the import and the `Configure` hook for you.
Without the import, the boot stops with:

```text
disk "s3" uses driver "s3", which is not registered (have: local, memory); a
driver registers itself when its package is imported, as _ "lemmego.org/fsys/s3"
```

Local and memory are in the root package and need no import; S3 and GCS live
in subpackages so an application links only the cloud SDK it uses.

## Providers

### Local Storage

Stores files on the local filesystem. Configured with a root directory.

```go
storage := fsys.NewLocalStorage("./storage/app")
```

Features: Read, Write, Delete, Exists, Rename, Copy, CreateDirectory, Open, Upload.

### S3 Storage

Stores files on Amazon S3, or an S3-compatible service such as Cloudflare R2.
It lives in `fsys/s3`, for the reason above:

```go
import "lemmego.org/fsys/s3"

storage, err := s3.New(bucket, region, key, secret, endpoint)
```

`endpoint` is empty for Amazon's own S3 and set for a compatible service. URLs
are generated as pre-signed URLs with 15-minute expiry by default.

### GCS Storage

Stores files on Google Cloud Storage, from `fsys/gcs`:

```go
import "lemmego.org/fsys/gcs"

storage, err := gcs.New(projectID, bucket, serviceAccountKey)
```

URLs use the standard `https://storage.googleapis.com/<bucket>/<path>` format.

Most applications never call either constructor directly: `a.FileSystem().Disk()`
builds the disk from configuration, and these are what it builds.

### Memory Storage

In-memory storage for testing purposes.

```go
storage := fsys.NewMemoryStorage()
```

All operations work in memory. `GetUrl` returns mock `mem://` URLs. `Open` is not supported.

## Next steps

- [Media & images](/docs/media/) — resizing and re-encoding before you store.
- [Configuration](/docs/configuration) — declaring your disks.
- [Deployment](/docs/deployment/) — pointing a disk at cloud storage.
