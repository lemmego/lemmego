// Package gcs stores files in Google Cloud Storage.
//
// Import it for its side effect to make the "gcs" driver available to
// [fsys.Open], and the Google Cloud SDK is linked only where it is:
//
//	import _ "lemmego.org/fsys/gcs"
package gcs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"os"
	"path"
	"time"

	"cloud.google.com/go/storage"
	"google.golang.org/api/option"

	"lemmego.org/config"
	"lemmego.org/fsys"
)

// GCSStorage is a disk in a Google Cloud Storage bucket.
type GCSStorage struct {
	// BucketName is the bucket the disk's paths are object names in.
	BucketName string

	// Client is the SDK client, for anything the driver does not offer.
	Client *storage.Client

	// BaseURL is the bucket's public address — a public bucket, a load
	// balancer or CDN in front of it — that URL builds on. Empty means the
	// bucket is private; use TemporaryURL.
	BaseURL string
}

// New builds a disk over bucket with the service account key at
// serviceAccountKey, or Application Default Credentials when it is empty.
func New(projectID, bucket, serviceAccountKey string) (*GCSStorage, error) {
	var opts []option.ClientOption
	if serviceAccountKey != "" {
		opts = append(opts, option.WithCredentialsFile(serviceAccountKey))
	}
	client, err := storage.NewClient(context.Background(), opts...)
	if err != nil {
		return nil, err
	}
	return &GCSStorage{BucketName: bucket, Client: client}, nil
}

func (g *GCSStorage) object(name string) *storage.ObjectHandle {
	return g.Client.Bucket(g.BucketName).Object(name)
}

// Open streams the object. A missing object is an error wrapping
// fsys.ErrNotExist.
func (g *GCSStorage) Open(ctx context.Context, name string) (io.ReadCloser, error) {
	reader, err := g.object(name).NewReader(ctx)
	if err != nil {
		return nil, notExist(err)
	}
	return reader, nil
}

// Write uploads r in chunks. The object appears only when the upload
// completes, so a reader or context that fails part way leaves the object as
// it was. Its Content-Type comes from the name's extension.
func (g *GCSStorage) Write(ctx context.Context, name string, r io.Reader) error {
	// A context of its own, cancelled on a failed copy: the SDK abandons an
	// upload only when the writer's context is cancelled, and Close on a
	// half-written object would otherwise commit what was sent.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	writer := g.object(name).NewWriter(ctx)
	if contentType := mime.TypeByExtension(path.Ext(name)); contentType != "" {
		writer.ContentType = contentType
	}
	if _, err := io.Copy(writer, r); err != nil {
		cancel()
		_ = writer.Close()
		return err
	}
	// Close is where the upload is finished, and where it fails.
	return writer.Close()
}

// Delete removes the object. One that is not there is not an error.
func (g *GCSStorage) Delete(ctx context.Context, name string) error {
	if err := g.object(name).Delete(ctx); err != nil && !errors.Is(err, storage.ErrObjectNotExist) {
		return err
	}
	return nil
}

// Stat reads the object's metadata, one JSON request.
func (g *GCSStorage) Stat(ctx context.Context, name string) (fsys.FileInfo, error) {
	attrs, err := g.object(name).Attrs(ctx)
	if err != nil {
		return fsys.FileInfo{}, notExist(err)
	}
	return fsys.FileInfo{Path: name, Size: attrs.Size, ModTime: attrs.Updated, ContentType: attrs.ContentType}, nil
}

// Copy is a server-side copy: the bytes never leave Google.
func (g *GCSStorage) Copy(ctx context.Context, src, dst string) error {
	_, err := g.object(dst).CopierFrom(g.object(src)).Run(ctx)
	return notExist(err)
}

// URL is the object's address under BaseURL, with no request and no expiry.
func (g *GCSStorage) URL(_ context.Context, name string) (string, error) {
	if g.BaseURL == "" {
		return "", fmt.Errorf("fsys/gcs: bucket %q has no public URL configured (the disk's \"url\" setting, "+
			"GCS_URL for gcs.DiskFromEnv(env, \"GCS\")), so its objects have no permanent link; "+
			"use TemporaryURL for a signed one: %w", g.BucketName, fsys.ErrUnsupported)
	}
	return fsys.JoinURL(g.BaseURL, name), nil
}

// TemporaryURL is a V4 signed GET that works for ttl (at most seven days),
// signed with the client's credentials — a service account key, or the IAM
// signBlob API when the credentials hold no key.
func (g *GCSStorage) TemporaryURL(_ context.Context, name string, ttl time.Duration) (string, error) {
	if ttl <= 0 {
		return "", fmt.Errorf("fsys/gcs: a temporary URL needs a positive lifetime, got %s", ttl)
	}
	return g.Client.Bucket(g.BucketName).SignedURL(name, &storage.SignedURLOptions{
		Method:  "GET",
		Expires: time.Now().Add(ttl),
		Scheme:  storage.SigningSchemeV4,
	})
}

// notExist is err, which errors.Is also reports as fsys.ErrNotExist when the
// object is not there, the SDK's error still reachable underneath.
func notExist(err error) error {
	if errors.Is(err, storage.ErrObjectNotExist) {
		return fmt.Errorf("%w: %w", os.ErrNotExist, err)
	}
	return err
}

// init makes the driver available to fsys.Open once this package is imported.
func init() {
	fsys.Register(fsys.DRIVER_GCS, func(s fsys.Settings) (fsys.Driver, error) {
		storage, err := New(s.Get("project_id"), s.Get("bucket"), s.Get("service_account_key"))
		if err != nil {
			return nil, err
		}
		storage.BaseURL = s.Get("url")
		return storage, nil
	})
}

// DiskFromEnv reads a Google Cloud Storage disk from the variables named
// prefix_*: with "GCS", GCS_PROJECT_ID, GCS_BUCKET, GCS_KEY_FILE, the path
// of the service account's JSON key, and GCS_URL, the bucket's public base.
// Add the result in the fs provider's Configure hook:
//
//	cfg.Disks["gcs"] = gcs.DiskFromEnv(c.Env(), "GCS")
func DiskFromEnv(env *config.Env, prefix string) fsys.Disk {
	key := func(name string) string { return prefix + "_" + name }
	return fsys.Disk{
		Driver: fsys.DRIVER_GCS,
		Settings: fsys.Settings{
			"project_id":          env.String(key("PROJECT_ID"), ""),
			"bucket":              env.String(key("BUCKET"), ""),
			"service_account_key": env.String(key("KEY_FILE"), ""),
			"url":                 env.String(key("URL"), ""),
		},
	}
}

var (
	_ fsys.Driver         = (*GCSStorage)(nil)
	_ fsys.Copier         = (*GCSStorage)(nil)
	_ fsys.URLer          = (*GCSStorage)(nil)
	_ fsys.TemporaryURLer = (*GCSStorage)(nil)
)
