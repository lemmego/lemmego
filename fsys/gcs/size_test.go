package gcs

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"cloud.google.com/go/storage"
	"google.golang.org/api/option"

	"lemmego.org/fsys"
)

// Stat answers from the object's metadata, one JSON request, without
// downloading it.
func TestStatReadsTheObjectsMetadata(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || !strings.HasSuffix(r.URL.Path, "/b/assets/o/replays/a.json.gz") {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"bucket":"assets","name":"replays/a.json.gz","size":"4096"}`)
	}))
	t.Cleanup(server.Close)

	client, err := storage.NewClient(context.Background(),
		option.WithEndpoint(server.URL), option.WithoutAuthentication(), option.WithHTTPClient(server.Client()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	disk := &GCSStorage{BucketName: "assets", Client: client}

	info, err := disk.Stat(context.Background(), "replays/a.json.gz")
	if err != nil {
		t.Fatalf("Stat() = %v", err)
	}
	if info.Size != 4096 {
		t.Fatalf("Stat() = %d bytes, want 4096", info.Size)
	}
	if _, err := disk.Stat(context.Background(), "missing.json.gz"); !errors.Is(err, fsys.ErrNotExist) {
		t.Fatalf("Stat() of a missing object = %v, want ErrNotExist", err)
	}
	if err := disk.Delete(context.Background(), "missing.json.gz"); err != nil {
		t.Fatalf("Delete() of a missing object = %v, want nil", err)
	}
	if _, err := disk.URL(context.Background(), "a.png"); !errors.Is(err, fsys.ErrUnsupported) {
		t.Fatalf("URL() of a private bucket = %v, want ErrUnsupported", err)
	}
	disk.BaseURL = "https://storage.googleapis.com/assets"
	if got, _ := disk.URL(context.Background(), "a b.png"); got != "https://storage.googleapis.com/assets/a%20b.png" {
		t.Fatalf("URL() = %q", got)
	}
}
