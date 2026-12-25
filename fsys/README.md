# lemmego/fsys

The storage driver contract: four methods every backend has, the optional ones
some add, and the registry a disk's configuration selects a driver from —
local disk, any S3-compatible bucket (AWS S3, Cloudflare R2, MinIO, Backblaze
B2), Google Cloud Storage and memory.

In a Lemmego application you do not use this package directly. You use
disks — `c.Disk("public")`, `fs.Use(ctx, "s3")` — from `lemmego.org/fs`,
which builds a driver from here the first time a disk is used and adds what a
driver need not: whole-file reads and writes, `Exists` and `Size`, copies and
moves where the backend has none, public URLs, temporary URLs, upload storage
with `c.Store`, and the test fake in `fs/storagetest`. Reach for this package
when you write a driver, or in a program that is not a Lemmego application.

## Install

```bash
go get lemmego.org/fsys
```

## The interface

```go
type Driver interface {
    Open(ctx context.Context, path string) (io.ReadCloser, error)
    Write(ctx context.Context, path string, r io.Reader) error
    Delete(ctx context.Context, path string) error
    Stat(ctx context.Context, path string) (fsys.FileInfo, error)
}
```

- Every method takes the caller's context, which reaches the backend's own
  request: a cancelled HTTP request cancels the S3 `PUT` it started.
- `Open` and `Stat` of a missing file return an error wrapping
  `fsys.ErrNotExist` (io/fs's, so `errors.Is(err, os.ErrNotExist)` holds).
- `Delete` of a missing file returns nil, as object stores do.
- `Write` streams `r` to the end and replaces the file; a reader that fails
  leaves the old file where the backend allows it (local renames a finished
  temporary file into place; S3 aborts its multipart upload; GCS cancels the
  upload).

Optional capabilities, found with a type assertion — a driver that lacks one
lacks it, and `fs.Disk` does the work another way or says it cannot:

| Interface | Method | Built-in drivers |
|---|---|---|
| `fsys.Copier` | `Copy(ctx, src, dst)` | all (server-side on S3 and GCS) |
| `fsys.Mover` | `Move(ctx, src, dst)` | local (a rename), memory |
| `fsys.URLer` | `URL(ctx, path)` | local with a `url` setting; S3 and GCS with a public base |
| `fsys.TemporaryURLer` | `TemporaryURL(ctx, path, ttl)` | S3 (presigned, local signing, ≤ 7 days), GCS (V4 signed) |

A disk whose driver has no `TemporaryURLer` still gets temporary URLs from
`fs.Disk`, as links to the framework's signed storage route.

## The drivers

Local and memory come with the root package, because neither costs you
anything — both are the standard library:

```go
fsys.NewLocalStorage(basePath) // refuses a path that leaves basePath, symlinks included
fsys.NewMemoryStorage()
```

A cloud driver lives in its own package and registers itself when you import
it, the way a `database/sql` driver does:

```go
import _ "lemmego.org/fsys/s3"   // or .../gcs

driver, err := fsys.Open("s3", fsys.Settings{
    "bucket":   "uploads",
    "region":   "auto",
    "key":      os.Getenv("S3_ACCESS_KEY_ID"),
    "secret":   os.Getenv("S3_SECRET_ACCESS_KEY"),
    "endpoint": os.Getenv("S3_ENDPOINT"),
    "url":      "https://media.example.com", // public base, optional
})
```

In a Lemmego application, describe the disk in the fs provider's `Configure`
hook instead; `s3.DiskFromEnv` reads `AWS_ACCESS_KEY_ID`,
`AWS_SECRET_ACCESS_KEY`, `AWS_DEFAULT_REGION`, `AWS_BUCKET`, `AWS_ENDPOINT` and
`AWS_URL` (or another prefix, such as `"R2"`) into an `fsys.Disk`:

```go
&fs.Provider{Configure: func(cfg *fs.Config, c *app.ConfigContext) {
    cfg.Disks["s3"] = s3.DiskFromEnv(c.Env(), "AWS")
}}
```

`s3.New`'s endpoint is what makes it work against anything S3-compatible;
leave it empty for AWS itself. The S3 driver uploads through the SDK's
uploader one 5 MiB part at a time, so a large file is never held whole, and
stores each object with the `Content-Type` of its key's extension.
`gcs.New(projectID, bucket, keyFile)` uses Application Default Credentials
when `keyFile` is empty.

**Why the split.** This package is imported by `fs`, `providers/fs` and
`media/provider`, and through them by every application on the framework.
While S3 and GCS lived in the root, all of them linked both cloud SDKs whether
or not they had ever seen a bucket. Measured on a trivial program, importing
this package was the difference between 58 packages and 691, and between a
2.3MB binary and 44MB. So you link the storage you blank-import and nothing
else, and `deps_test.go` measures that rather than trusting it.

> **If you select a driver by name, import it.** A disk configured for `s3`
> without `_ "lemmego.org/fsys/s3"` is refused at boot with the rest of the
> configuration, and the error names the import that is missing.

## Writing your own driver

Implement the four methods, add the capabilities your backend does better,
and register a factory from your package's `init`:

```go
func init() {
    fsys.Register("mystore", func(s fsys.Settings) (fsys.Driver, error) {
        return New(s.Get("bucket"), s.Get("url"))
    })
}
```

Then run the contract the built-in drivers pass in your own tests:

```go
func TestContract(t *testing.T) {
    fsystest.Driver(t, func(t *testing.T) fsys.Driver { return newTestStore(t) })
}
```

It checks a round trip larger than one buffer, replacement, `ErrNotExist`,
deleting a missing file, that a failing reader leaves the old file, that a
cancelled context stops a call, and each capability the driver has.

**Upgrading a v0.7 driver.** `fsys.FS` had twelve methods and no context. Keep
`Open` (now an `io.ReadCloser`), `Write` (now an `io.Reader`), `Delete` and
add `Stat`; `Copy` and `Rename` become the optional `Copier` and `Mover`
(`Move`); `GetUrl` becomes `URLer` or `TemporaryURLer`; drop `Driver`,
`Exists`, `Size`, `CreateDirectory` and `Upload` — `fs.Disk` provides them.

## Testing

```bash
go test ./...
GOWORK=off go test ./...   # as a published module
```

## License

[MIT](https://choosealicense.com/licenses/mit/)
