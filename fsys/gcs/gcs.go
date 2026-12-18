// Package gcs stores files in Google Cloud Storage.
//
// Import it for its side effect to make the "gcs" driver available to
// [fsys.Open], and the Google Cloud SDK is linked only where it is:
//
//	import _ "lemmego.org/fsys/gcs"
package gcs

import (
	"context"
	"fmt"
	"io"
	"mime/multipart"
	"os"
	"strings"

	"cloud.google.com/go/storage"
	"google.golang.org/api/option"

	"lemmego.org/config"
	"lemmego.org/fsys"
)

// GCSStorage is an implementation of StorageInterface for Google Cloud Storage.
type GCSStorage struct {
	// GCS bucket name
	BucketName string

	// GCS client
	Client *storage.Client
}

func New(projectID, bucket, serviceAccountKey string) (*GCSStorage, error) {
	ctx := context.Background()
	client, err := storage.NewClient(ctx, option.WithCredentialsFile(serviceAccountKey))
	if err != nil {
		return nil, err
	}

	return &GCSStorage{
		BucketName: bucket,
		Client:     client,
	}, nil
}

func (gcs *GCSStorage) Driver() string {
	return fsys.DRIVER_GCS
}

func (gcs *GCSStorage) Read(path string) (io.ReadCloser, error) {
	ctx := context.Background()
	reader, err := gcs.Client.Bucket(gcs.BucketName).Object(path).NewReader(ctx)
	if err != nil {
		return nil, err
	}
	return reader, nil
}

func (gcs *GCSStorage) Write(path string, contents []byte) error {
	ctx := context.Background()
	writer := gcs.Client.Bucket(gcs.BucketName).Object(path).NewWriter(ctx)
	defer writer.Close()

	_, err := writer.Write(contents)
	if err != nil {
		return err
	}
	return nil
}

func (gcs *GCSStorage) Delete(path string) error {
	ctx := context.Background()
	return gcs.Client.Bucket(gcs.BucketName).Object(path).Delete(ctx)
}

func (gcs *GCSStorage) Exists(path string) (bool, error) {
	ctx := context.Background()
	_, err := gcs.Client.Bucket(gcs.BucketName).Object(path).Attrs(ctx)
	if err != nil {
		if err == storage.ErrObjectNotExist {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// Size is the object's size in bytes, from its attributes.
func (gcs *GCSStorage) Size(path string) (int64, error) {
	attrs, err := gcs.Client.Bucket(gcs.BucketName).Object(path).Attrs(context.Background())
	if err != nil {
		return 0, err
	}
	return attrs.Size, nil
}

func (gcs *GCSStorage) Rename(oldPath, newPath string) error {
	if err := gcs.Copy(oldPath, newPath); err != nil {
		return err
	}
	return gcs.Delete(oldPath)
}

func (gcs *GCSStorage) Copy(sourcePath, destPath string) error {
	ctx := context.Background()
	src := gcs.Client.Bucket(gcs.BucketName).Object(sourcePath)
	dst := gcs.Client.Bucket(gcs.BucketName).Object(destPath)
	_, err := dst.CopierFrom(src).Run(ctx)
	return err
}

func (gcs *GCSStorage) CreateDirectory(path string) error {
	ctx := context.Background()
	obj := gcs.Client.Bucket(gcs.BucketName).Object(path + "/")
	w := obj.NewWriter(ctx)
	if err := w.Close(); err != nil {
		// If the error message indicates that the object already exists, treat it as success
		if strings.Contains(err.Error(), "PreconditionFailed") {
			return nil
		}
		return err
	}
	return nil
}

func (gcs *GCSStorage) GetUrl(path string) (string, error) {
	return fmt.Sprintf("https://storage.googleapis.com/%s/%s", gcs.BucketName, path), nil
}

func (gcs *GCSStorage) Open(path string) (*os.File, error) {
	ctx := context.Background()
	rc, err := gcs.Client.Bucket(gcs.BucketName).Object(path).NewReader(ctx)
	if err != nil {
		return nil, err
	}
	defer rc.Close()

	tempFile, err := os.CreateTemp("", "gcs_temp_*")
	if err != nil {
		return nil, err
	}

	_, err = io.Copy(tempFile, rc)
	if err != nil {
		tempFile.Close()
		return nil, err
	}

	// Rewind the file pointer to the beginning of the file
	_, err = tempFile.Seek(0, 0)
	if err != nil {
		tempFile.Close()
		return nil, err
	}

	return tempFile, nil
}

func (gcs *GCSStorage) Upload(file multipart.File, header *multipart.FileHeader, dir string) (*os.File, error) {
	ctx := context.Background()
	objectPath := fmt.Sprintf("%s/%s", dir, header.Filename)
	wc := gcs.Client.Bucket(gcs.BucketName).Object(objectPath).NewWriter(ctx)

	_, err := io.Copy(wc, file)
	if err != nil {
		return nil, err
	}

	if err := wc.Close(); err != nil {
		return nil, err
	}

	// Optionally return the opened file after uploading
	return gcs.Open(objectPath)
}

// init makes the driver available to fsys.Open once this package is imported.
func init() {
	fsys.Register(fsys.DRIVER_GCS, func(s fsys.Settings) (fsys.FS, error) {
		return New(
			s.Get("project_id"),
			s.Get("bucket"),
			s.Get("service_account_key"),
		)
	})
}

// DiskFromEnv reads a Google Cloud Storage disk from the variables named
// prefix_*: with "GCS", GCS_PROJECT_ID, GCS_BUCKET and GCS_KEY_FILE, the path
// of the service account's JSON key. Add the result in the fs provider's
// Configure hook:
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
		},
	}
}
