package s3

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestS3CompatibleEndpointSupportsBasicObjectOperations(t *testing.T) {
	var requests []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.Method+" "+r.URL.Path)
		if r.URL.Path != "/uploads/reports/shift.pdf" {
			http.Error(w, "unexpected object path", http.StatusBadRequest)
			return
		}

		switch r.Method {
		case http.MethodPut:
			body, err := io.ReadAll(r.Body)
			if err != nil || string(body) != "shift report" {
				http.Error(w, "unexpected upload body", http.StatusBadRequest)
				return
			}
			w.WriteHeader(http.StatusOK)
		case http.MethodGet:
			_, _ = io.WriteString(w, "shift report")
		case http.MethodHead:
			w.WriteHeader(http.StatusNotFound)
		case http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		default:
			http.Error(w, "unexpected method", http.StatusMethodNotAllowed)
		}
	}))
	defer server.Close()

	store, err := New("uploads", "us-east-1", "test-key", "test-secret", server.URL)
	if err != nil {
		t.Fatalf("create S3 storage: %v", err)
	}

	if err := store.Write("reports/shift.pdf", []byte("shift report")); err != nil {
		t.Fatalf("write object through custom endpoint: %v", err)
	}
	body, err := store.Read("reports/shift.pdf")
	if err != nil {
		t.Fatalf("read object through custom endpoint: %v", err)
	}
	contents, err := io.ReadAll(body)
	closeErr := body.Close()
	if err != nil || closeErr != nil || string(contents) != "shift report" {
		t.Fatalf("read object = %q, read error %v, close error %v", contents, err, closeErr)
	}

	exists, err := store.Exists("reports/shift.pdf")
	if err != nil {
		t.Fatalf("check absent object through custom endpoint: %v", err)
	}
	if exists {
		t.Fatal("Exists returned true for a 404 response")
	}
	if err := store.Delete("reports/shift.pdf"); err != nil {
		t.Fatalf("delete object through custom endpoint: %v", err)
	}

	want := "PUT /uploads/reports/shift.pdf,GET /uploads/reports/shift.pdf,HEAD /uploads/reports/shift.pdf,DELETE /uploads/reports/shift.pdf"
	if got := strings.Join(requests, ","); got != want {
		t.Fatalf("requests = %q, want %q", got, want)
	}
}
