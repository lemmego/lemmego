package s3

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go/aws"
	"github.com/aws/aws-sdk-go/aws/credentials"
	"github.com/aws/aws-sdk-go/aws/session"
	awsS3 "github.com/aws/aws-sdk-go/service/s3"

	"lemmego.org/fsys"
	"lemmego.org/fsys/fsystest"
)

// newCoverageStorage is a disk over bucket "assets" at a test server.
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

type fakeObject struct {
	data        []byte
	contentType string
	modified    time.Time
}

// fakeBucket is the part of the S3 API the driver uses — PUT (and a PUT with
// x-amz-copy-source), GET, HEAD and DELETE on path-style keys — enough to run
// the driver contract without a server.
type fakeBucket struct {
	mu      sync.Mutex
	objects map[string]fakeObject
}

func (b *fakeBucket) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	key, ok := strings.CutPrefix(r.URL.Path, "/assets/")
	if !ok {
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `<Error><Code>NoSuchBucket</Code><Message>no bucket</Message></Error>`)
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	switch r.Method {
	case http.MethodPut:
		if source := r.Header.Get("X-Amz-Copy-Source"); source != "" {
			from, _ := url.PathUnescape(source)
			object, ok := b.objects[strings.TrimPrefix(strings.TrimPrefix(from, "/"), "assets/")]
			if !ok {
				noSuchKey(w)
				return
			}
			object.modified = time.Now()
			b.objects[key] = object
			_, _ = io.WriteString(w, `<CopyObjectResult><ETag>"copied"</ETag></CopyObjectResult>`)
			return
		}
		data, err := io.ReadAll(r.Body)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		b.objects[key] = fakeObject{data: data, contentType: r.Header.Get("Content-Type"), modified: time.Now()}
		w.Header().Set("ETag", `"etag"`)
	case http.MethodGet, http.MethodHead:
		object, ok := b.objects[key]
		if !ok {
			if r.Method == http.MethodHead {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			noSuchKey(w)
			return
		}
		w.Header().Set("Content-Type", object.contentType)
		w.Header().Set("Last-Modified", object.modified.UTC().Format(http.TimeFormat))
		http.ServeContent(w, r, "", object.modified, strings.NewReader(string(object.data)))
	case http.MethodDelete:
		delete(b.objects, key)
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func noSuchKey(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(http.StatusNotFound)
	_, _ = io.WriteString(w, `<Error><Code>NoSuchKey</Code><Message>The specified key does not exist.</Message></Error>`)
}

func fakeStorage(t *testing.T) (*S3Storage, *fakeBucket) {
	bucket := &fakeBucket{objects: map[string]fakeObject{}}
	return newCoverageStorage(t, bucket.ServeHTTP), bucket
}

func TestTheS3DriverKeepsTheDriverContract(t *testing.T) {
	fsystest.Driver(t, func(t *testing.T) fsys.Driver {
		storage, _ := fakeStorage(t)
		return storage
	})
}

// A write stores the object with the Content-Type of its key's extension, so
// a presigned or public link serves an image as an image.
func TestAWriteStoresTheContentTypeOfItsExtension(t *testing.T) {
	storage, bucket := fakeStorage(t)
	if err := storage.Write(context.Background(), "avatars/1.png", strings.NewReader("png")); err != nil {
		t.Fatal(err)
	}
	if got := bucket.objects["avatars/1.png"].contentType; got != "image/png" {
		t.Fatalf("stored with Content-Type %q, want image/png", got)
	}
	info, err := storage.Stat(context.Background(), "avatars/1.png")
	if err != nil || info.ContentType != "image/png" || info.Size != 3 {
		t.Fatalf("Stat() = %+v, %v", info, err)
	}
}

// A temporary URL is presigned locally — no request reaches the service — for
// the escaped key, expiring when asked.
func TestATemporaryURLIsPresignedWithoutARequest(t *testing.T) {
	var requests int
	storage := newCoverageStorage(t, func(w http.ResponseWriter, r *http.Request) { requests++ })
	link, err := storage.TemporaryURL(context.Background(), "exports/a report.csv", 15*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := url.Parse(link)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.EscapedPath() != "/assets/exports/a%20report.csv" {
		t.Errorf("presigned path %q", parsed.EscapedPath())
	}
	query := parsed.Query()
	if query.Get("X-Amz-Expires") != "900" || query.Get("X-Amz-Signature") == "" {
		t.Errorf("presigned query %v, want a 900-second signature", query)
	}
	if requests != 0 {
		t.Errorf("presigning sent %d requests", requests)
	}
	if _, err := storage.TemporaryURL(context.Background(), "x", 0); err == nil {
		t.Error("a temporary URL with no lifetime was signed")
	}
}

// URL builds on the bucket's public base, and a private bucket says to
// presign instead.
func TestURLIsThePublicBaseOrAnError(t *testing.T) {
	storage, _ := fakeStorage(t)
	if _, err := storage.URL(context.Background(), "a.png"); !errors.Is(err, fsys.ErrUnsupported) {
		t.Fatalf("URL() of a private bucket = %v, want ErrUnsupported", err)
	}
	storage.BaseURL = "https://cdn.example.com/media"
	if got, err := storage.URL(context.Background(), "avatars/a b.png"); err != nil || got != "https://cdn.example.com/media/avatars/a%20b.png" {
		t.Fatalf("URL() = %q, %v", got, err)
	}
}

// The driver registered under "s3" reads the disk's URL setting.
func TestTheRegisteredDriverReadsTheURLSetting(t *testing.T) {
	driver, err := fsys.Open(fsys.DRIVER_S3, fsys.Settings{"bucket": "b", "region": "auto", "endpoint": "https://r2.example.com", "url": "https://media.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if got := driver.(*S3Storage).BaseURL; got != "https://media.example.com" {
		t.Fatalf("BaseURL = %q", got)
	}
}
