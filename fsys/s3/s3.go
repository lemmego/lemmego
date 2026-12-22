// Package s3 stores files in any S3-compatible bucket.
//
// Import it for its side effect to make the "s3" driver available to
// [fsys.Open], and the AWS SDK is linked only where it is:
//
//	import _ "lemmego.org/fsys/s3"
package s3

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"time"

	"github.com/aws/aws-sdk-go/aws"
	"github.com/aws/aws-sdk-go/aws/awserr"
	"github.com/aws/aws-sdk-go/aws/credentials"
	"github.com/aws/aws-sdk-go/aws/session"
	"github.com/aws/aws-sdk-go/service/s3"

	"lemmego.org/config"
	"lemmego.org/fsys"
)

// S3Storage is an implementation of StorageInterface for Amazon S3.
type S3Storage struct {
	// S3 bucket name
	BucketName string

	// AWS session
	Session *session.Session

	// AWS S3 client
	S3Client *s3.S3
}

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

	return &S3Storage{
		BucketName: bucket,
		S3Client:   s3.New(sess),
	}, nil
}

func (s3s *S3Storage) Driver() string {
	return fsys.DRIVER_S3
}

func (s3s *S3Storage) Read(path string) (io.ReadCloser, error) {
	// Specify the bucket name and object key
	input := &s3.GetObjectInput{
		Bucket: aws.String(s3s.BucketName),
		Key:    aws.String(path),
	}

	// Retrieve the object
	result, err := s3s.S3Client.GetObject(input)
	if err != nil {
		return nil, notExist(err)
	}

	return result.Body, nil
}

// Write writes the given contents to the specified path in S3 storage.
func (s3s *S3Storage) Write(path string, contents []byte) error {
	// Specify the bucket name, object key, and content
	input := &s3.PutObjectInput{
		Bucket: aws.String(s3s.BucketName),
		Key:    aws.String(path),
		Body:   bytes.NewReader(contents),
	}

	// Upload the object to S3
	_, err := s3s.S3Client.PutObject(input)
	if err != nil {
		return err
	}

	return nil
}

// Delete deletes the file at the specified path from S3 storage.
func (s3s *S3Storage) Delete(path string) error {
	// Specify the bucket name and object key
	input := &s3.DeleteObjectInput{
		Bucket: aws.String(s3s.BucketName),
		Key:    aws.String(path),
	}

	// Delete the object from S3
	_, err := s3s.S3Client.DeleteObject(input)
	if err != nil {
		return err
	}

	return nil
}

// Size is the object's size in bytes, from a HEAD request. A missing
// object is an error that errors.Is reports as os.ErrNotExist, as it is for
// every other driver.
func (s3s *S3Storage) Size(path string) (int64, error) {
	output, err := s3s.S3Client.HeadObject(&s3.HeadObjectInput{
		Bucket: aws.String(s3s.BucketName),
		Key:    aws.String(path),
	})
	if err != nil {
		return 0, notExist(err)
	}
	return aws.Int64Value(output.ContentLength), nil
}

// Exists checks if the file exists at the specified path in S3 storage.
func (s3s *S3Storage) Exists(path string) (bool, error) {
	// Specify the bucket name and object key
	input := &s3.HeadObjectInput{
		Bucket: aws.String(s3s.BucketName),
		Key:    aws.String(path),
	}

	// HeadObject checks if the object exists without retrieving the object itself
	_, err := s3s.S3Client.HeadObject(input)
	if err != nil {
		if isNotFound(err) {
			return false, nil
		}
		// If any other error occurs, return it
		return false, err
	}

	// If no error occurred, the object exists
	return true, nil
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

// Rename renames the file from the oldPath to the newPath in S3 storage.
func (s3s *S3Storage) Rename(oldPath, newPath string) error {
	// Use CopyObject to copy the object to the new path
	_, err := s3s.S3Client.CopyObject(&s3.CopyObjectInput{
		Bucket:     aws.String(s3s.BucketName),
		CopySource: aws.String(s3s.BucketName + "/" + oldPath),
		Key:        aws.String(newPath),
	})
	if err != nil {
		return err
	}

	// After copying, delete the original object
	if err := s3s.Delete(oldPath); err != nil {
		return err
	}

	return nil
}

// Copy copies the file from the source path to the destination path in S3 storage.
func (s3s *S3Storage) Copy(sourcePath, destPath string) error {
	_, err := s3s.S3Client.CopyObject(&s3.CopyObjectInput{
		Bucket:     aws.String(s3s.BucketName),
		CopySource: aws.String(s3s.BucketName + "/" + sourcePath),
		Key:        aws.String(destPath),
	})
	if err != nil {
		return err
	}
	return nil
}

func (s3s *S3Storage) CreateDirectory(path string) error {
	// S3 doesn't have directories in the same way as local filesystems,
	// but you can mimic directory creation by creating an empty object with a trailing slash.
	input := &s3.PutObjectInput{
		Bucket: aws.String(s3s.BucketName),
		Key:    aws.String(path + "/"), // Add trailing slash to simulate directory
		Body:   bytes.NewReader([]byte{}),
	}

	_, err := s3s.S3Client.PutObject(input)
	if err != nil {
		// If the error indicates that the object already exists, treat it as success
		if aerr, ok := err.(awserr.Error); ok && aerr.Code() == "ObjectAlreadyExists" {
			return nil
		}
		return err
	}
	return nil
}

// GetUrl returns the URL of the file at the specified path in S3 storage.
func (s3s *S3Storage) GetUrl(path string) (string, error) {
	// Format the URL based on the bucket name and object key
	if exists, err := s3s.Exists(path); err != nil || !exists {
		return "", fmt.Errorf("file not found: %s", path)
	}
	req, _ := s3s.S3Client.GetObjectRequest(&s3.GetObjectInput{
		Bucket: aws.String(s3s.BucketName),
		Key:    aws.String(path),
	})
	urlStr, err := req.Presign(15 * time.Minute)
	return urlStr, err
}

func (s3s *S3Storage) Open(path string) (*os.File, error) {
	output, err := s3s.S3Client.GetObject(&s3.GetObjectInput{
		Bucket: aws.String(s3s.BucketName),
		Key:    aws.String(path),
	})
	if err != nil {
		return nil, err
	}
	defer output.Body.Close()

	tempFile, err := os.CreateTemp("", "s3_temp_*")
	if err != nil {
		return nil, err
	}

	_, err = io.Copy(tempFile, output.Body)
	if err != nil {
		tempFile.Close()
		return nil, err
	}

	_, err = tempFile.Seek(0, 0)
	if err != nil {
		tempFile.Close()
		return nil, err
	}

	return tempFile, nil
}

func (s3s *S3Storage) Upload(file multipart.File, header *multipart.FileHeader, dir string) (*os.File, error) {
	objectPath := fmt.Sprintf("%s/%s", dir, header.Filename)
	_, err := s3s.S3Client.PutObject(&s3.PutObjectInput{
		Bucket: aws.String(s3s.BucketName),
		Key:    aws.String(objectPath),
		Body:   file,
	})
	if err != nil {
		return nil, err
	}

	// Optionally return the opened file after uploading
	return s3s.Open(objectPath)
}

// init makes the driver available to fsys.Open once this package is imported.
//
// The settings are the keys fs already reads from a disk's configuration,
// so an application that moves from constructing this directly to selecting
// it by name changes nothing but the import.
func init() {
	fsys.Register(fsys.DRIVER_S3, func(s fsys.Settings) (fsys.FS, error) {
		return New(
			s.Get("bucket"),
			s.Get("region"),
			s.Get("key"),
			s.Get("secret"),
			s.Get("endpoint"),
		)
	})
}

// DiskFromEnv reads an S3-compatible disk from the variables named prefix_*:
// with "AWS", AWS_ACCESS_KEY_ID, AWS_SECRET_ACCESS_KEY, AWS_DEFAULT_REGION
// (default us-east-1; prefix_REGION is read when it is unset), AWS_BUCKET and
// AWS_ENDPOINT. Another prefix names another bucket or another provider — "R2"
// reads R2_ACCESS_KEY_ID, R2_BUCKET, R2_ENDPOINT and the rest.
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
		},
	}
}
