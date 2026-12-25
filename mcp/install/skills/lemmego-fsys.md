## When to use this skill

When storing or serving a file: an upload, a generated export, anything that
does not belong in the database.

## Disks, not drivers

    disk, err := c.Disk("public")      // in a handler
    disk, err := fs.Use(ctx, "s3")     // anywhere with a context
    err = disk.Put(c, "exports/r.csv", data)

Write against a named disk and let configuration pick the driver (`local`,
`s3` for any S3-compatible bucket — AWS, R2, MinIO — `gcs`, `memory`). Code
that reaches for `fsys.NewLocalStorage` directly is code that cannot be
deployed to object storage.

**Every disk method takes a context first** — `Put(ctx, …)`, `Get(ctx, …)`,
`Read`, `Write` (an `io.Reader`, streamed), `Delete`, `Exists`, `Size`, `Copy`,
`Move`, `URL`, `TemporaryURL`. In a handler pass `c`; in a job, its `ctx`. A
cancelled request then cancels the S3 call it started. Do not pass
`context.Background()` from a handler.

A missing file is `errors.Is(err, os.ErrNotExist)` on every driver; deleting
one is not an error. Paths are relative and slash-separated; `..` is refused.

Disks are built on first use, so configuring one costs nothing until it is
touched — do not "warm" them at boot.

## Uploads: c.Store

    stored, err := c.Store("avatar", "public", "avatars",
        app.MaxSize(2<<20), app.FileTypes("image/png", "image/jpeg"))
    if err != nil {
        return err // validation failures are a 422 under the field
    }
    user.AvatarPath = stored.Path // keep the path, not the URL

It sniffs the content type, names the file randomly (or `app.StoreAs(name)`)
with the sniffed extension, and streams it to the disk without reading it
whole. Two things it cannot do for you:

**It stores the submitted bytes verbatim.** No resize, no re-encode, no
metadata stripped — so a phone photograph keeps its EXIF block, **GPS
coordinates included**. Put `lemmego/media` in front of an image upload; see
the `lemmego-media` skill.

**`stored.ClientName` is attacker-controlled.** Show it; never build a path,
a header or a command from it. `c.Store` already keeps it out of the path.

**A call with no rules gets the application's limits**: `UPLOAD_MAX_SIZE`
(default `10MB`) and `UPLOAD_ALLOWED_TYPES` (default JPEG, PNG, GIF, WebP and
PDF), read once at boot — an unreadable value fails `config:check`.
`app.MaxSize` and `app.FileTypes` on a call replace them, higher or lower, and
`app.AnyType()` lifts the type rule for a call that really accepts anything.
Give each upload the narrowest rules it needs anyway: an avatar is an image of
a few megabytes, not "whatever the default allows".

**SVG is not in the default, on purpose.** An SVG can carry `<script>`, and
served from the application's own origin — the public disk, `/storage/` — it
runs as the application with the visitor's cookies. Do not add
`image/svg+xml` to `UPLOAD_ALLOWED_TYPES` to make an icon upload work; accept
it only for files served from another origin, or sanitised first.

## URLs

- `disk.URL(ctx, path)` — a permanent public URL, or an error. The served
  local disk answers `APP_URL/storage/<path>`; a bucket answers only with a
  public base (`AWS_URL`, `R2_URL`, `GCS_URL`). Never hand-build
  `"/storage/" + path`.
- `disk.TemporaryURL(ctx, path, ttl)` — presigned on S3/GCS (no request
  made, at most 7 days); a link to the signed storage route
  (`/storage/signed/<disk>/<path>`, `APP_KEY`, the app clock) on any other
  disk. Use it for anything private.

Store the **path** in the database and build the URL when rendering: a stored
URL breaks when the domain, the CDN or the bucket changes, and a stored
temporary URL has already expired.

Prefer a temporary URL over proxying bytes through the application for
anything large: a proxied download occupies a request goroutine for its whole
duration. Where access rules decide per request (team-only files), check them
in the handler and then redirect to a short-lived temporary URL.

## Testing

    disk := storagetest.Fake(a, "public")   // lemmego.org/fs/storagetest
    a.Post("/avatar").File("avatar", "me.png", png).Send()
    disk.AssertExists("avatars/42.png")
    disk.AssertCount("avatars", 1)

URLs from the fake are `https://storage.test/<disk>/<path>`; temporary ones add
`?expires=` from the app clock, and `disk.Expired(link)` follows `a.Travel`.
Do not point tests at a real bucket.

## Writing your own driver

Implement `fsys.Driver` — `Open`, `Write`, `Delete`, `Stat`, each with a
context — plus optional `fsys.Copier`, `Mover`, `URLer`, `TemporaryURLer`.
`fsys.Register(name, func(fsys.Settings) (fsys.Driver, error))` from an
`init`, and run `fsystest.Driver(t, open)` in its tests. `Settings` is a
`map[string]string`: a typo in a key is not a compile error, so fail the
factory when a required key is missing.

## Check first

`search-docs` section `filesystem`, `module-api` on `fs` and `fsys`.
