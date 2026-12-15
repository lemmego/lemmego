// Package webhook sends an application's events to URLs its users give it,
// signed so the receiver can tell they came from this application and were
// not replayed or altered on the way.
//
// It follows the Standard Webhooks specification (standardwebhooks.com):
// each request carries webhook-id, webhook-timestamp and webhook-signature
// headers, the signature being "v1," and the base64 HMAC-SHA256 of
// "id.timestamp.body" under a secret written "whsec_" and base64. Receivers
// can verify with any Standard Webhooks library, or with Verify here.
//
// It holds no state. Where endpoints and deliveries are stored, and how a
// failed delivery is retried, is the application's: a queued job that calls
// Send and retries while the Result says Retryable is the usual shape.
package webhook

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	// HeaderID, HeaderTimestamp and HeaderSignature are the Standard
	// Webhooks headers every request carries.
	HeaderID        = "webhook-id"
	HeaderTimestamp = "webhook-timestamp"
	HeaderSignature = "webhook-signature"

	// SecretPrefix begins every secret NewSecret makes.
	SecretPrefix = "whsec_"

	// DefaultTolerance is how far a timestamp may be from the receiver's
	// clock before Verify refuses it as a possible replay.
	DefaultTolerance = 5 * time.Minute
)

var (
	// ErrInvalidSecret means a secret is empty or not "whsec_" and base64.
	ErrInvalidSecret = errors.New("webhook: the secret is not a whsec_ secret")

	// ErrInvalidSignature means no signature in the header matches: the
	// body or headers were altered, or it was signed with another secret.
	ErrInvalidSignature = errors.New("webhook: invalid signature")

	// ErrMissingHeaders means a request lacks one of the three headers.
	ErrMissingHeaders = errors.New("webhook: missing webhook-id, webhook-timestamp or webhook-signature")

	// ErrTimestamp means the timestamp is too old or too far in the future.
	ErrTimestamp = errors.New("webhook: timestamp outside the tolerance")
)

// NewSecret makes a signing secret: "whsec_" and 24 random bytes in base64.
// Give it to the user once, store it, and sign with it.
func NewSecret() (string, error) {
	key := make([]byte, 24)
	if _, err := rand.Read(key); err != nil {
		return "", fmt.Errorf("webhook: make a secret: %w", err)
	}
	return SecretPrefix + base64.StdEncoding.EncodeToString(key), nil
}

// secretKey is the HMAC key a secret holds.
func secretKey(secret string) ([]byte, error) {
	encoded, ok := strings.CutPrefix(secret, SecretPrefix)
	if !ok || encoded == "" {
		return nil, ErrInvalidSecret
	}
	key, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(key) == 0 {
		return nil, ErrInvalidSecret
	}
	return key, nil
}

// Sign is the webhook-signature header value for a message: "v1," and the
// base64 HMAC-SHA256 of "id.timestamp.body".
func Sign(secret, id string, timestamp time.Time, body []byte) (string, error) {
	key, err := secretKey(secret)
	if err != nil {
		return "", err
	}
	return "v1," + base64.StdEncoding.EncodeToString(mac(key, id, timestamp.Unix(), body)), nil
}

func mac(key []byte, id string, unix int64, body []byte) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(id))
	h.Write([]byte{'.'})
	h.Write([]byte(strconv.FormatInt(unix, 10)))
	h.Write([]byte{'.'})
	h.Write(body)
	return h.Sum(nil)
}

// Verify checks a received request's headers and body against the secret:
// a signature in the header matches, and the timestamp is within tolerance
// of now (DefaultTolerance when tolerance is zero). The header may list
// several space-separated signatures, as a sender rotating its secret
// sends; any one matching is enough.
func Verify(secret string, header http.Header, body []byte, tolerance time.Duration) error {
	key, err := secretKey(secret)
	if err != nil {
		return err
	}
	id, stamp, signatures := header.Get(HeaderID), header.Get(HeaderTimestamp), header.Get(HeaderSignature)
	if id == "" || stamp == "" || signatures == "" {
		return ErrMissingHeaders
	}
	unix, err := strconv.ParseInt(stamp, 10, 64)
	if err != nil {
		return ErrTimestamp
	}
	if tolerance <= 0 {
		tolerance = DefaultTolerance
	}
	if drift := time.Since(time.Unix(unix, 0)); drift > tolerance || drift < -tolerance {
		return ErrTimestamp
	}
	expected := mac(key, id, unix, body)
	for signature := range strings.FieldsSeq(signatures) {
		version, encoded, ok := strings.Cut(signature, ",")
		if !ok || version != "v1" {
			continue
		}
		if given, err := base64.StdEncoding.DecodeString(encoded); err == nil && hmac.Equal(given, expected) {
			return nil
		}
	}
	return ErrInvalidSignature
}
