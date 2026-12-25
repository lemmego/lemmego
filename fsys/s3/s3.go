// Package s3 stores files in any S3-compatible bucket: AWS S3, Cloudflare R2,
// MinIO, Backblaze B2, DigitalOcean Spaces, Wasabi.
//
// Import it for its side effect to make the "s3" driver available to
// [fsys.Open], and the AWS SDK is linked only where it is:
//
//	import _ "lemmego.org/fsys/s3"
package s3

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"time"

	"github.com/aws/aws-sdk-go/aws"
	"github.com/aws/aws-sdk-go/aws/awserr"
	"github.com/aws/aws-sdk-go/aws/credentials"
	"github.com/aws/aws-sdk-go/aws/session"
	"github.com/aws/aws-sdk-go/service/s3"
	"github.com/aws/aws-sdk-go/service/s3/s3manager"

	"lemmego.org/config"
	"lemmego.org/fsys"
)

// S3Storage is a disk in an S3-compatible bucket.
type S3Storage struct {
	// BucketName is the bucket the disk's paths are keys in.
	BucketName string

	// S3Client is the SDK client, for anything the driver does not offer.
	S3Client *s3.S3

	// BaseURL is the bucket's public address — a public bucket, a custom
	// domain, a CDN in front of it — that URL builds on. Empty means the
	// bucket is private, and URL says so: use TemporaryURL for a link to a
	// private object.
	BaseURL string

	uploader *s3manager.Uploader
}

// New builds a disk over bucket. An endpoint selects an S3-compatible
// service other than AWS and switches to path-style addressing, which MinIO
// and R2 need. Nothing is sent to the service until the disk is used.
func New(bucket, region, accessKey, secretKey string, baseEndpoint string) (*S3Storage, error) {
	sess, err := session.NewSession(&aws.Config{
		Endpoint:         aws.String(baseEndpoint),
		Region:           aws.String(region),
		Credentials:      credentials.NewStaticCredentials(accessKey, secretKey, ""),
		S3ForcePathStyle: aws.Bool(baseEndpoint != ""),
	})
	if err != nil {
		return nil, err
	}
	client := s3.New(sess)
	return &S3Storage{
		BucketName: bucket,
		S3Client:   client,
		uploader: s3manager.NewUploaderWithClient(client, func(u *s3manager.Uploader) {
			// One part in flight per upload: a part is buffered in memory
			// when the body cannot be read at an offset, and five of them
			// per request is 25 MiB an upload form can make the server hold.
			u.Concurrency = 1
		}),
	}, nil
}

func (s *S3Storage) input() *s3.GetObjectInput {
	return &s3.GetObjectInput{Bucket: aws.String(s.BucketName)}
}

// Open streams the object. A missing object is an error wrapping
// fsys.ErrNotExist.
func (s *S3Storage) Open(ctx context.Context, key string) (io.ReadCloser, error) {
	in := s.input()
	in.Key = aws.String(key)
	out, err := s.S3Client.GetObjectWithContext(ctx, in)
	if err != nil {
		return nil, notExist(err)
	}
	return out.Body, nil
}

// Write uploads r. A body of up to one part (5 MiB) is a single PUT; a
// longer one is a multipart upload, read a part at a time and aborted if r or
// the context fails, so a failed write leaves the object as it was. The
// object's Content-Type comes from the key's extension, so a presigned or
// public link serves it as what it is.
func (s *S3Storage) Write(ctx context.Context, key string, r io.Reader) error {
	in := &s3manager.UploadInput{
		Bucket: aws.String(s.BucketName),
		Key:    aws.String(key),
		Body:   r,
	}
	if contentType := mime.TypeByExtension(path.Ext(key)); contentType != "" {
		in.ContentType = aws.String(contentType)
	}
	uploader := s.uploader
	if uploader == nil {
		uploader = s3manager.NewUploaderWithClient(s.S3Client)
	}
	_, err := uploader.UploadWithContext(ctx, in)
	return err
}

// Delete removes the object. S3 answers success for a key that is not there,
// and so does this.
func (s *S3Storage) Delete(ctx context.Context, key string) error {
	_, err := s.S3Client.DeleteObjectWithContext(ctx, &s3.DeleteObjectInput{
		Bucket: aws.String(s.BucketName),
		Key:    aws.String(key),
	})
	if err != nil && isNotFound(err) {
		return nil
	}
	return err
}

// Stat is a HEAD request. A missing object is an error wrapping
// fsys.ErrNotExist.
func (s *S3Storage) Stat(ctx context.Context, key string) (fsys.FileInfo, error) {
	out, err := s.S3Client.HeadObjectWithContext(ctx, &s3.HeadObjectInput{
		Bucket: aws.String(s.BucketName),
		Key:    aws.String(key),
	})
	if err != nil {
		return fsys.FileInfo{}, notExist(err)
	}
	return fsys.FileInfo{
		Path:        key,
		Size:        aws.Int64Value(out.ContentLength),
		ModTime:     aws.TimeValue(out.LastModified),
		ContentType: aws.StringValue(out.ContentType),
	}, nil
}

// Copy is a server-side copy: the bytes never leave the bucket.
func (s *S3Storage) Copy(ctx context.Context, src, dst string) error {
	_, err := s.S3Client.CopyObjectWithContext(ctx, &s3.CopyObjectInput{
		Bucket:     aws.String(s.BucketName),
		CopySource: aws.String(copySource(s.BucketName, src)),
		Key:        aws.String(dst),
	})
	return notExist(err)
}

// copySource is the bucket and key a copy reads from, URL-encoded as the
// x-amz-copy-source header requires.
func copySource(bucket, key string) string {
	return (&url.URL{Path: bucket + "/" + key}).EscapedPath()
}

// URL is the object's address under BaseURL, with no request and no expiry.
func (s *S3Storage) URL(_ context.Context, key string) (string, error) {
	if s.BaseURL == "" {
		return "", fmt.Errorf("fsys/s3: bucket %q has no public URL configured (the disk's \"url\" setting, "+
			"AWS_URL for s3.DiskFromEnv(env, \"AWS\")), so its objects have no permanent link; "+
			"use TemporaryURL for a presigned one: %w", s.BucketName, fsys.ErrUnsupported)
	}
	return fsys.JoinURL(s.BaseURL, key), nil
}

// TemporaryURL is a presigned GET that works for ttl. It is signed here, with
// the disk's credentials, and sends nothing to the service — so it answers for
// an object that does not exist, which then fails when the link is followed.
// S3's SigV4 caps a presigned link at seven days.
func (s *S3Storage) TemporaryURL(ctx context.Context, key string, ttl time.Duration) (string, error) {
	if ttl <= 0 {
		return "", fmt.Errorf("fsys/s3: a temporary URL needs a positive lifetime, got %s", ttl)
	}
	in := s.input()
	in.Key = aws.String(key)
	req, _ := s.S3Client.GetObjectRequest(in)
	req.SetContext(ctx)
	return req.Presign(ttl)
}

// isNotFound reports an error that means the object is not there: the
// NotFound code the SDK gives a body-less 404 to a HEAD, the NoSuchKey an
// S3-compatible store answers with, or any other 404 about the object.
//
// Only "NotFound" was recognised, so a store that names a missing key
// NoSuchKey — or answers 404 under another code — made Exists fail instead of
// saying no, and a caller cleaning up after a file someone else had already
// removed stopped there. A missing bucket is a 404 too, and is not this: it
// is a misconfiguration, and saying "no such file" would hide it.
func isNotFound(err error) bool {
	var aerr awserr.Error
	if errors.As(err, &aerr) {
		switch aerr.Code() {
		case "NotFound", s3.ErrCodeNoSuchKey:
			return true
		case s3.ErrCodeNoSuchBucket:
			return false
		}
	}
	var failure awserr.RequestFailure
	return errors.As(err, &failure) && failure.StatusCode() == http.StatusNotFound
}

// notExist is err, which errors.Is also reports as os.ErrNotExist when the
// object is not there — the contract the local and memory drivers keep — and
// from which the SDK's own error is still reachable with errors.As.
func notExist(err error) error {
	if isNotFound(err) {
		return fmt.Errorf("%w: %w", os.ErrNotExist, err)
	}
	return err
}

func init() {
	fsys.Register(fsys.DRIVER_S3, func(s fsys.Settings) (fsys.Driver, error) {
		storage, err := New(s.Get("bucket"), s.Get("region"), s.Get("key"), s.Get("secret"), s.Get("endpoint"))
		if err != nil {
			return nil, err
		}
		storage.BaseURL = s.Get("url")
		return storage, nil
	})
}

// DiskFromEnv reads an S3-compatible disk from the variables named prefix_*:
// with "AWS", AWS_ACCESS_KEY_ID, AWS_SECRET_ACCESS_KEY, AWS_DEFAULT_REGION
// (default us-east-1; prefix_REGION is read when it is unset), AWS_BUCKET,
// AWS_ENDPOINT and AWS_URL, the bucket's public or CDN base. Another prefix
// names another bucket or another provider — "R2" reads R2_ACCESS_KEY_ID,
// R2_BUCKET, R2_ENDPOINT, R2_URL and the rest.
//
// An endpoint switches to path-style addressing, which MinIO and R2 need.
// Add the result in the fs provider's Configure hook:
//
//	cfg.Disks["s3"] = s3.DiskFromEnv(c.Env(), "AWS")
func DiskFromEnv(env *config.Env, prefix string) fsys.Disk {
	key := func(name string) string { return prefix + "_" + name }
	region := env.String(key("DEFAULT_REGION"), env.String(key("REGION"), "us-east-1"))
	return fsys.Disk{
		Driver: fsys.DRIVER_S3,
		Settings: fsys.Settings{
			"key":      env.String(key("ACCESS_KEY_ID"), ""),
			"secret":   env.String(key("SECRET_ACCESS_KEY"), ""),
			"region":   region,
			"bucket":   env.String(key("BUCKET"), ""),
			"endpoint": env.String(key("ENDPOINT"), ""),
			"url":      env.String(key("URL"), ""),
		},
	}
}

var (
	_ fsys.Driver         = (*S3Storage)(nil)
	_ fsys.Copier         = (*S3Storage)(nil)
	_ fsys.URLer          = (*S3Storage)(nil)
	_ fsys.TemporaryURLer = (*S3Storage)(nil)
)
