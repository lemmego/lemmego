package gcs

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"cloud.google.com/go/storage"
	"google.golang.org/api/option"
)

// Size answers from the object's metadata, one JSON request, without
// downloading it.
func TestSizeReadsTheObjectsMetadata(t *testing.T) {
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

	size, err := disk.Size("replays/a.json.gz")
	if err != nil {
		t.Fatalf("Size() = %v", err)
	}
	if size != 4096 {
		t.Fatalf("Size() = %d, want 4096", size)
	}
	if _, err := disk.Size("missing.json.gz"); err == nil {
		t.Fatal("Size() of a missing object returned no error")
	}
}
