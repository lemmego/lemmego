package s3

import (
	"net/http"
	"testing"
)

// Size answers from a HEAD request's Content-Length, without reading the
// object, which is what lets a storage reconciliation walk a bucket cheaply.
func TestSizeReadsContentLengthFromAHeadRequest(t *testing.T) {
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
	size, err := storage.Size("replays/a.json.gz")
	if err != nil {
		t.Fatalf("Size() = %v", err)
	}
	if size != 4096 || gets != 0 {
		t.Fatalf("Size() = %d after %d other requests, want 4096 from the HEAD alone", size, gets)
	}
	if _, err := storage.Size("missing.json.gz"); err == nil {
		t.Fatal("Size() of a missing object returned no error")
	}
}
