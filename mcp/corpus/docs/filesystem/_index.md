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
a folder; in production it is usually an S3-compatible bucket (AWS S3,
Cloudflare R2, MinIO, Backblaze B2) or Google Cloud Storage, because a
container's own disk does not survive a deploy.

You do not want that difference spread through your code. So you write against
a **disk** — a named place to put files — and configure what each one actually
is. `Put` and `Get` work the same either way, and moving from local storage to
a bucket is a configuration change rather than a rewrite:

```go
disk, err := c.Disk("public")
if err != nil {
    return err
}
err = disk.Put(c, "avatars/42.jpg", data)
```

Every disk method takes a `context.Context` first. In a handler that is the
request, `c`, so when the client goes away or a deadline passes, the S3 or GCS
request the disk is making is cancelled with it.

A project starts with two local disks under `storage/`, and you add others as
you need them.

## Disks

`c.Disk(name)` returns a disk by name, and `c.Disk()` the default one
(`FILESYSTEM_DISK`). Code that holds a context rather than a request — a job,
a command, a service — uses `fs.Use`:

```go
import "lemmego.org/fs"

disk, err := fs.Use(ctx, "s3") // *fs.Disk
```

What you can do with a disk:

| Method | What it does |
|---|---|
| `Put(ctx, path, data)` | stores a `[]byte` |
| `Write(ctx, path, r)` | stores what an `io.Reader` yields, streamed to the backend |
| `Get(ctx, path)` | reads the whole file |
| `Read(ctx, path)` | opens it for reading; close what it returns |
| `Exists(ctx, path)` | whether a file is there |
| `Size(ctx, path)` | its length, from metadata — a stat, a `HEAD` — without reading it |
| `Stat(ctx, path)` | size, modification time and stored content type (`*fs.Disk` only) |
| `Delete(ctx, path)` | removes it; removing a file that is not there is not an error |
| `Copy(ctx, src, dst)`, `Move(ctx, src, dst)` | server-side on S3 and GCS, by rename on a local disk |
| `URL(ctx, path)` | the file's permanent public URL |
| `TemporaryURL(ctx, path, ttl)` | a link that stops working after `ttl` |

A missing file is an error that `errors.Is(err, os.ErrNotExist)` reports, on
every driver, rather than a zero size or an empty body.

Paths are slash-separated and relative to the disk: `avatars/42.jpg`. A
leading slash is dropped, and a path containing `..`, `.` or an empty segment
is refused before any driver sees it, the same on every backend.

### Disks are built when first used

Every configured disk exists from boot, but none of them has a driver until
something uses it. An S3 disk creates its SDK session, and a GCS disk its
client and credentials, on its first `Put` or `Get` — so a configuration with
ten disks costs a process that touches one of them nothing for the other nine,
and boot time does not grow with the disks you add. A driver that fails to
build (a missing key file, say) is tried again on the next call rather than
remembered as broken.

## Uploads

`c.Store` validates an upload and streams it to a disk:

```go
func UpdateAvatar(c app.Context) error {
    stored, err := c.Store("avatar", "public", "avatars",
        app.MaxSize(2<<20),
        app.FileTypes("image/png", "image/jpeg", "image/webp"))
    if err != nil {
        return err // a failed rule is a 422 with the field's message
    }
    user.AvatarPath = stored.Path // "avatars/3f9c…e1.png"
    // stored.URL is "https://example.com/storage/avatars/3f9c…e1.png"
    return c.JSON(app.M{"avatar": stored.URL})
}
```

It returns `app.Stored`:

| Field | What it holds |
|---|---|
| `Disk` | the disk's name |
| `Path` | where the file is on the disk — what you keep in a row |
| `URL` | its public URL, or `""` when the disk has none |
| `Size` | its length in bytes |
| `ContentType` | the type sniffed from its first bytes |
| `ClientName` | the name the browser sent — show it, never build a path from it |

**The rules.** `app.MaxSize(bytes)` and `app.FileTypes(types...)` are the
validator's `MaxSize` and `FileTypes` rules, with their messages: a file that
breaks one, or a missing file, comes back as `shared.ValidationErrors` under
the field's name. Return it as it is and the client gets a 422 with the
message, or, for an Inertia form, the error on the field. `FileTypes` sniffs
the first 512 bytes rather than trusting the browser's `Content-Type` or the
filename, and takes a whole family as `"image/*"`.

**The defaults.** A call that sets no rules still has limits: files up to
10 MB, of the types `image/jpeg`, `image/png`, `image/gif`, `image/webp` and
`application/pdf`. Change them for the whole application with two variables:

```bash
UPLOAD_MAX_SIZE=25MB                           # or 512KB, 1.5GB, or bytes
UPLOAD_ALLOWED_TYPES=image/*,application/pdf   # exact types or families
```

A rule on a call replaces the default it covers, higher or lower:
`app.MaxSize` replaces the size and `app.FileTypes` the types, each leaving the
other default in place. For a call that really does take any file — restoring
a backup, say — use `app.AnyType()`:

```go
stored, err := c.Store("backup", "", "restores", app.AnyType(), app.MaxSize(2<<30))
```

The file is still named by its sniffed type, so an HTML file stored this way
is stored as `.html`. Serve such files from another origin, or as downloads,
never from your own.

{{< callout type="warning" >}}
SVG is not among the default types. Add it with care: an SVG is an XML
document that can carry `<script>` and event handlers, and served from your
application's own origin — the public disk, a `/storage/` URL — it runs as
your application, with the visitor's cookies. Accept SVG only for files you
serve from another origin, or sanitise first.
{{< /callout >}}

**The name.** The stored name is random — or the one you give with
`app.StoreAs("user-42")` — with the extension of the sniffed type. The
client's filename never decides a path, so nobody can upload `../../.env`,
overwrite another person's `screenshot.png`, or store HTML as `.png` and have
it served from your origin.

**Memory.** The file is copied from the parsed multipart form, which keeps
anything past 32 MiB in a temporary file, straight to the disk's driver: an S3
disk uploads it in 5 MiB parts and a local disk writes it beside the target
and renames it into place. Neither reads it into memory whole, and a failed
upload leaves no partial file behind.

A repeated field, or a file an input struct already holds, goes through
`c.StoreFile(header, disk, dir, rules...)`.

For images you want resized and stripped of their metadata, use
[Media & images](/docs/media/) instead: it stores renditions it re-encoded,
never the submitted bytes.

## URLs

### Public URLs

`disk.URL(ctx, path)` is the address a browser can fetch a file at, built from
configuration with no request made:

| Disk | Its URL |
|---|---|
| the local disk `fs.Provider` serves | `APP_URL` + `/storage/` + the path |
| a bucket with a public or CDN address | that address (`AWS_URL`, `R2_URL`, `GCS_URL`) + the path |
| anything else | an error |

`fs.URL(ctx, "public", path)` does the same from a context. A disk with no
public address — the private local disk, a private bucket — answers an error
that wraps `errors.ErrUnsupported` and says what to set, rather than a
filesystem path or a link that will not work. Use a temporary URL for those.

### Temporary URLs

`disk.TemporaryURL(ctx, path, ttl)` is a link that works for `ttl` and then
stops:

```go
link, err := disk.TemporaryURL(c, "exports/2026-12.csv", 15*time.Minute)
```

- **S3-compatible storage and GCS** answer with a presigned URL, signed
  locally with the disk's credentials — no request to the service. S3 caps a
  presigned link at seven days.
- **Every other disk** — local, memory, a driver of your own — answers with a
  link to the framework's signed storage route,
  `APP_URL/storage/signed/<disk>/<path>?expires=…&signature=…`, signed with
  `APP_KEY`. `fs.Provider` serves that route: it checks the signature and
  that the link has not expired by the application's clock, then streams the
  file with `Cache-Control: private, no-store`. A link that was altered or has
  expired is a 403. With no `APP_KEY` the call is an error saying so.

`fs.TemporaryURL(ctx, disk, path, ttl)` does the same from a context. The
route is mounted at `/storage/signed/` unless `fs.Config.SignedPrefix` says
otherwise.

## Configuration

The fs provider reads its configuration, `fs.Config`, once before anything
starts. It holds the disks by name and which one is the default:

| Env variable | Default | What it sets |
|---|---|---|
| `FILESYSTEM_DISK` | `local` | the disk `c.Disk()` returns |
| `STORAGE_PATH` | `./storage` | where the two local disks live: `local` at `<path>/app/private` and `public` at `<path>/app/public` |
| `APP_URL`, `APP_KEY` | | what public URLs and temporary links are built and signed with |
| `UPLOAD_MAX_SIZE` | `10MB` | the largest file `c.Store` accepts when a call sets no `MaxSize` |
| `UPLOAD_ALLOWED_TYPES` | `image/jpeg,image/png,image/gif,image/webp,application/pdf` | the types it accepts when a call sets no `FileTypes` |

Make `STORAGE_PATH` absolute in a deployment, so a binary started from another
directory writes uploads to the same place.

The two upload limits are part of the framework's own settings,
`app.Config.Upload`, read once with the rest of the configuration before
anything starts. A size is bytes or a number with a unit — `KB`, `MB` and
`GB` (or `K`, `M`, `G`, `KiB`, `MiB`, `GiB`) count in 1024s. A size that
cannot be read or is `0`, or a type that is not `type/subtype` or `type/*`
(`image` or `*/*`, say), stops the boot with every other configuration
problem, and `config:check` reports it.

The scaffolded provider serves the `public` disk in full:

```go
&fs.Provider{PublicDisk: "public", PublicEntireDisk: true}
```

`PublicPrefix` moves the mount from `/storage/`, and `Public: []string{"avatars"}`
serves only those directories of the disk — which is also what `URL` answers
for. The default disk is never served.

A cloud disk is added in the provider's `Configure` hook, where its driver
package is imported anyway. `s3.DiskFromEnv` reads an S3-compatible disk from
the variables with the prefix you name — with `"AWS"`, `AWS_ACCESS_KEY_ID`,
`AWS_SECRET_ACCESS_KEY`, `AWS_DEFAULT_REGION` (default `us-east-1`),
`AWS_BUCKET`, `AWS_ENDPOINT` and `AWS_URL`:

```go
// bootstrap/providers.go
import (
    "lemmego.org/app"
    "lemmego.org/fsys/s3"
    "lemmego.org/providers/fs"
)

&fs.Provider{Configure: func(cfg *fs.Config, c *app.ConfigContext) {
    cfg.Disks["s3"] = s3.DiskFromEnv(c.Env(), "AWS")
    // Cloudflare R2: R2_ACCESS_KEY_ID, R2_SECRET_ACCESS_KEY, R2_BUCKET,
    // R2_ENDPOINT, and R2_URL for a public bucket or custom domain
    cfg.Disks["r2"] = s3.DiskFromEnv(c.Env(), "R2")
}}
```

An endpoint switches the disk to path-style addressing, which MinIO and R2
need. `gcs.DiskFromEnv(c.Env(), "GCS")` reads `GCS_PROJECT_ID`, `GCS_BUCKET`,
`GCS_KEY_FILE` (Application Default Credentials when it is empty) and
`GCS_URL` the same way. A disk is an `fsys.Disk{Driver, Settings}`, so you can
also write one out by hand; every driver reads the `url` setting.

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

## Testing

`storagetest.Fake` puts an in-memory disk behind one of yours for the rest of
the test. Everything that reaches the disk by name — `c.Store`, `c.Disk`,
`fs.Use`, the media pipeline — writes to memory instead:

```go
import "lemmego.org/fs/storagetest"

func TestUploadingAnAvatar(t *testing.T) {
    a := testapp.New(t)
    disk := storagetest.Fake(a, "public")

    a.Post("/settings/avatar").ActingAs(user).
        File("avatar", "me.png", pngBytes).
        Send().AssertStatus(http.StatusOK)

    disk.AssertExists("avatars/42.png")
    disk.AssertMissing("avatars/old.png")
    disk.AssertCount("avatars", 1)
}
```

`File(field, filename, contents)` on a test request builds the
`multipart/form-data` body, and `Field(name, value)` adds the form's other
values.

The fake's URLs are deterministic, so a test can assert on them:
`disk.URL("avatars/42.png")` is `https://storage.test/public/avatars/42.png`,
and a temporary URL is the same with `?expires=<unix seconds>`, minted by the
application's clock — so `a.FreezeTime` makes it exact, and after `a.Travel`
`disk.Expired(link)` says whether it has run out. `disk.Get(path)` returns
what was stored, `disk.Put(path, data)` puts a file there before the request,
and a failed assertion lists what the disk holds.

## Writing a driver

A driver is the one interface here you implement, and it is four methods:

```go
type Driver interface {
    Open(ctx context.Context, path string) (io.ReadCloser, error)
    Write(ctx context.Context, path string, r io.Reader) error
    Delete(ctx context.Context, path string) error
    Stat(ctx context.Context, path string) (fsys.FileInfo, error)
}
```

`Open` and `Stat` of a missing file return an error wrapping
`fsys.ErrNotExist`; `Delete` of one returns nil. Everything else a disk offers
is built on these. A driver whose backend does better adds optional methods,
found with a type assertion: `fsys.Copier` and `fsys.Mover` for server-side
copies and renames, `fsys.URLer` for public URLs, `fsys.TemporaryURLer` for
presigned links. A driver without `TemporaryURLer` still gets temporary URLs
through the signed storage route.

Register it from your package's `init`, and check it against the contract the
built-in drivers pass:

```go
func init() {
    fsys.Register("mystore", func(s fsys.Settings) (fsys.Driver, error) {
        return New(s.Get("bucket"), s.Get("url"))
    })
}

func TestContract(t *testing.T) {
    fsystest.Driver(t, func(t *testing.T) fsys.Driver { return newTestStore(t) })
}
```

## Next steps

- [Media & images](/docs/media/) — resizing and re-encoding before you store.
- [Configuration](/docs/configuration) — declaring your disks.
- [Deployment](/docs/deployment/) — pointing a disk at cloud storage.
