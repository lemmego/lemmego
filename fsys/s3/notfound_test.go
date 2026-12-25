package s3

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go/aws/awserr"
)

// Every way an S3-compatible store says "no such object" is not found, and
// nothing else is: Exists recognised only the code the SDK gives a body-less
// 404, so a store answering NoSuchKey, or a 404 under another code, made it
// fail instead of saying no.
func TestNotFoundIsEveryWayOfSayingTheObjectIsMissing(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{"a HEAD's 404", awserr.NewRequestFailure(awserr.New("NotFound", "Not Found", nil), http.StatusNotFound, "req"), true},
		{"NoSuchKey", awserr.NewRequestFailure(awserr.New("NoSuchKey", "The specified key does not exist.", nil), http.StatusNotFound, "req"), true},
		{"NoSuchKey with no status", awserr.New("NoSuchKey", "The specified key does not exist.", nil), true},
		{"a 404 under another code", awserr.NewRequestFailure(awserr.New("ObjectNotFound", "gone", nil), http.StatusNotFound, "req"), true},
		{"a missing bucket", awserr.NewRequestFailure(awserr.New("NoSuchBucket", "no bucket", nil), http.StatusNotFound, "req"), false},
		{"access denied", awserr.NewRequestFailure(awserr.New("AccessDenied", "denied", nil), http.StatusForbidden, "req"), false},
		{"a server error", awserr.NewRequestFailure(awserr.New("InternalError", "oops", nil), http.StatusInternalServerError, "req"), false},
		{"not an S3 error", errors.New("dial tcp: i/o timeout"), false},
	} {
		if got := isNotFound(tc.err); got != tc.want {
			t.Errorf("%s: isNotFound = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// Against a store: a missing object does not exist, its Size and Read are
// errors that errors.Is reports as os.ErrNotExist — as they are for the local
// and memory drivers — and the SDK's error is still there underneath. A
// missing bucket is still an error rather than an absent object.
func TestAMissingObjectIsNotExist(t *testing.T) {
	storage := newCoverageStorage(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/assets/"+"present"):
			w.Header().Set("Content-Length", "7")
			if r.Method == http.MethodGet {
				_, _ = io.WriteString(w, "payload")
			}
		case r.Method == http.MethodHead:
			w.WriteHeader(http.StatusNotFound)
		default:
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?>
<Error><Code>NoSuchKey</Code><Message>The specified key does not exist.</Message><Key>gone</Key></Error>`)
		}
	})

	ctx := context.Background()
	_, err := storage.Stat(ctx, "gone.json.gz")
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Stat(missing) = %v, want an error that is os.ErrNotExist", err)
	}
	var aerr awserr.Error
	if !errors.As(err, &aerr) {
		t.Fatalf("Stat(missing) = %v, which no longer carries the SDK's error", err)
	}
	if info, err := storage.Stat(ctx, "present.txt"); err != nil || info.Size != 7 {
		t.Fatalf("Stat(present) = %+v, %v", info, err)
	}

	if _, err := storage.Open(ctx, "gone.json.gz"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Open(missing) = %v, want an error that is os.ErrNotExist", err)
	}

	noBucket := newCoverageStorage(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `<Error><Code>NoSuchBucket</Code><Message>The specified bucket does not exist</Message></Error>`)
	})
	if _, err := noBucket.Open(ctx, "anything"); err == nil || errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Open from a missing bucket = %v, want an error that is not os.ErrNotExist", err)
	}
}
