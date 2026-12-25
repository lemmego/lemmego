package s3

import (
	"context"
	"net/http"
	"testing"
)

// Size answers from a HEAD request's Content-Length, without reading the
// object, which is what lets a storage reconciliation walk a bucket cheaply.
func TestStatReadsContentLengthFromAHeadRequest(t *testing.T) {
	var gets int
	storage := newCoverageStorage(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodHead:
			if r.URL.Path != "/assets/replays/a.json.gz" {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Length", "4096")
			w.WriteHeader(http.StatusOK)
		default:
			gets++
			http.Error(w, "unexpected request", http.StatusBadRequest)
		}
	})
	info, err := storage.Stat(context.Background(), "replays/a.json.gz")
	if err != nil {
		t.Fatalf("Stat() = %v", err)
	}
	if info.Size != 4096 || gets != 0 {
		t.Fatalf("Stat() = %d bytes after %d other requests, want 4096 from the HEAD alone", info.Size, gets)
	}
	if _, err := storage.Stat(context.Background(), "missing.json.gz"); err == nil {
		t.Fatal("Stat() of a missing object returned no error")
	}
}
