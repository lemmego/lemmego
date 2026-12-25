package app

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"path"
	"sort"
	"strings"
)

// Stored is a file c.Store put on a disk.
type Stored struct {
	// Disk is the disk's name.
	Disk string
	// Path is where the file is on the disk — what to keep in a row, and
	// what fs.URL, Disk.TemporaryURL and Disk.Read take.
	Path string
	// URL is the file's public URL, or "" when the disk has none (a private
	// bucket, the unserved local disk): use a temporary URL for those.
	URL string
	// Size is the file's length in bytes.
	Size int64
	// ContentType is the media type sniffed from the file's first bytes —
	// never the browser's claim.
	ContentType string
	// ClientName is the name the browser sent with the file. It is the
	// client's string: show it, never build a path from it.
	ClientName string
}

// StoreOption is a rule or a choice for c.Store.
type StoreOption func(*storeOptions)

type storeOptions struct {
	maxSize  int64
	types    []string
	typesSet bool
	anyType  bool
	name     string
}

// MaxSize refuses a file larger than bytes, with the validator's "max.file"
// message under the field's name. It replaces UPLOAD_MAX_SIZE (10 MB unless
// configured) for this call, higher or lower; 0 or less leaves it.
func MaxSize(bytes int64) StoreOption {
	return func(o *storeOptions) { o.maxSize = bytes }
}

// FileTypes refuses a file whose content — sniffed from its first 512 bytes,
// never the client's Content-Type or filename — is not one of types: exact
// ("image/png") or a whole family ("image/*"). It replaces
// UPLOAD_ALLOWED_TYPES (app.DefaultUploadTypes unless configured) for this
// call.
func FileTypes(types ...string) StoreOption {
	return func(o *storeOptions) { o.types, o.typesSet = append(o.types, types...), true }
}

// AnyType accepts a file of any type on this call, in place of
// UPLOAD_ALLOWED_TYPES — for a call that really does, such as a backup
// restore. The file is still named by its sniffed type, so HTML stored
// this way is stored as .html; serve such files from another origin, or as
// downloads.
func AnyType() StoreOption {
	return func(o *storeOptions) { o.anyType = true }
}

// StoreAs names the stored file, which is otherwise random. The name is the
// server's choice — a user id, a slug — and never the client's: without an
// extension, the one for the sniffed type is added.
func StoreAs(name string) StoreOption {
	return func(o *storeOptions) { o.name = name }
}

// Store validates the upload in the form field and streams it to dir on the
// named disk (the default disk for ""), answering where it went:
//
//	stored, err := c.Store("avatar", "public", "avatars",
//	    app.MaxSize(2<<20), app.FileTypes("image/png", "image/jpeg", "image/webp"))
//	if err != nil {
//	    return err // a rule that failed is a 422 with the field's message
//	}
//	user.AvatarPath = stored.Path // stored.URL is its public URL
//
// With no MaxSize or FileTypes, the application's upload limits apply:
// UPLOAD_MAX_SIZE (10 MB) and UPLOAD_ALLOWED_TYPES (JPEG, PNG, GIF, WebP and
// PDF — see app.DefaultUploadTypes for why not SVG). AnyType lifts the type
// rule for one call.
//
// A missing file and a failed rule are shared.ValidationErrors under the
// field's name, which a handler returns as they are: a 422 with the messages,
// or back to the form for an Inertia request. Anything else — the disk, the
// network — is an ordinary error.
//
// The file is named from what it is rather than what the client called it: a
// random name (or StoreAs) and the extension of the sniffed type, so a
// client cannot choose a path, overwrite another upload, or store HTML under
// .png. It is copied from the parsed multipart form, which keeps anything
// past 32 MiB in a temporary file rather than memory, straight to the disk's
// driver: an S3 disk uploads it in parts, a local one writes it beside the
// target and renames it into place, and neither reads it whole.
func (c *Ctx) Store(field, disk, dir string, opts ...StoreOption) (Stored, error) {
	_, header, err := c.FormFile(field)
	if err != nil {
		if errors.Is(err, http.ErrMissingFile) || errors.Is(err, http.ErrNotMultipart) {
			v := c.Validator()
			v.Field(field, nil).Required()
			return Stored{}, v.Validate()
		}
		return Stored{}, fmt.Errorf("store %q: reading the upload: %w", field, err)
	}
	return c.storeFile(field, header, disk, dir, opts)
}

// StoreFile is Store for a file already in hand — one of a repeated field's
// files, or one an input bound by httpin holds — reported under the name
// "file" when a rule fails.
func (c *Ctx) StoreFile(header *multipart.FileHeader, disk, dir string, opts ...StoreOption) (Stored, error) {
	return c.storeFile("file", header, disk, dir, opts)
}

func (c *Ctx) storeFile(field string, header *multipart.FileHeader, diskName, dir string, opts []StoreOption) (Stored, error) {
	var o storeOptions
	for _, opt := range opts {
		opt(&o)
	}
	// The application's limits, unless this call set its own.
	limits := c.App().Config().Upload
	maxSize, types := limits.MaxSize, limits.AllowedTypes
	if o.maxSize > 0 {
		maxSize = o.maxSize
	}
	if o.typesSet {
		types = o.types
	}
	if o.anyType {
		types = nil
	}
	v := c.Validator()
	rules := v.Field(field, header).Required()
	if maxSize > 0 {
		rules.MaxSize(maxSize)
	}
	if len(types) > 0 {
		rules.FileTypes(types...)
	}
	if err := v.Validate(); err != nil {
		return Stored{}, err
	}

	disk, err := c.Disk(diskName)
	if err != nil {
		return Stored{}, err
	}
	file, err := header.Open()
	if err != nil {
		return Stored{}, fmt.Errorf("store %q: opening the upload: %w", field, err)
	}
	defer file.Close()

	contentType, err := sniffReader(file)
	if err != nil {
		return Stored{}, fmt.Errorf("store %q: reading the upload: %w", field, err)
	}
	name := o.name
	if name == "" {
		if name, err = randomName(); err != nil {
			return Stored{}, err
		}
	} else if strings.ContainsAny(name, "/\\") || name == "." || name == ".." {
		return Stored{}, fmt.Errorf("store %q: StoreAs(%q) names a path, not a file", field, name)
	}
	if path.Ext(name) == "" {
		name += extensionFor(contentType)
	}
	stored := Stored{
		Disk:        disk.Name(),
		Path:        joinStoredPath(dir, name),
		Size:        header.Size,
		ContentType: mediaType(contentType),
		ClientName:  header.Filename,
	}
	if err := disk.Write(c, stored.Path, file); err != nil {
		return Stored{}, fmt.Errorf("store %q on the %q disk: %w", field, stored.Disk, err)
	}
	if url, err := disk.URL(c, stored.Path); err == nil {
		stored.URL = url
	}
	return stored, nil
}

// Disk returns the named disk, or the default one for no name or "". It
// builds nothing: a disk's driver is built when it is first used.
//
//	disk, err := c.Disk("s3")
//	link, err := disk.TemporaryURL(c, "exports/report.csv", 15*time.Minute)
func (c *Ctx) Disk(name ...string) (Disk, error) {
	fm := c.App().FileSystem()
	if fm == nil {
		return nil, errors.New("app: the application has no file system; register fs.Provider")
	}
	if len(name) == 0 || name[0] == "" {
		return fm.Disk()
	}
	return fm.Disk(name[0])
}

// sniffReader detects r's type from its first 512 bytes and rewinds it.
func sniffReader(r io.ReadSeeker) (string, error) {
	buf := make([]byte, 512)
	n, err := io.ReadFull(r, buf)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return "", err
	}
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	return http.DetectContentType(buf[:n]), nil
}

// usualExtensions names the types http.DetectContentType reports with the
// extension people expect. The system MIME table lists several for most of
// them, and sorted its first is rarely the one anybody uses: .jfif for a
// JPEG, .conf for plain text, .m4v for an MP4.
var usualExtensions = map[string]string{
	"image/jpeg": ".jpg", "image/png": ".png", "image/gif": ".gif", "image/webp": ".webp",
	"image/bmp": ".bmp", "image/x-icon": ".ico", "image/svg+xml": ".svg",
	"application/pdf": ".pdf", "application/zip": ".zip", "application/x-gzip": ".gz",
	"application/json": ".json", "application/octet-stream": ".bin", "application/wasm": ".wasm",
	"text/plain": ".txt", "text/html": ".html", "text/xml": ".xml", "text/csv": ".csv",
	"video/mp4": ".mp4", "video/webm": ".webm", "video/avi": ".avi",
	"audio/mpeg": ".mp3", "audio/wave": ".wav", "audio/ogg": ".ogg", "application/ogg": ".ogg",
	"audio/aiff": ".aiff", "audio/midi": ".mid", "font/woff": ".woff", "font/woff2": ".woff2",
	"font/ttf": ".ttf", "font/otf": ".otf",
}

// extensionFor is the extension for a sniffed type: the usual one, else the
// first the MIME table lists, sorted, that is short and plain, else "".
func extensionFor(contentType string) string {
	if extension, ok := usualExtensions[mediaType(contentType)]; ok {
		return extension
	}
	extensions, _ := mime.ExtensionsByType(mediaType(contentType))
	sort.Strings(extensions)
	for _, candidate := range extensions {
		if len(candidate) < 2 || len(candidate) > 16 || candidate[0] != '.' {
			continue
		}
		safe := true
		for _, r := range candidate[1:] {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9') {
				safe = false
				break
			}
		}
		if safe {
			return candidate
		}
	}
	return ""
}

// randomName is 128 random bits in hex: no collision between two people's
// "screenshot.png", and nothing a client chose.
func randomName() (string, error) {
	random := make([]byte, 16)
	if _, err := rand.Read(random); err != nil {
		return "", fmt.Errorf("store: generating a file name: %w", err)
	}
	return hex.EncodeToString(random), nil
}

func joinStoredPath(dir, name string) string {
	dir = strings.Trim(dir, "/")
	if dir == "" {
		return name
	}
	return dir + "/" + name
}
