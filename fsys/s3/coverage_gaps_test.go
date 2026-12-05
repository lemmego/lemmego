package s3

import (
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go/aws"
	"github.com/aws/aws-sdk-go/aws/credentials"
	"github.com/aws/aws-sdk-go/aws/session"
	awsS3 "github.com/aws/aws-sdk-go/service/s3"
)

func newCoverageStorage(t *testing.T, handler http.HandlerFunc) *S3Storage {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	sess, err := session.NewSession(&aws.Config{
		Endpoint:         aws.String(server.URL),
		Region:           aws.String("us-east-1"),
		Credentials:      credentials.NewStaticCredentials("access", "secret", ""),
		S3ForcePathStyle: aws.Bool(true),
		DisableSSL:       aws.Bool(true),
		HTTPClient:       server.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	return &S3Storage{BucketName: "assets", S3Client: awsS3.New(sess)}
}

func TestStorageOperationsAgainstS3CompatibleEndpoint(t *testing.T) {
	storage := newCoverageStorage(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodHead && strings.Contains(r.URL.Path, "missing"):
			w.WriteHeader(http.StatusNotFound)
		case r.Method == http.MethodHead && strings.Contains(r.URL.Path, "broken"):
			w.WriteHeader(http.StatusInternalServerError)
		case r.Method == http.MethodHead:
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodGet:
			w.Header().Set("Content-Length", "7")
			_, _ = io.WriteString(w, "payload")
		case r.Method == http.MethodPut && r.Header.Get("X-Amz-Copy-Source") != "":
			w.Header().Set("Content-Type", "application/xml")
			_, _ = io.WriteString(w, `<CopyObjectResult><ETag>etag</ETag></CopyObjectResult>`)
		case r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPut:
			_, _ = io.Copy(io.Discard, r.Body)
			w.WriteHeader(http.StatusOK)
		default:
			http.Error(w, "unexpected request", http.StatusBadRequest)
		}
	})
	if storage.Driver() != "s3" {
		t.Fatalf("Driver() = %q", storage.Driver())
	}
	if err := storage.Write("notes/a.txt", []byte("payload")); err != nil {
		t.Fatalf("Write() = %v", err)
	}
	reader, err := storage.Read("notes/a.txt")
	if err != nil {
		t.Fatalf("Read() = %v", err)
	}
	contents, err := io.ReadAll(reader)
	if closeErr := reader.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if err != nil || string(contents) != "payload" {
		t.Fatalf("Read() body = %q, %v", contents, err)
	}
	if exists, err := storage.Exists("notes/a.txt"); err != nil || !exists {
		t.Fatalf("Exists() = %v, %v", exists, err)
	}
	if exists, err := storage.Exists("missing.txt"); err != nil || exists {
		t.Fatalf("missing Exists() = %v, %v", exists, err)
	}
	if exists, err := storage.Exists("broken.txt"); err == nil || exists {
		t.Fatalf("failed Exists() = %v, %v", exists, err)
	}
	if err := storage.Copy("notes/a.txt", "notes/b.txt"); err != nil {
		t.Fatalf("Copy() = %v", err)
	}
	if err := storage.Rename("notes/a.txt", "notes/c.txt"); err != nil {
		t.Fatalf("Rename() = %v", err)
	}
	if err := storage.CreateDirectory("reports"); err != nil {
		t.Fatalf("CreateDirectory() = %v", err)
	}
	if url, err := storage.GetUrl("notes/a.txt"); err != nil || !strings.Contains(url, "X-Amz-Signature") {
		t.Fatalf("GetUrl() = %q, %v", url, err)
	}
	if _, err := storage.GetUrl("missing.txt"); err == nil {
		t.Fatal("GetUrl() returned a URL for a missing object")
	}
	opened, err := storage.Open("notes/a.txt")
	if err != nil {
		t.Fatalf("Open() = %v", err)
	}
	temporaryPath := opened.Name()
	defer os.Remove(temporaryPath)
	openedContents, err := io.ReadAll(opened)
	if closeErr := opened.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if err != nil || string(openedContents) != "payload" {
		t.Fatalf("Open() body = %q, %v", openedContents, err)
	}
	if err := storage.Delete("notes/a.txt"); err != nil {
		t.Fatalf("Delete() = %v", err)
	}
}

func TestUploadStoresObjectAndReturnsOpenedFile(t *testing.T) {
	storage := newCoverageStorage(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut {
			_, _ = io.Copy(io.Discard, r.Body)
			w.WriteHeader(http.StatusOK)
			return
		}
		if r.Method == http.MethodGet {
			w.Header().Set("Content-Length", "6")
			_, _ = io.WriteString(w, "upload")
			return
		}
		http.Error(w, "unexpected", http.StatusBadRequest)
	})
	file, err := os.CreateTemp(t.TempDir(), "upload")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteString("upload"); err != nil {
		t.Fatal(err)
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	var multipartFile multipart.File = file
	opened, err := storage.Upload(multipartFile, &multipart.FileHeader{Filename: "report.txt"}, "reports")
	_ = file.Close()
	if err != nil {
		t.Fatalf("Upload() = %v", err)
	}
	defer func() {
		path := opened.Name()
		_ = opened.Close()
		_ = os.Remove(path)
	}()
	contents, err := io.ReadAll(opened)
	if err != nil || string(contents) != "upload" {
		t.Fatalf("uploaded file = %q, %v", contents, err)
	}
}
